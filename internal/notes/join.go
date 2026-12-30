package notes

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vcoeur/knoten/internal/merge"
)

// Accept makes a received revision the current one of its note, on the server. It returns the position of the newest change, which
// proves later that the server still has this one.
//
// Everything before the revision must be here or have been received from the same sender, otherwise it returns ErrMissingParent.
// If the note has changed since, it returns ErrOutdated. A history over a limit gives ErrTooLong, and one that breaks a rule
// ErrBadRevision. Then what waited of it is gone. Accepting a revision again changes nothing.
//
// proof is what the call before returned, or that of SyncState. If it is not known here, the server was restored since, and
// nothing is accepted: with a newer proof, the device would never notice that what it sent before is gone. The error is then
// ErrUnknownPosition. Only the owner may use it.
func (n *Notebook) Accept(ctx context.Context, viewer Viewer, sender, noteID, revisionID string, proof Position) (newest Position, err error) {
	if err := viewer.require(owner); err != nil {
		return Position{}, err
	}
	err = retryIfChanged(func() error {
		var set receivedSet
		err := n.read(ctx, viewer, func(s *session) (err error) {
			if err := s.requireKnown(proof); err != nil {
				return err
			}
			if set, err = s.findReceived(sender, noteID, revisionID); err != nil || set.isHere() {
				return err
			}
			if !set.canReplace() {
				return fmt.Errorf("note %s: %w", Shorten(noteID), ErrOutdated)
			}
			if err := set.checkStep(); err != nil {
				return err
			}
			return s.readReceived(&set)
		})
		if err != nil {
			return err
		}
		return n.writeReading(ctx, viewer, owner, readContent(set.head.Content), func(s *session) error {
			if err := s.requireKnown(proof); err != nil {
				return err
			}
			current, err := s.requireUnchanged(set)
			if err != nil {
				return err
			}
			if !set.isHere() {
				if err := s.adopt(current, set); err != nil {
					return err
				}
			}
			if err := s.dropWaiting(sender, noteID); err != nil {
				return err
			}
			newest, err = s.newestPosition()
			return err
		})
	})
	if errors.Is(err, ErrBadRevision) || errors.Is(err, ErrTooLong) { // Otherwise the next try would find the same ones.
		dropErr := n.write(ctx, viewer, owner, func(s *session) error { return s.dropWaiting(sender, noteID) })
		err = errors.Join(err, dropErr)
	}
	return newest, err
}

// adopt makes the head of the set the current revision. The set continues from the current one, or there is no such note.
func (s *session) adopt(current currentRevision, set receivedSet) error {
	if err := s.storeNote(set.head); err != nil {
		return err
	}
	if err := s.storeReceived(set); err != nil {
		return err
	}
	isNew := current.revisionID == ""
	saved, err := s.indexSaved(set.noteID, isNew, set.aliasesSince)
	if err != nil {
		return err
	}
	return s.hideAsOrigin(saved, !isNew && !current.hidden)
}

// Merge joins, on a device, a received revision with the changes made here, and records that the server has it. If nothing was
// changed here, the note becomes as on the server. Otherwise the two versions become one, or, if they contradict each other, the
// server's version stays and the one of this device is kept as a separate note. device names this device in the title of that
// note. wanted is the note as Wanted returned it before the revision was asked for.
//
// proof is Newest of the part that named the revision. Without it, a server restored since could have lost the revision again, and
// the device would never notice.
//
// It returns ErrMissingParent and ErrBadRevision like Accept, and ErrChangedMeanwhile if the note is changed all the time. A merge is
// never refused because the result is over a limit. madeConflict tells that a separate note was made. Only the owner may use it.
func (n *Notebook) Merge(ctx context.Context, viewer Viewer, wanted WantedNote, revisionID, device string, proof Position) (madeConflict bool, err error) {
	if err := viewer.require(owner); err != nil {
		return false, err
	}
	err = retryIfChanged(func() error {
		plan, err := n.planMerge(ctx, viewer, wanted.NoteID, revisionID, device)
		if err != nil {
			return err
		}
		madeConflict = plan.separate != nil
		return n.writeReading(ctx, viewer, owner, plan.reading, func(s *session) error {
			if err := s.finishMerge(plan); err != nil {
				return err
			}
			if _, err := s.confirm(wanted.NoteID, revisionID); err != nil {
				return err
			}
			if err := s.keepProof(proof); err != nil {
				return err
			}
			// If the server has changed the note since, it is wanted again.
			if err := s.execute(`DELETE FROM sync_wanted WHERE note_id = ? AND change_number <= ?`, wanted.NoteID, wanted.Number); err != nil {
				return err
			}
			return s.dropWaiting(fromServer, wanted.NoteID)
		})
	})
	return madeConflict && err == nil, err
}

// mergePlan is what a merge will save, computed before the write lock is taken.
type mergePlan struct {
	received receivedSet
	// merged is nil if the note can become as on the server.
	merged  *revision
	reading *reading // Of the content that the note will have.
	// separate is the note that keeps the version of this device after a conflict, or nil.
	separate        *revision
	separateReading *reading
}

func (n *Notebook) planMerge(ctx context.Context, viewer Viewer, noteID, head, device string) (plan mergePlan, err error) {
	var mine Note
	var starts []state
	var hasTooManyStarts bool
	err = n.read(ctx, viewer, func(s *session) error {
		plan.received, err = s.findReceived(fromServer, noteID, head)
		if err != nil || plan.received.isHere() {
			return err
		}
		if err := s.readReceived(&plan.received); err != nil || plan.received.canReplace() {
			return err
		}
		if mine, _, err = s.load(noteID); err != nil {
			return err
		}
		newest, err := s.newestShared(plan.received)
		if hasTooManyStarts = len(newest) > mostStarts; err != nil || hasTooManyStarts {
			return err
		}
		for _, id := range newest {
			start, err := s.loadRevision(id)
			if err != nil {
				return err
			}
			starts = append(starts, start.state)
		}
		return nil
	})
	if err != nil || plan.received.isHere() {
		return plan, err
	}
	theirs := plan.received.head
	if plan.received.canReplace() {
		plan.reading = readContent(theirs.Content)
		return plan, nil
	}
	now := n.now()
	merged, reading, isConflict := keepTheirs(theirs.state, mine.state())
	if !hasTooManyStarts {
		if merged, reading, isConflict, err = mergeFromEach(starts, theirs.state, mine.state()); err != nil {
			return plan, err
		}
	}
	plan.reading = reading
	plan.merged = &revision{noteID: noteID, parentID: theirs.id, secondParentID: mine.RevisionID, noteCreated: theirs.noteCreated,
		created: max(now.UnixMilli(), theirs.created, mine.Updated.UnixMilli()), author: authorSync, state: merged}
	if isConflict {
		content, reading := separateContent(theirs.Content, mine.content(), now, device)
		plan.separateReading = reading
		plan.separate = &revision{noteID: newNoteID(now.UnixMilli()), noteCreated: now.UnixMilli(), created: now.UnixMilli(),
			author: conflictPrefix + noteID, state: state{Content: content, hidden: merged.hidden, deleted: mine.InTrash()}}
	}
	return plan, nil
}

// mostStarts is from how many shared revisions one merge is computed. Each one takes the time and memory of a whole merge, and more than
// two need several devices that merged the same versions, each without the others.
const mostStarts = 4

// newestShared returns the revisions that both versions have and that are not before another such one. Everything here leads to the
// current revision, so these are among those from which the set continues. Two sides that each merged the same two versions share
// both of them, and neither is before the other.
func (s *session) newestShared(set receivedSet) ([]string, error) {
	shared, err := jsonList(slices.Sorted(maps.Keys(set.continuesFrom)))
	if err != nil {
		return nil, err
	}
	return queryAll(s, scanText, `WITH RECURSIVE reached(id, is_before) AS (
			SELECT value, 0 FROM json_each(?1)
			UNION SELECT p.id, 1 FROM reached a JOIN revisions c ON c.id = a.id JOIN revisions p ON p.id IN (c.parent_id, c.second_parent_id))
		SELECT value FROM json_each(?1) WHERE value NOT IN (SELECT id FROM reached WHERE is_before) LIMIT ?2`, shared, mostStarts+1)
}

func (s *session) finishMerge(plan mergePlan) error {
	current, err := s.requireUnchanged(plan.received)
	switch {
	case err != nil:
		return err
	case plan.received.isHere():
		return nil
	case plan.merged == nil:
		return s.adopt(current, plan.received)
	default:
		return s.saveMerge(current, plan)
	}
}

func (s *session) saveMerge(current currentRevision, plan mergePlan) error {
	noteID := plan.received.noteID
	number, err := s.locate(noteID)
	if err != nil {
		return err
	}
	mineSince, err := s.loadAliasesSince(number)
	if err != nil {
		return err
	}
	if err := s.storeReceived(plan.received); err != nil {
		return err
	}
	if plan.merged.hidden { // Theirs can be visible, with files that agents uploaded here too.
		if err := s.forgetAgentUploads(noteID); err != nil {
			return err
		}
	}
	saved, err := s.save(*plan.merged, followAliases(earliest(plan.received.aliasesSince, mineSince), plan.merged.Aliases, plan.merged.created))
	if err != nil {
		return err
	}
	if plan.separate != nil {
		s.reading = plan.separateReading
		if _, err := s.save(*plan.separate, nil); err != nil {
			return err
		}
	}
	return s.hideAsOrigin(saved, !current.hidden)
}

// mergeFromEach merges from every newest shared revision. If the results differ, one side has taken back what the other one changed,
// or both have added the same, and which one is right cannot be known. So that is a conflict.
func mergeFromEach(starts []state, theirs, mine state) (merged state, found *reading, isConflict bool, err error) {
	if len(starts) == 0 {
		return mergeStates(nil, theirs, mine)
	}
	for position := range starts {
		next, nextFound, isConflict, err := mergeStates(&starts[position], theirs, mine)
		if err != nil || isConflict {
			return next, nextFound, isConflict, err
		}
		if position > 0 && !next.equal(merged) {
			merged, found, isConflict = keepTheirs(theirs, mine)
			return merged, found, isConflict, nil
		}
		merged, found = next, nextFound
	}
	return merged, found, false, nil
}

// keepTheirs is what becomes of the note after a conflict.
func keepTheirs(theirs, mine state) (kept state, found *reading, isConflict bool) {
	theirs.hidden = theirs.hidden || mine.hidden
	return theirs, readContent(theirs.Content), true
}

// mergeStates never fails because of a limit: what does not fit counts as a conflict.
func mergeStates(common *state, theirs, mine state) (merged state, found *reading, isConflict bool, err error) {
	var from *merge.Note
	if common != nil {
		note, err := common.forMerge()
		if err != nil {
			return state{}, nil, false, err
		}
		from = &note
	}
	theirNote, theirErr := theirs.forMerge()
	myNote, myErr := mine.forMerge()
	if err := errors.Join(theirErr, myErr); err != nil {
		return state{}, nil, false, err
	}
	result := merge.Notes(from, theirNote, myNote)
	if !result.Conflict {
		merged = state{hidden: result.Note.Hidden, deleted: result.Note.Deleted}
		if merged.Content, found, err = fitMerged(result.Note, theirs.Content, mine.Content); err == nil {
			return merged, found, false, nil
		}
		if !errors.Is(err, ErrTooLong) {
			return state{}, nil, false, err
		}
	}
	merged, found, isConflict = keepTheirs(theirs, mine)
	return merged, found, isConflict, nil
}

func (s state) forMerge() (merge.Note, error) {
	properties := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(s.Properties.String()), &properties); err != nil {
		return merge.Note{}, fmt.Errorf("read the properties: %w", err)
	}
	return merge.Note{Title: s.Title, Kind: s.Kind, Body: s.Body, Aliases: s.Aliases, Properties: properties, Hidden: s.hidden, Deleted: s.deleted}, nil
}

// fitMerged returns the content of a merged note, without the aliases of this device that are over a limit. It returns ErrTooLong if
// that is not enough.
func fitMerged(note merge.Note, theirs, mine Content) (Content, *reading, error) {
	properties, err := Properties{}.With(note.Properties, nil)
	if err != nil {
		return Content{}, nil, err
	}
	content := Content{Title: note.Title, Kind: note.Kind, Body: note.Body, Properties: properties}
	if content.Aliases, err = cleanAliases(note.Aliases, note.Title); err != nil {
		return Content{}, nil, err
	}
	found := readContent(content)
	if content.equal(theirs) || content.equal(mine) { // It was allowed there.
		return content, found, nil
	}
	isTheirs := map[string]bool{}
	for _, alias := range append([]string{theirs.Title}, theirs.Aliases...) {
		isTheirs[titleKey(alias)] = true
	}
	entries := len(found.links) + len(found.tags) + len(found.attachments)
	size := len(content.Title) + len(content.Properties.String())
	kept := []string{}
	for _, alias := range content.Aliases {
		if isTheirs[titleKey(alias)] || entries < MaxEntries && size+len(alias) <= MaxDetailsSize {
			kept = append(kept, alias)
			entries++
			size += len(alias)
		}
	}
	content.Aliases = kept
	if content, err = content.clean(); err != nil {
		return Content{}, nil, err
	}
	return content, found, found.checkCounts(len(content.Aliases))
}

// separateContent is the version of this device as a note of its own. It keeps the aliases that the server's version does not have,
// and the title if that is another one: the links with the others must still lead to the first note.
func separateContent(theirs, mine Content, now time.Time, device string) (Content, *reading) {
	isTheirs := map[string]bool{titleKey(theirs.Title): true}
	for _, alias := range theirs.Aliases {
		isTheirs[titleKey(alias)] = true
	}
	aliases := []string{}
	for _, alias := range append([]string{mine.Title}, mine.Aliases...) {
		if !isTheirs[titleKey(alias)] {
			aliases = append(aliases, alias)
		}
	}
	separate := mine
	separate.Title, separate.Aliases = conflictTitle(mine.Title, now, device), aliases
	found := readContent(separate)
	cleaned, err := separate.clean()
	if err == nil && found.checkCounts(len(cleaned.Aliases)) == nil {
		return cleaned, found
	}
	separate.Aliases = []string{}
	if separate.checkSize() != nil {
		separate.Title = mine.Title // As it was, so it fits.
	}
	return separate, found
}

// conflictTitle returns "Title (conflict, date, device)", shortened to what a title can have.
func conflictTitle(title string, now time.Time, device string) string {
	device = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("[]|#\\\u2028\u2029", r) || r == utf8.RuneError {
			return '-'
		}
		return r
	}, device)
	const longestDevice = 100
	for len(device) > longestDevice {
		_, size := utf8.DecodeLastRuneInString(device)
		device = device[:len(device)-size]
	}
	details := []string{"conflict", now.Format(time.DateOnly)}
	if device = strings.TrimSpace(device); device != "" {
		details = append(details, device)
	}
	ending := " (" + strings.Join(details, ", ") + ")"
	for start := title; start != ""; {
		if whole, err := cleanTitle(strings.TrimSpace(start) + ending); err == nil {
			return whole
		}
		_, size := utf8.DecodeLastRuneInString(start)
		start = start[:len(start)-size]
	}
	return strings.TrimSpace(ending)
}

// isConflictNote lets SQLite use the index of these revisions.
const isConflictNote = `substr(f.author, 1, 9) = 'conflict:'`

// hideAsOrigin applies the rule that a conflict note is hidden with its origin, after sync has stored a note that can be either.
// wasVisible tells whether agents could see the note here until now.
func (s *session) hideAsOrigin(saved Note, wasVisible bool) error {
	if saved.Hidden {
		return s.hideConflictNotes(saved.ID, wasVisible)
	}
	var isOriginHidden bool
	err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM revisions f JOIN notes o ON o.id = substr(f.author, 10)
		WHERE f.note_id = ? AND `+isConflictNote+` AND o.hidden = 1)`, saved.ID).Scan(&isOriginHidden)
	if err != nil || !isOriginHidden {
		return err
	}
	return s.hideUnlessShown(saved.ID)
}

// hideConflictNotes hides the notes that keep a version of a hidden note. If the note was hidden before, the owner may have shown
// them again since, and then they stay visible.
func (s *session) hideConflictNotes(originID string, wasVisible bool) error {
	visible, err := queryAll(s, scanText, `SELECT DISTINCT n.id FROM revisions f JOIN notes n ON n.id = f.note_id
		WHERE f.author = ? AND `+isConflictNote+` AND n.hidden = 0 ORDER BY n.id`, conflictPrefix+originID)
	for _, id := range visible {
		if wasVisible {
			err = s.hide(id)
		} else {
			err = s.hideUnlessShown(id)
		}
		if err != nil {
			return err
		}
	}
	return err
}

// hideUnlessShown hides a visible note that never was hidden. Otherwise the owner has shown it.
func (s *session) hideUnlessShown(id string) error {
	var wasShown bool
	err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM revisions WHERE note_id = ? AND hidden = 1)`, id).Scan(&wasShown)
	if err != nil || wasShown {
		return err
	}
	return s.hide(id)
}

// hide adds a revision that only hides the note. The server and each device do this by themselves, so everything in the revision
// comes from its parent: then they all make the same one, and there is nothing to merge.
func (s *session) hide(id string) error {
	current, number, err := s.load(id)
	if err != nil {
		return err
	}
	if err := s.forgetAgentUploads(id); err != nil {
		return err
	}
	hidden := revision{noteID: id, parentID: current.RevisionID, created: current.Updated.UnixMilli(),
		noteCreated: current.Created.UnixMilli(), author: authorSync, state: current.state()}
	hidden.hidden = true
	hidden.id = hidden.hidingID()
	if err := s.storeNote(hidden); err != nil {
		return err
	}
	sequence, err := s.storeRevision(hidden)
	if err != nil {
		return err
	}
	// Nothing else that is derived changes, so the text, which can be long, is not read while the others wait.
	err = s.execute(`INSERT INTO revision_attachments SELECT ?, u.hash FROM revision_attachments u JOIN revisions r ON r.sequence = u.revision
		WHERE r.id = ?`, sequence, current.RevisionID)
	if err != nil {
		return err
	}
	if err := s.execute(`DELETE FROM `+agentSearchTable+` WHERE rowid = ?`, number); err != nil {
		return err
	}
	return s.hideConflictNotes(id, true)
}

// hidingPrefix starts the ids of the revisions made by hide, and check refuses it in all others. Ids are random otherwise, so none
// of them starts like this by chance.
const hidingPrefix = "HIDDENBY"

// hidingID follows from everything else in the revision. So nobody can use the id first for something else, and then keep the note
// visible.
func (r revision) hidingID() string {
	r.id = ""
	return hidingPrefix + base32.StdEncoding.EncodeToString(r.hash())[:26-len(hidingPrefix)]
}
