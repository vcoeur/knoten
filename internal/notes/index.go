package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// derived is what the database keeps about a note only to find it quickly. It can always be computed again.
type derived struct {
	aliasesSince map[string]int64 // By the key of the alias.
	links        []noteLink
	linkKeys     []string
	tags         []string
	inOwnerTable *searchDocument // Nil for a note in the trash.
	inAgentTable *searchDocument // Nil for a hidden note too.
}

func (d derived) equal(other derived) bool {
	return maps.Equal(d.aliasesSince, other.aliasesSince) && slices.Equal(d.links, other.links) &&
		slices.Equal(d.linkKeys, other.linkKeys) &&
		slices.Equal(d.tags, other.tags) && d.inOwnerTable.equal(other.inOwnerTable) && d.inAgentTable.equal(other.inAgentTable)
}

// derivedRules must be raised when a change to this package, or to a library, makes it find other links, tags or words
// in the same note, or look up titles differently. TestDerivedDataIsAsInItsVersion fails when that happens. Raise the
// schema version with it: next/README.md says why.
const derivedRules = 1

// derivedVersion also changes by itself with the Unicode tables of Go and of golang.org/x/text.
var derivedVersion = fmt.Sprintf("%d, Unicode %s and %s", derivedRules, unicode.Version, norm.Version)

// reading is what is found in the content of a note. For a large note it takes long, so it is made before the write
// lock is taken.
type reading struct {
	body, properties string
	links            []noteLink
	linkKeys         []string // One for each link.
	tags             []string
	foldedBody       string
	attachments      []string
	// How many words the body has, and how many different ones. Both are 0 for a body that is too short to have too many.
	totalWords, words int
}

func readContent(content Content) *reading {
	found := parseMarkdown(content.Body)
	result := &reading{body: content.Body, properties: content.Properties.String(),
		foldedBody: fold(content.Body), attachments: attachmentHashes(content)}
	for _, link := range found.links {
		if fitsIndex(link.target) {
			result.links = append(result.links, link)
			result.linkKeys = append(result.linkKeys, titleKey(link.target))
		}
	}
	result.tags = slices.DeleteFunc(found.tags, func(tag string) bool { return len(tag) > MaxNameSize })
	if len(content.Body) > MaxWords {
		result.totalWords, result.words = countWords(result.foldedBody)
	}
	return result
}

// countWords splits a folded text as SQLite does: in Hindi or Tamil, for example, a word also ends at a vowel sign.
func countWords(text string) (total, different int) {
	words := map[string]struct{}{}
	for word := range strings.FieldsFuncSeq(text, func(r rune) bool { return !isWordRune(r) }) {
		words[word] = struct{}{}
		total++
	}
	return total, len(words)
}

func (r *reading) checkCounts(aliases int) error {
	if count := len(r.links) + len(r.tags) + len(r.attachments) + aliases; count > MaxEntries {
		return fmt.Errorf("%w: it has %d links, tags, aliases and attachments, and the most is %d", ErrTooLong, count, MaxEntries)
	}
	if r.totalWords > MaxTotalWords {
		return fmt.Errorf("%w: its text has %d words, and the most is %d", ErrTooLong, r.totalWords, MaxTotalWords)
	}
	if r.words > MaxWords {
		return fmt.Errorf("%w: its text has %d different words, and the most is %d", ErrTooLong, r.words, MaxWords)
	}
	return nil
}

// readingOf returns the reading of a content. It makes one only if the content is not the one that was read before.
func (s *session) readingOf(content Content) *reading {
	if s.reading == nil || s.reading.body != content.Body || s.reading.properties != content.Properties.String() {
		s.reading = readContent(content)
	}
	return s.reading
}

func (s *session) derive(note Note, aliasesSince map[string]int64) derived {
	found := s.readingOf(note.content())
	result := derived{aliasesSince: aliasesSince, links: found.links, linkKeys: found.linkKeys, tags: found.tags}
	if !note.InTrash() {
		result.inOwnerTable = &searchDocument{fold(note.Title), fold(strings.Join(note.Aliases, "\n")), found.foldedBody}
		if !note.Hidden {
			result.inAgentTable = result.inOwnerTable
		}
	}
	return result
}

// followAliases gives the time since when the note has had each alias, after a revision made at that time.
func followAliases(before map[string]int64, aliases []string, revisionTime int64) map[string]int64 {
	after := map[string]int64{}
	for _, alias := range aliases {
		key := titleKey(alias)
		since, wasThere := before[key]
		if !wasThere {
			since = revisionTime
		}
		after[key] = since
	}
	return after
}

func (s *session) indexNote(number int64, note Note) error {
	before, err := s.loadAliasesSince(number)
	if err != nil {
		return err
	}
	return s.storeDerived(number, s.derive(note, followAliases(before, note.Aliases, note.Updated.UnixMilli())))
}

func (s *session) markDerived(number int64) error {
	return s.execute(`INSERT OR REPLACE INTO derived_versions VALUES (?, ?)`, number, s.version)
}

func (s *session) indexRevision(sequence int64, hashes []string) error {
	return s.executeEach(len(hashes), `INSERT INTO revision_attachments VALUES (?, ?)`,
		func(position int) []any { return []any{sequence, hashes[position]} })
}

var derivedTables = []string{"note_aliases", "note_links", "note_tags"}

// storeDerived writes only what is not there yet. Nobody else can save meanwhile, and a note can have thousands of links and aliases.
func (s *session) storeDerived(number int64, values derived) error {
	stored, err := s.loadDerived(number)
	if err != nil {
		return err
	}
	if err := s.storeAliases(number, stored.aliasesSince, values.aliasesSince); err != nil {
		return err
	}
	if err := s.storeLinks(number, stored, values); err != nil {
		return err
	}
	if err := s.storeTags(number, stored.tags, values.tags); err != nil {
		return err
	}
	if err := s.storeSearchDocument(ownerSearchTable, number, stored.inOwnerTable, values.inOwnerTable); err != nil {
		return err
	}
	return s.storeSearchDocument(agentSearchTable, number, stored.inAgentTable, values.inAgentTable)
}

func (s *session) storeAliases(number int64, stored, wanted map[string]int64) error {
	var outdated, missing []string
	for key, since := range stored {
		if wantedSince, isWanted := wanted[key]; !isWanted || wantedSince != since {
			outdated = append(outdated, key)
		}
	}
	for key, since := range wanted {
		if storedSince, isStored := stored[key]; !isStored || storedSince != since {
			missing = append(missing, key)
		}
	}
	err := s.executeEach(len(outdated), `DELETE FROM note_aliases WHERE note = ? AND alias_key = ?`,
		func(position int) []any { return []any{number, outdated[position]} })
	if err != nil {
		return err
	}
	return s.executeEach(len(missing), `INSERT INTO note_aliases VALUES (?, ?, ?)`,
		func(position int) []any { return []any{number, missing[position], wanted[missing[position]]} })
}

// storeLinks keeps the links before the first one that differs.
func (s *session) storeLinks(number int64, stored, wanted derived) error {
	same := 0
	for same < min(len(stored.links), len(wanted.links)) && stored.links[same] == wanted.links[same] && stored.linkKeys[same] == wanted.linkKeys[same] {
		same++
	}
	if err := s.execute(`DELETE FROM note_links WHERE note = ? AND position >= ?`, number, same); err != nil {
		return err
	}
	return s.executeEach(len(wanted.links)-same, `INSERT INTO note_links VALUES (?, ?, ?, ?, ?, ?)`, func(position int) []any {
		position += same
		link := wanted.links[position]
		return []any{number, position, link.target, wanted.linkKeys[position], link.heading, link.label}
	})
}

func (s *session) storeTags(number int64, stored, wanted []string) error {
	if slices.Equal(stored, wanted) {
		return nil
	}
	if err := s.execute(`DELETE FROM note_tags WHERE note = ?`, number); err != nil {
		return err
	}
	return s.executeEach(len(wanted), `INSERT INTO note_tags VALUES (?, ?)`,
		func(position int) []any { return []any{number, wanted[position]} })
}

func (s *session) storeSearchDocument(table string, number int64, stored, wanted *searchDocument) error {
	if stored.equal(wanted) {
		return nil
	}
	if err := s.execute(`DELETE FROM `+table+` WHERE rowid = ?`, number); err != nil || wanted == nil {
		return err
	}
	return s.execute(`INSERT INTO `+table+` (rowid, title, aliases, body) VALUES (?, ?, ?, ?)`,
		number, wanted.title, wanted.aliases, wanted.body)
}

func (s *session) loadDerived(number int64) (found derived, err error) {
	if found.aliasesSince, err = s.loadAliasesSince(number); err != nil {
		return derived{}, err
	}
	found.links, err = queryAll(s, func(row scanner) (link noteLink, err error) {
		var key string
		err = row.Scan(&link.target, &key, &link.heading, &link.label)
		found.linkKeys = append(found.linkKeys, key)
		return link, err
	}, `SELECT target, target_key, heading, label FROM note_links WHERE note = ? ORDER BY position`, number)
	if err != nil {
		return derived{}, err
	}
	if found.tags, err = queryAll(s, scanText, `SELECT tag FROM note_tags WHERE note = ? ORDER BY tag`, number); err != nil {
		return derived{}, err
	}
	if found.inOwnerTable, err = s.loadSearchDocument(ownerSearchTable, number); err != nil {
		return derived{}, err
	}
	found.inAgentTable, err = s.loadSearchDocument(agentSearchTable, number)
	return found, err
}

func (s *session) loadSearchDocument(table string, number int64) (*searchDocument, error) {
	var document searchDocument
	err := s.queryRow(`SELECT title, aliases, body FROM `+table+` WHERE rowid = ?`, number).
		Scan(&document.title, &document.aliases, &document.body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &document, err
}

func (s *session) loadAliasesSince(number int64) (map[string]int64, error) {
	type aliasTime struct {
		key   string
		since int64
	}
	stored, err := queryAll(s, func(row scanner) (alias aliasTime, err error) {
		err = row.Scan(&alias.key, &alias.since)
		return alias, err
	}, `SELECT alias_key, since FROM note_aliases WHERE note = ?`, number)
	since := map[string]int64{}
	for _, alias := range stored {
		since[alias.key] = alias.since
	}
	return since, err
}

// firstByTitle orders live notes with one title, under this alias, so that the one that links lead to comes first: a
// hidden note, then the oldest, then the one with the lowest id. An agent can take the title of a hidden note, and with
// this order it does not get the links that the owner made to that title. The rule uses nothing that differs between
// two copies of the same notes.
func firstByTitle(alias string) string {
	return alias + ".hidden DESC, " + alias + ".created_at, " + alias + ".id"
}

// resolved returns the SQL expression for the number of the note that a link leads to, or NULL. The argument is an
// expression for the key of the link's target. A title comes before an alias, so a new note can take over the links that
// lead to another one by an alias, whoever makes it.
func (v Viewer) resolved(key string) string {
	return `coalesce(
		(SELECT t.number FROM notes t
			WHERE t.title_key = ` + key + ` AND t.deleted_at IS NULL AND ` + v.sees("t") + `
			ORDER BY ` + firstByTitle("t") + ` LIMIT 1),
		(SELECT t.number FROM note_aliases a JOIN notes t ON t.number = a.note
			WHERE a.alias_key = ` + key + ` AND t.deleted_at IS NULL AND ` + v.sees("t") + `
			ORDER BY a.since DESC, t.id DESC LIMIT 1))`
}

// isSource returns the SQL condition that a note, under the alias n, is live and has a link to the note with the number ?1. Each key of that note is looked up once, however many links have it.
func (v Viewer) isSource() string {
	return `n.deleted_at IS NULL AND ` + v.sees("n") + ` AND n.number IN (
			SELECT l.note FROM note_links l WHERE l.target_key IN (
				SELECT k.key FROM (
					SELECT title_key AS key FROM notes WHERE number = ?1 UNION SELECT alias_key FROM note_aliases WHERE note = ?1) k
				WHERE ` + v.resolved("k.key") + ` = ?1))`
}

// deriveStep is how long the write lock is held at a time, plus the time for one note. Other programs wait up to 10 s for
// it. Only tests change it.
var deriveStep = time.Second

// derivePause lets a waiting program take the lock. SQLite makes it try again every few milliseconds.
const derivePause = 20 * time.Millisecond

// quicklyRead is the size of a body that can be read while the lock is held. A larger one is read before.
const quicklyRead = 64 << 10

// deriveOutdated computes the derived data of every note that has none of this version, in steps. It can be stopped at any
// point and started again, and two programs can do it at once. It returns the problems of the notes for which it
// failed, and goes on with the others.
func (n *Notebook) deriveOutdated(ctx context.Context) (failures []error, err error) {
	const next = `SELECT n.number, n.id, octet_length(n.body) FROM notes n LEFT JOIN derived_versions d ON d.note = n.number
		WHERE n.number > ? AND d.version IS NOT ? ORDER BY n.number LIMIT 1`
	var last, number int64
	var id string
	var size int
	for {
		var note Note
		err := n.read(ctx, Owner(), func(s *session) error {
			if err := s.queryRow(next, last, s.version).Scan(&number, &id, &size); err != nil {
				return err
			}
			note, _, _ = s.load(id) // If it is damaged, deriveAgain finds that too.
			return nil
		})
		if errors.Is(err, sql.ErrNoRows) {
			return failures, nil
		}
		if err != nil {
			return nil, err
		}
		err = n.writeReading(ctx, Owner(), owner, readContent(note.content()), func(s *session) error {
			started := time.Now()
			for isFirst := true; isFirst || time.Since(started) < deriveStep; isFirst = false {
				err := s.queryRow(next, last, s.version).Scan(&number, &id, &size)
				if errors.Is(err, sql.ErrNoRows) || err == nil && !isFirst && size > quicklyRead {
					return nil
				}
				if err != nil {
					return err
				}
				last = number
				failure, err := s.try(func() error { return s.deriveAgain(id) })
				if err != nil {
					return err
				}
				if failure != nil {
					failures = append(failures, fmt.Errorf("note %s: %w", id, failure))
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		time.Sleep(derivePause)
	}
}

// try undoes what action did if it fails, and keeps the rest of the transaction. The second error means that this was not
// possible.
func (s *session) try(action func() error) (failure, err error) {
	if err := s.execute(`SAVEPOINT try`); err != nil {
		return nil, err
	}
	if failure = action(); failure != nil {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.execute(`ROLLBACK TO try`); err != nil {
			return nil, errors.Join(failure, err)
		}
	}
	return failure, s.execute(`RELEASE try`)
}

func (s *session) deriveAgain(id string) error {
	note, number, err := s.load(id)
	if err != nil {
		return err
	}
	key := titleKey(note.Title)
	if err := s.execute(`UPDATE notes SET title_key = ? WHERE number = ? AND title_key <> ?`, key, number, key); err != nil {
		return err
	}
	var aliasesSince map[string]int64
	revisions, err := queryAll(s, scanText, `SELECT id FROM revisions WHERE note_id = ? ORDER BY sequence`, id)
	if err != nil {
		return err
	}
	for _, revisionID := range revisions {
		found, err := scanRevision(s.queryRow(`SELECT `+revisionColumns+` FROM revisions r WHERE r.id = ?`, revisionID))
		if err != nil {
			return err
		}
		aliasesSince = followAliases(aliasesSince, found.Aliases, found.created)
		if err := s.execute(`DELETE FROM revision_attachments WHERE revision = ?`, found.sequence); err != nil {
			return err
		}
		if err := s.indexRevision(found.sequence, attachmentHashes(found.Content)); err != nil {
			return err
		}
	}
	for _, table := range derivedTables { // All of it, because a repair must not trust what is there.
		if err := s.execute(`DELETE FROM `+table+` WHERE note = ?`, number); err != nil {
			return err
		}
	}
	if err := s.storeDerived(number, s.derive(note, aliasesSince)); err != nil {
		return err
	}
	return s.markDerived(number)
}
