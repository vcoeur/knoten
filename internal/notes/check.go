package notes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/store"
)

// Problem is something wrong that Check found.
type Problem struct {
	// NoteID is empty if the problem belongs to no note, or if the damage hides which one.
	NoteID string
	// Detail says what is wrong, in words.
	Detail string
	// Repairable means that no content is wrong and that Repair corrects it.
	Repairable bool
}

// Check reads everything and returns what is wrong, or an empty list. An error means that the check itself could not
// be finished. Only the owner may do it.
//
// It checks the database file, then that every revision matches its hash and has its parents, that each note is
// equal to its latest revision, that the schema is there, that attachments match their hash, and that search, links, tags, the values of
// properties and the numbers for sync match the notes.
//
// An attachment that a note refers to and that is not stored is no problem: it can still come from another device, and a text can
// give any hash as an example. WantedFiles lists these.
func (n *Notebook) Check(ctx context.Context, viewer Viewer) ([]Problem, error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	problems := []Problem{}
	if err := n.store.Check(ctx); errors.Is(err, store.ErrDamaged) {
		problems = append(problems, Problem{Detail: err.Error()})
	} else if err != nil {
		return nil, err
	}
	err := n.read(ctx, viewer, func(s *session) error {
		check := checker{s, &problems}
		// A part that cannot be read is a problem too, and must not hide what the other parts would find.
		for _, part := range []struct {
			name  string
			check func() error
		}{{"notes", check.notes}, {"revisions", check.strayRevisions}, {"search", check.straySearchRows}, {"attachments", check.attachments}} {
			if err := part.check(); err != nil {
				check.report("", false, "the %s cannot be read: %v", part.name, err)
			}
		}
		return ctx.Err()
	})
	// After an error of the disk, SQLite ends the transaction by itself, so ending it fails too. The problems say why.
	if err != nil && (ctx.Err() != nil || len(problems) == 0) {
		return nil, err
	}
	slices.SortStableFunc(problems, func(a, b Problem) int { return strings.Compare(a.NoteID, b.NoteID) })
	return problems, nil
}

type checker struct {
	*session
	problems *[]Problem
}

func (c checker) report(noteID string, repairable bool, format string, arguments ...any) {
	*c.problems = append(*c.problems, Problem{noteID, fmt.Sprintf(format, arguments...), repairable})
}

func (c checker) notes() error {
	ids, err := queryAll(c.session, scanText, `SELECT id FROM notes ORDER BY id`)
	if err != nil {
		return err
	}
	if !slices.Contains(ids, SchemaID) {
		c.report(SchemaID, false, "the note with the schema is missing")
	}
	for _, id := range ids {
		if err := c.note(id); err != nil {
			c.report(id, false, "the note cannot be read: %v", err)
		}
	}
	return nil
}

func (c checker) note(id string) error {
	note, number, err := c.loadAny(id)
	if err != nil {
		return err
	}
	var storedKey string
	if err := c.queryRow(`SELECT title_key FROM notes WHERE number = ?`, number).Scan(&storedKey); err != nil {
		return err
	}
	if storedKey != titleKey(note.Title) {
		c.report(id, true, "the key used to look up the title is wrong")
	}
	history, err := c.history(note)
	if err != nil {
		return err
	}
	found, err := c.loadDerived(number)
	if err != nil {
		c.report(id, true, "the links, the tags, the property values or the search entry cannot be read: %v", err)
		return nil
	}
	if !found.equal(c.derive(note, history.aliasesSince)) {
		c.report(id, true, "the links, the tags, the property values or the search entry do not match the note")
	}
	var isCurrent bool
	err = c.queryRow(`SELECT EXISTS (SELECT 1 FROM derived_versions WHERE note = ? AND version = ?)`, number, c.version).Scan(&isCurrent)
	if err != nil {
		return err
	}
	if !isCurrent {
		c.report(id, true, "the links, the tags, the property values and the search entry are not marked as made by this version of knoten")
	}
	return c.sync(id, number)
}

func (c checker) sync(id string, number int64) error {
	var isNumbered, isConfirmedElsewhere bool
	err := c.queryRow(`SELECT EXISTS (SELECT 1 FROM note_sync y JOIN changes c ON c.number = y.change_number WHERE y.note = ?1),
		EXISTS (SELECT 1 FROM note_sync y WHERE y.note = ?1 AND y.confirmed_id NOT IN (SELECT id FROM revisions WHERE note_id = ?2))`,
		number, id).Scan(&isNumbered, &isConfirmedElsewhere)
	if err != nil {
		return err
	}
	if !isNumbered {
		c.report(id, true, "the last change has no number, so other devices would not get it")
	}
	if isConfirmedElsewhere {
		c.report(id, true, "the revision that the server confirmed is not one of the note")
	}
	return nil
}

// noteHistory is what the revisions of a note say about it.
type noteHistory struct {
	current      *revision
	aliasesSince map[string]int64
}

// history checks the revisions of a note, one at a time because they may be large, and compares the note with them.
func (c checker) history(note Note) (noteHistory, error) {
	var history noteHistory
	parentsOf := map[string][]string{}
	hasChild := map[string]bool{}
	noteCreatedIn := map[string]int64{}
	merges := 0
	sequenceOf := map[string]int64{}
	isAfterGap := map[string]bool{} // It has a withheld parent.
	var lastGap int64
	_, err := queryAll(c.session, func(row scanner) (none struct{}, err error) {
		found, err := scanRevision(row)
		if err != nil {
			return none, err
		}
		if !bytes.Equal(found.hash(), found.storedHash) {
			c.report(note.ID, false, "revision %s does not match its hash", found.id)
		}
		if !isAuthor(found.author) {
			c.report(note.ID, false, "revision %s has no valid author", found.id)
		}
		// Two imports of one note can have different dates. The merge that joins them keeps that of its first parent.
		noteCreatedIn[found.id] = found.noteCreated
		created, hasParent := noteCreatedIn[found.parentID]
		if hasParent && found.noteCreated != created || found.id == note.RevisionID && found.noteCreated != note.Created.UnixMilli() {
			c.report(note.ID, false, "revision %s gives another date for the creation of the note", found.id)
		}
		if found.secondParentID != "" {
			merges++
		}
		sequenceOf[found.id] = found.sequence
		if found.parentWithheld {
			isAfterGap[found.id], lastGap = true, found.sequence
		}
		if found.id == note.RevisionID {
			history.current = &found
		}
		parentsOf[found.id] = []string{}
		for _, parent := range []string{found.parentID, found.secondParentID} {
			if parent != "" {
				parentsOf[found.id] = append(parentsOf[found.id], parent)
				hasChild[parent] = true
			}
		}
		return none, c.revisionAttachments(found)
	}, `SELECT `+revisionColumns+` FROM revisions r WHERE r.note_id = ? ORDER BY r.sequence`, note.ID)
	if err != nil {
		return history, err
	}
	roots := 0
	for _, id := range slices.Sorted(maps.Keys(parentsOf)) {
		if len(parentsOf[id]) == 0 && !isAfterGap[id] {
			roots++
		}
		for _, parent := range parentsOf[id] {
			if _, exists := parentsOf[parent]; !exists {
				c.report(note.ID, false, "revision %s is missing: it is the parent of %s", parent, id)
			}
		}
		// The revisions that replaced this one may have been withheld.
		isBeforeGap := sequenceOf[id] < lastGap
		if !hasChild[id] && id != note.RevisionID && !isBeforeGap {
			c.report(note.ID, false, "revision %s is later than the note, or belongs to nothing", id)
		}
	}
	// A merge can join two first revisions. Everything leads to the current revision, or was reported above.
	if roots > 1+merges || roots == 0 && lastGap == 0 {
		c.report(note.ID, false, "the history has %d first revisions instead of 1", roots)
	}
	c.compareWithCurrent(note, history, hasChild[note.RevisionID])
	if history.current != nil {
		history.aliasesSince, err = c.storedAliasesSince(note.ID, note.RevisionID, history.current.Aliases)
	}
	return history, err
}

func (c checker) compareWithCurrent(note Note, history noteHistory, isReplaced bool) {
	if history.current == nil {
		c.report(note.ID, false, "revision %s is missing: it is the latest of the note", note.RevisionID)
		return
	}
	if isReplaced {
		c.report(note.ID, false, "the note is an old version: revision %s has been replaced since", note.RevisionID)
	}
	current := *history.current
	if !note.state().equal(current.state) {
		c.report(note.ID, false, "the note differs from its latest revision, %s", current.id)
	}
	datesMatch := note.Updated.Equal(timeFrom(current.created)) && (!note.InTrash() || note.Deleted.Equal(note.Updated))
	if !datesMatch {
		c.report(note.ID, false, "the dates of the note differ from those of its latest revision")
	}
}

func (c checker) revisionAttachments(found revision) error {
	stored, err := queryAll(c.session, scanText, `SELECT hash FROM revision_attachments WHERE revision = ? ORDER BY hash`, found.sequence)
	if err != nil {
		return err
	}
	if !slices.Equal(stored, attachmentHashes(found.Content)) {
		c.report(found.noteID, true, "the list of attachments of revision %s does not match its text", found.id)
	}
	return nil
}

func (c checker) strayRevisions() error {
	strays, err := queryAll(c.session, scanText, `SELECT DISTINCT note_id FROM revisions WHERE note_id NOT IN (SELECT id FROM notes)`)
	for _, id := range strays {
		c.report(id, false, "the note is missing, but it has revisions")
	}
	return err
}

func (c checker) straySearchRows() error {
	for _, table := range []string{ownerSearchTable, agentSearchTable} {
		var strays int
		err := c.queryRow(`SELECT count(*) FROM ` + table + ` WHERE rowid NOT IN (SELECT number FROM notes)`).Scan(&strays)
		if err != nil {
			return err
		}
		if strays > 0 {
			c.report("", true, "%s has %d entries for notes that do not exist", table, strays)
		}
	}
	return nil
}

func (c checker) attachments() error {
	type stored struct {
		size int64
		hash string
	}
	all, err := queryAll(c.session, func(row scanner) (found stored, err error) {
		err = row.Scan(&found.size, &found.hash)
		return found, err
	}, `SELECT size, hash FROM attachments WHERE hash IS NOT NULL ORDER BY number`)
	if err != nil {
		return err
	}
	for _, attachment := range all {
		if err := c.attachment(attachment.hash, attachment.size); err != nil {
			if err := c.reportAttachment(attachment.hash, err); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c checker) attachment(contentHash string, size int64) error {
	content := newAttachmentCheck(contentHash, size)
	for position := 0; content.isIncomplete(); position++ {
		piece, err := c.loadPiece(contentHash, position)
		if err != nil {
			return err
		}
		content.add(piece)
	}
	return content.result()
}

// reportAttachment names the notes that refer to a damaged attachment, or reports it alone.
func (c checker) reportAttachment(contentHash string, damage error) error {
	users, err := queryAll(c.session, scanText, `SELECT DISTINCT r.note_id
		FROM revision_attachments u JOIN revisions r ON r.sequence = u.revision WHERE u.hash = ?`, contentHash)
	if err != nil {
		return err
	}
	if len(users) == 0 {
		users = []string{""}
	}
	for _, noteID := range users {
		c.report(noteID, false, "attachment %s: %v", contentHash, damage)
	}
	return nil
}

// Repair computes again everything that is derived from the notes: search, links, tags, the values of properties and the lists of
// attachments. A note without a valid number for sync gets a new one. The list of consulted notes stays: nothing else tells what was
// in it. It never changes a note, a revision or an attachment. Only the owner may do it.
//
// It works in steps, so other programs can write meanwhile, but until it returns a search can miss notes. If it is stopped,
// New does the rest. A note that is too damaged is left as it is, and the error names it.
func (n *Notebook) Repair(ctx context.Context, viewer Viewer) error {
	err := n.write(ctx, viewer, owner, func(s *session) error {
		for _, statement := range []string{
			`DELETE FROM derived_versions`,
			`DELETE FROM note_aliases WHERE note NOT IN (SELECT number FROM notes)`,
			`DELETE FROM note_links WHERE note NOT IN (SELECT number FROM notes)`,
			`DELETE FROM note_tags WHERE note NOT IN (SELECT number FROM notes)`,
			`DELETE FROM note_properties WHERE note NOT IN (SELECT number FROM notes)`,
			`DELETE FROM revision_attachments WHERE revision NOT IN (SELECT sequence FROM revisions)`,
			`DELETE FROM consulted_notes WHERE note NOT IN (SELECT number FROM notes)`,
			`DELETE FROM note_sync WHERE note NOT IN (SELECT number FROM notes) OR change_number NOT IN (SELECT number FROM changes)`,
			`UPDATE note_sync SET confirmed_id = NULL WHERE confirmed_id NOT IN (
				SELECT r.id FROM revisions r JOIN notes n ON n.id = r.note_id WHERE n.number = note_sync.note)`,
		} {
			if err := s.execute(statement); err != nil {
				return err
			}
		}
		unnumbered, err := queryAll(s, func(row scanner) (number int64, err error) {
			err = row.Scan(&number)
			return number, err
		}, `SELECT number FROM notes WHERE number NOT IN (SELECT note FROM note_sync) ORDER BY number`)
		if err != nil {
			return err
		}
		for _, number := range unnumbered {
			if err := s.numberChange(number); err != nil {
				return err
			}
		}
		for _, table := range []string{ownerSearchTable, agentSearchTable} {
			if err := s.recreateTable(table); err != nil {
				return fmt.Errorf("rebuild search: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	failures, err := n.deriveOutdated(ctx)
	if err != nil {
		return fmt.Errorf("repair: %w", err)
	}
	return errors.Join(failures...)
}

// recreateTable also works when the table is too damaged to be emptied.
func (s *session) recreateTable(table string) error {
	var definition string
	if err := s.queryRow(`SELECT sql FROM sqlite_schema WHERE name = ?`, table).Scan(&definition); err != nil {
		return err
	}
	if err := s.execute(`DROP TABLE ` + table); err != nil {
		return err
	}
	return s.execute(definition)
}
