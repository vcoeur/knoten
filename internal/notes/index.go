package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math/bits"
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
	values       []propertyValue
	inOwnerTable *searchDocument // Nil for a note in the trash.
	inAgentTable *searchDocument // Nil for a hidden note too.
}

func (d derived) equal(other derived) bool {
	return maps.Equal(d.aliasesSince, other.aliasesSince) && slices.Equal(d.links, other.links) &&
		slices.Equal(d.linkKeys, other.linkKeys) &&
		slices.Equal(d.tags, other.tags) && slices.Equal(d.values, other.values) && d.inOwnerTable.equal(other.inOwnerTable) && d.inAgentTable.equal(other.inAgentTable)
}

// derivedRules must be raised when a change to this package, or to a library, makes it find other links, tags, words or values of
// properties in the same note, or look up titles differently. TestDerivedDataIsAsInItsVersion fails when that happens. Raise the
// schema version with it: docs/internals.md says why.
const derivedRules = 3

// derivedVersion also changes by itself with the Unicode tables of Go and of golang.org/x/text.
var derivedVersion = fmt.Sprintf("%d, Unicode %s and %s", derivedRules, unicode.Version, norm.Version)

// reading is what is found in the content of a note. For a large note it takes long, so it is made before the write
// lock is taken.
type reading struct {
	body, properties string
	links            []noteLink // Those of the body, then those of the properties.
	linkKeys         []string   // One for each link.
	bodyLinks        int        // How many of the links are in the body. Only these count for MaxEntries.
	tags             []string
	values           []propertyValue
	foldedBody       string
	attachments      []string
	// How many words the body has, and how many different ones. Both are 0 for a body that is too short to have too many.
	totalWords, words int
}

func readContent(content Content) *reading {
	found := parseMarkdown(content.Body)
	result := &reading{body: content.Body, properties: content.Properties.String(),
		foldedBody: fold(content.Body), attachments: attachmentHashes(content)}
	result.addLinks(found.links, len(found.links))
	result.bodyLinks = len(result.links)
	result.addLinks(content.Properties.links(), MaxPropertyLinks)
	result.values = content.Properties.values()
	result.tags = slices.DeleteFunc(found.tags, func(tag string) bool { return len(tag) > MaxNameSize })
	if len(content.Body) > MaxWords {
		result.totalWords, result.words = countWords(result.foldedBody)
	}
	return result
}

// addLinks adds the first links that fit in the index, up to a number of them.
func (r *reading) addLinks(links []noteLink, most int) {
	for _, link := range links {
		if most == 0 {
			return
		}
		if fitsIndex(link.target) {
			r.links = append(r.links, link)
			r.linkKeys = append(r.linkKeys, titleKey(link.target))
			most--
		}
	}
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

// entries is what counts for MaxEntries, besides the aliases. Links in properties do not: knoten 1.0 does not know them, so one side of
// a sync would refuse a note that the other one has.
func (r *reading) entries() int { return r.bodyLinks + len(r.tags) + len(r.attachments) }

func (r *reading) checkCounts(aliases int) error {
	if count := r.entries() + aliases; count > MaxEntries {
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
	result := derived{aliasesSince: aliasesSince, links: found.links, linkKeys: found.linkKeys, tags: found.tags, values: found.values}
	if !note.InTrash() {
		result.inOwnerTable = &searchDocument{fold(note.Title), fold(strings.Join(note.Aliases, "\n")), found.foldedBody}
		if !note.Hidden {
			result.inAgentTable = result.inOwnerTable
		}
	}
	return result
}

// followAliases gives the time since when the note has had each alias, after a revision made at that time that continues from
// the state before.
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

// earliest joins the dates of two parents: what both sides had, the note has had since the earlier date.
func earliest(dates, others map[string]int64) map[string]int64 {
	joined := maps.Clone(dates)
	if joined == nil {
		joined = map[string]int64{}
	}
	for key, since := range others {
		if other, isInBoth := joined[key]; !isInBoth || since < other {
			joined[key] = since
		}
	}
	return joined
}

// lineage is the part of a revision on which the dates of aliases depend.
type lineage struct {
	id      string
	parents []string
	created int64
	aliases []string
}

func scanLineage(row scanner) (found lineage, err error) {
	var parentID, secondParentID sql.NullString
	var aliases string
	if err := row.Scan(&found.id, &parentID, &secondParentID, &found.created, &aliases); err != nil {
		return lineage{}, err
	}
	found.parents = namedParents(parentID, secondParentID)
	found.aliases, err = readAliases(aliases, "revision "+found.id)
	return found, err
}

func namedParents(ids ...sql.NullString) (parents []string) {
	for _, id := range ids {
		if id.String != "" {
			parents = append(parents, id.String)
		}
	}
	return parents
}

// lineageWalk gives the revisions of a note to visit, each before its parents, until visit returns false.
type lineageWalk func(visit func(lineage) (goOn bool, err error)) error

// walkStored visits the whole history of a note. The sequence of a parent is always the lower one.
func (s *session) walkStored(noteID string) lineageWalk {
	return func(visit func(lineage) (bool, error)) error {
		return s.eachRow(func(row scanner) (bool, error) {
			found, err := scanLineage(row)
			if err != nil {
				return false, err
			}
			return visit(found)
		}, `SELECT id, parent_id, second_parent_id, created_at, aliases FROM revisions WHERE note_id = ? ORDER BY sequence DESC`, noteID)
	}
}

func (s *session) countMerges(noteID string) (merges int, err error) {
	err = s.queryRow(`SELECT count(*) FROM revisions WHERE note_id = ? AND second_parent_id IS NOT NULL`, noteID).Scan(&merges)
	return merges, err
}

// storedAliasesSince returns since when a note has had the aliases of one of its revisions.
func (s *session) storedAliasesSince(noteID, revisionID string, aliases []string) (map[string]int64, error) {
	if len(aliases) == 0 {
		return map[string]int64{}, nil
	}
	merges, err := s.countMerges(noteID)
	if err != nil {
		return nil, err
	}
	search := aliasSearch{since: map[string]int64{}}
	return search.since, search.run(revisionID, aliases, merges, s.walkStored(noteID))
}

// aliasSearch finds since when a note has had the aliases of one revision. It follows them back through the parents that have them
// too. A revision whose parents do not have an alias is where it began, and if there are several, the earliest one counts. The
// order in which the revisions arrived differs between two databases, and the parents do not.
type aliasSearch struct {
	since map[string]int64 // By the key of the alias.
	// followed tells how much the merges needed until now. It depends only on the revisions, so it is the same on every side.
	followed int64
	// most ends the search with ErrTooLong when followed is over it, unless it is 0.
	most int64

	keys []string
	bits map[string]int
	// waitingFor has the revisions whose parent, by its id, was not visited yet.
	waitingFor map[string][]*followedRevision
}

// mostFollowed limits the memory of a search, which holds two bits for each alias in each merge. Every side refuses a history
// that needs more, so that no note arrives on some of them only. It is over 12,000 merges with 20,000 aliases, or 500,000 with a few.
// Only tests change it.
var mostFollowed int64 = 1 << 28

// mergeCost is what a merge needs besides its aliases, as a number of aliases.
const mergeCost = 500

type followedRevision struct {
	followed, missing bitSet // Those of its aliases that are searched for, and those that no parent had until now.
	created           int64
	parentsLeft       int
}

// run needs at least as many merges as the walk has. More only make it slower.
func (a *aliasSearch) run(headID string, aliases []string, merges int, walk lineageWalk) error {
	keys := make([]string, len(aliases))
	for position, alias := range aliases {
		keys[position] = titleKey(alias)
	}
	// A note can get more aliases after its merges. Then they do not all fit in memory at once.
	atOnce := int(max(mostFollowed/int64(merges+1), 1))
	for part := range slices.Chunk(keys, atOnce) {
		a.keys, a.bits = part, map[string]int{}
		for bit, key := range part {
			a.bits[key] = bit
		}
		all := newBitSet(len(part))
		for bit := range part {
			all.add(bit)
		}
		a.waitingFor = map[string][]*followedRevision{headID: {{followed: all, missing: newBitSet(len(part)), parentsLeft: 1}}}
		if err := walk(a.visit); err != nil {
			return err
		}
		for _, children := range a.waitingFor { // Their parent is withheld or lost.
			for _, child := range children {
				a.began(child)
			}
		}
	}
	return nil
}

func (a *aliasSearch) visit(revision lineage) (goOn bool, err error) {
	children := a.waitingFor[revision.id]
	if len(children) == 0 {
		return true, nil
	}
	delete(a.waitingFor, revision.id)
	has := newBitSet(len(a.keys))
	for _, alias := range revision.aliases {
		if bit, isSearched := a.bits[titleKey(alias)]; isSearched {
			has.add(bit)
		}
	}
	current := &followedRevision{followed: newBitSet(len(a.keys)), created: revision.created, parentsLeft: len(revision.parents)}
	for _, child := range children {
		for word := range has {
			current.followed[word] |= child.followed[word] & has[word]
			child.missing[word] &^= has[word]
		}
		if child.parentsLeft--; child.parentsLeft == 0 {
			a.began(child)
		}
	}
	count := current.followed.count()
	if count > 0 {
		current.missing = slices.Clone(current.followed)
		for _, parent := range revision.parents {
			a.waitingFor[parent] = append(a.waitingFor[parent], current)
		}
		switch len(revision.parents) {
		case 0:
			a.began(current)
		case 2:
			a.followed += mergeCost + int64(count)
		}
	}
	if a.most > 0 && a.followed > a.most {
		return false, fmt.Errorf("%w: its history has too many merges for so many aliases", ErrTooLong)
	}
	return len(a.waitingFor) > 0, nil
}

func (a *aliasSearch) began(revision *followedRevision) {
	for bit := range revision.missing.all() {
		if since, isKnown := a.since[a.keys[bit]]; !isKnown || revision.created < since {
			a.since[a.keys[bit]] = revision.created
		}
	}
}

type bitSet []uint64

func newBitSet(size int) bitSet { return make(bitSet, (size+63)/64) }

func (b bitSet) add(bit int) { b[bit/64] |= 1 << (bit % 64) }

func (b bitSet) count() (count int) {
	for _, word := range b {
		count += bits.OnesCount64(word)
	}
	return count
}

func (b bitSet) all() iter.Seq[int] {
	return func(yield func(int) bool) {
		for position, word := range b {
			for ; word != 0; word &= word - 1 {
				if !yield(position*64 + bits.TrailingZeros64(word)) {
					return
				}
			}
		}
	}
}

func (s *session) markDerived(number int64) error {
	return s.execute(`INSERT OR REPLACE INTO derived_versions VALUES (?, ?)`, number, s.version)
}

func (s *session) indexRevision(sequence int64, hashes []string) error {
	return s.executeEach(len(hashes), `INSERT INTO revision_attachments VALUES (?, ?)`,
		func(position int) []any { return []any{sequence, hashes[position]} })
}

var derivedTables = []string{"note_aliases", "note_links", "note_tags", "note_properties"}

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
	if err := s.storeValues(number, stored.values, values.values); err != nil {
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

func (s *session) storeValues(number int64, stored, wanted []propertyValue) error {
	without := func(values, others []propertyValue) []propertyValue {
		isThere := make(map[propertyValue]bool, len(others))
		for _, value := range others {
			isThere[value] = true
		}
		return slices.DeleteFunc(slices.Clone(values), func(value propertyValue) bool { return isThere[value] })
	}
	outdated, missing := without(stored, wanted), without(wanted, stored)
	err := s.executeEach(len(outdated), `DELETE FROM note_properties WHERE note = ? AND name = ? AND position = ?`,
		func(position int) []any { return []any{number, outdated[position].name, outdated[position].position} })
	if err != nil {
		return err
	}
	return s.executeEach(len(missing), `INSERT INTO note_properties VALUES (?, ?, ?, ?, ?)`, func(position int) []any {
		value := missing[position]
		return []any{number, value.name, value.position, value.key, value.isLink}
	})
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
	found.values, err = queryAll(s, func(row scanner) (value propertyValue, err error) {
		err = row.Scan(&value.name, &value.position, &value.key, &value.isLink)
		return value, err
	}, `SELECT name, position, value_key, is_link FROM note_properties WHERE note = ? ORDER BY name, position`, number)
	if err != nil {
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

// isSource returns the SQL condition that a note, under the alias n, is live and has a link to the note with the number ?1.
func (v Viewer) isSource() string {
	return `n.deleted_at IS NULL AND ` + v.sees("n") + ` AND n.number IN (
			SELECT l.note FROM note_links l WHERE l.target_key IN (` + v.leadingKeys() + `))`
}

// leadingKeys returns the SQL query for the keys with which a link leads to the note with the number ?1. Each of them is looked up once, however
// many links have it.
func (v Viewer) leadingKeys() string {
	return `SELECT k.key FROM (
			SELECT title_key AS key FROM notes WHERE number = ?1 UNION SELECT alias_key FROM note_aliases WHERE note = ?1) k
		WHERE ` + v.resolved("k.key") + ` = ?1`
}

// deriveStep is how long the write lock is held at a time, plus the time for one note. Other programs wait up to 10 s for
// it. Only tests change it.
var deriveStep = time.Second

// derivePause lets a waiting program take the lock. SQLite makes it try again every few milliseconds.
const derivePause = 20 * time.Millisecond

// quicklyRead is the size of a body with its properties that can be read while the lock is held. A larger one is read before.
const quicklyRead = 64 << 10

// deriveOutdated computes the derived data of every note that has none of this version, in steps. It can be stopped at any
// point and started again, and two programs can do it at once. It returns the problems of the notes for which it
// failed, and goes on with the others.
func (n *Notebook) deriveOutdated(ctx context.Context) (failures []error, err error) {
	const next = `SELECT n.number, n.id, octet_length(n.body) + octet_length(n.properties) FROM notes n LEFT JOIN derived_versions d ON d.note = n.number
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
			note, _, _ = s.loadAny(id) // If it is damaged, deriveAgain finds that too.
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
	note, number, err := s.loadAny(id)
	if err != nil {
		return err
	}
	key := titleKey(note.Title)
	if err := s.execute(`UPDATE notes SET title_key = ? WHERE number = ? AND title_key <> ?`, key, number, key); err != nil {
		return err
	}
	var aliases []string
	revisions, err := queryAll(s, scanText, `SELECT id FROM revisions WHERE note_id = ? ORDER BY sequence`, id)
	if err != nil {
		return err
	}
	for _, revisionID := range revisions {
		found, err := scanRevision(s.queryRow(`SELECT `+revisionColumns+` FROM revisions r WHERE r.id = ?`, revisionID))
		if err != nil {
			return err
		}
		if found.id == note.RevisionID {
			aliases = found.Aliases
		}
		if err := s.execute(`DELETE FROM revision_attachments WHERE revision = ?`, found.sequence); err != nil {
			return err
		}
		if err := s.indexRevision(found.sequence, attachmentHashes(found.Content)); err != nil {
			return err
		}
	}
	aliasesSince, err := s.storedAliasesSince(id, note.RevisionID, aliases)
	if err != nil {
		return err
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
