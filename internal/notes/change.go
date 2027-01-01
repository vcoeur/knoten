package notes

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Change says what an edit changes. A nil field stays as it is.
type Change struct {
	Title *string
	Kind  *string
	Body  *string
	// Aliases replaces the whole list. If the title changes too, the old title is still added.
	Aliases    *[]string
	Properties *Properties
	// Hidden may only be changed by the owner.
	Hidden *bool
	// RevisionID names the revision that the edit adds, which it then does even if nothing differs. If the answer never comes, the
	// caller can look whether there is such a revision. An earlier edit that is still on its way is refused when it arrives,
	// because it started from the revision before. Only the owner may give an id: whether it is free can tell of hidden notes.
	RevisionID *string
}

// Create adds a note. Only the owner may create a hidden one. A note that does not fit the schema is refused with a *BrokenRulesError.
//
// An agent is not told that a hidden note already has the title: its note is created. The owner then sees two notes
// with one title, which EqualTitles lists, and for the owner links lead to the hidden one.
func (n *Notebook) Create(ctx context.Context, viewer Viewer, content Content, hidden bool) (Note, error) {
	needed := agentAppending
	if hidden {
		needed = owner
	}
	return n.create(ctx, viewer, needed, content, func(s *session, content Content) (Note, error) {
		return s.createNow(newNoteID(s.now), content, hidden)
	})
}

// createNow adds a note that a person or an agent has just made, so the rules hold for it.
func (s *session) createNow(id string, content Content, hidden bool) (Note, error) {
	if err := s.requireFit(id, content, nil); err != nil {
		return Note{}, err
	}
	return s.create(revision{noteID: id, created: s.now, noteCreated: s.now, author: s.viewer.author(),
		state: state{Content: content, hidden: hidden}})
}

func (n *Notebook) create(ctx context.Context, viewer Viewer, needed role, content Content,
	save func(*session, Content) (Note, error)) (created Note, err error) {
	if err := viewer.require(needed); err != nil {
		return Note{}, err
	}
	if content, err = content.clean(); err != nil {
		return Note{}, err
	}
	ready := readContent(content)
	if err := ready.checkCounts(len(content.Aliases)); err != nil {
		return Note{}, err
	}
	err = n.writeReading(ctx, viewer, needed, ready, func(s *session) error {
		created, err = save(s, content)
		return err
	})
	return created, err
}

func (s *session) create(first revision) (Note, error) {
	if first.Kind == kindSchema {
		return Note{}, fmt.Errorf("%w: %q is only for the note with the schema", ErrBadKind, kindSchema)
	}
	if !first.deleted {
		if err := s.checkTitleFree(first.Title, first.noteID); err != nil {
			return Note{}, err
		}
	}
	if err := s.checkNewAttachments(first.Content, first.noteID); err != nil {
		return Note{}, err
	}
	return s.save(first, nil)
}

// Imported is a note that comes from somewhere else.
type Imported struct {
	// ID is a UUID in lowercase, which no other note may have, not even one in the trash.
	ID string
	// Created and Updated are kept to the millisecond. Updated cannot be the earlier one, nor in the future: later edits
	// would get the same date.
	Created time.Time
	Updated time.Time
	// Deleted is the zero time for a live note. Otherwise the note goes straight to the trash. It cannot be earlier than Updated,
	// nor in the future.
	Deleted time.Time
	Content Content
	Hidden  bool
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-([0-9a-f]{4}-){3}[0-9a-f]{12}$`)

// clockDifference is how far the clock of the computer that a note comes from can be ahead.
const clockDifference = 5 * time.Minute

// Import adds a note that already has an id and dates. Its first revision has the date of the last change, and its author
// is "import". It returns ErrBadImport if the id or the dates cannot be used, and ErrTitleTaken like Create. Only
// the owner may do it.
//
// The schema does not matter here, because notes that link to each other come one after the other. MisfitImports checks them together.
//
// A deleted note is never live, so it neither needs nor takes a free title. Like every note in the trash, it has the date of its
// deletion as that of its last change, so Updated is checked but not kept.
func (n *Notebook) Import(ctx context.Context, viewer Viewer, imported Imported) (Note, error) {
	return n.create(ctx, viewer, owner, imported.Content, func(s *session, content Content) (Note, error) {
		last, err := imported.lastDate(timeFrom(s.now))
		if err != nil {
			return Note{}, err
		}
		if isTaken, err := s.hasNote(imported.ID); err != nil {
			return Note{}, err
		} else if isTaken {
			return Note{}, fmt.Errorf("%w: there is already a note with the id %s", ErrBadImport, imported.ID)
		}
		return s.create(revision{noteID: imported.ID, created: last.UnixMilli(), noteCreated: imported.Created.UnixMilli(),
			author: authorImport, state: state{Content: content, hidden: imported.Hidden, deleted: !imported.Deleted.IsZero()}})
	})
}

// hasNote tells whether any note has this id, also one that the viewer may not know of.
func (s *session) hasNote(id string) (isThere bool, err error) {
	err = s.queryRow(`SELECT EXISTS (SELECT 1 FROM notes WHERE id = ?)`, id).Scan(&isThere)
	return isThere, err
}

// CheckImport returns the error that Import would return because of the note itself, and saves nothing. It does not look at the
// other notes, so the title or the id can still be taken. Only the owner may use it.
func (n *Notebook) CheckImport(_ context.Context, viewer Viewer, imported Imported) error {
	if err := viewer.require(owner); err != nil {
		return err
	}
	content, err := imported.Content.clean()
	if err != nil {
		return err
	}
	if err := readContent(content).checkCounts(len(content.Aliases)); err != nil {
		return err
	}
	_, err = imported.lastDate(n.now())
	return err
}

// lastDate checks the id and the dates, and returns the date of the first revision.
func (i Imported) lastDate(now time.Time) (time.Time, error) {
	if !idPattern.MatchString(i.ID) {
		return time.Time{}, fmt.Errorf("%w: %q is not a UUID in lowercase", ErrBadImport, i.ID)
	}
	last := i.Updated
	if i.Created.IsZero() || last.Before(i.Created) {
		return time.Time{}, fmt.Errorf("%w: it was created on %v and changed on %v", ErrBadImport, i.Created, last)
	}
	if !i.Deleted.IsZero() {
		if i.Deleted.Before(last) {
			return time.Time{}, fmt.Errorf("%w: it was changed on %v and deleted on %v", ErrBadImport, last, i.Deleted)
		}
		last = i.Deleted
	}
	if i.Created.UTC().Year() < 1 || last.UTC().Year() > 9999 {
		return time.Time{}, fmt.Errorf("%w: its dates must be in the years 1 to 9999", ErrBadImport)
	}
	if last.After(now.Add(clockDifference)) {
		return time.Time{}, fmt.Errorf("%w: its last date is %v, which is in the future", ErrBadImport, last)
	}
	return last, nil
}

// Edit changes a note. startedFrom is the revision that the editor was shown. If the note has another one by now,
// nothing is changed and the error is a *ConflictError. An edit that changes nothing adds no revision, unless it names one. An edit that
// makes the note break a rule, which it did not break before, is refused with a *BrokenRulesError.
//
// If an edit with a RevisionID arrives twice, the second one returns the note as the first one left it, or a *ConflictError if the
// note differs from what it asks for by then. The id of any other revision is refused with ErrBadID.
func (n *Notebook) Edit(ctx context.Context, viewer Viewer, id, startedFrom string, change Change) (Note, error) {
	needed := agentWriting
	if change.Hidden != nil || change.RevisionID != nil {
		needed = owner
	}
	return n.revise(ctx, viewer, needed, id, change.RevisionID, func(s *session, current Note) (state, error) {
		next := current.state()
		replaceIfGiven(&next.Title, change.Title)
		replaceIfGiven(&next.Kind, change.Kind)
		replaceIfGiven(&next.Body, change.Body)
		replaceIfGiven(&next.Aliases, change.Aliases)
		replaceIfGiven(&next.Properties, change.Properties)
		replaceIfGiven(&next.hidden, change.Hidden)
		if change.RevisionID != nil && *change.RevisionID == current.RevisionID {
			if same, err := next.after(current); err == nil && same.equal(current.state()) {
				return next, nil // The same request once more: revise adds nothing.
			}
		}
		if err := requireLive(current, startedFrom); err != nil {
			return state{}, err
		}
		if change.RevisionID != nil {
			return next, s.requireNewRevisionID(*change.RevisionID)
		}
		return next, nil
	})
}

func replaceIfGiven[T any](field *T, value *T) {
	if value != nil {
		*field = *value
	}
}

// Append adds text at the end of a note, on a new line. It replaces nothing, so it needs no revision to start from.
func (n *Notebook) Append(ctx context.Context, viewer Viewer, id, text string) (Note, error) {
	return n.update(ctx, viewer, agentAppending, id, func(s *session, current Note) (state, error) {
		if err := requireLive(current, current.RevisionID); err != nil {
			return state{}, err
		}
		next := current.state()
		if text != "" && next.Body != "" && !strings.HasSuffix(next.Body, "\n") {
			next.Body += "\n"
		}
		next.Body += text
		return next, nil
	})
}

// Delete moves a note to the trash. Its title is then free for another note. A source that has literature notes is refused with a
// *BrokenRulesError.
func (n *Notebook) Delete(ctx context.Context, viewer Viewer, id, startedFrom string) (Note, error) {
	return n.update(ctx, viewer, agentWriting, id, func(s *session, current Note) (state, error) {
		if err := requireLive(current, startedFrom); err != nil {
			return state{}, err
		}
		next := current.state()
		next.deleted = true
		return next, nil
	})
}

// Restore takes a note out of the trash. It returns ErrTitleTaken if another note has the title by now. Then a new title
// can be given, and the old one becomes an alias. An empty one keeps the title as it is.
func (n *Notebook) Restore(ctx context.Context, viewer Viewer, id, startedFrom, newTitle string) (Note, error) {
	return n.update(ctx, viewer, agentWriting, id, func(s *session, current Note) (state, error) {
		if err := requireInTrash(current, startedFrom); err != nil {
			return state{}, err
		}
		next := current.state()
		next.deleted = false
		if newTitle != "" {
			next.Title = newTitle
		}
		return next, nil
	})
}

// Revert brings back the content of an earlier revision of the note, as a new revision. It keeps the hidden switch
// as it is now, and every title that the note has had since stays an alias, so that no link breaks.
func (n *Notebook) Revert(ctx context.Context, viewer Viewer, id, startedFrom, revisionID string) (Note, error) {
	return n.update(ctx, viewer, agentWriting, id, func(s *session, current Note) (state, error) {
		if err := requireLive(current, startedFrom); err != nil {
			return state{}, err
		}
		earlier, err := s.loadRevision(revisionID)
		if err != nil {
			return state{}, err
		}
		if earlier.noteID != id {
			return state{}, fmt.Errorf("revision %s of note %s: %w", Shorten(revisionID), Shorten(id), ErrNotFound)
		}
		next := current.state()
		next.Content = earlier.Content
		next.Aliases = slices.Concat(earlier.Aliases, current.Aliases)
		return next, nil
	})
}

// Purge removes a note that is in the trash, and its whole history, for good. Only the owner may do it.
// Its attachments stay until RemoveUnusedAttachments.
func (n *Notebook) Purge(ctx context.Context, viewer Viewer, id, startedFrom string) error {
	return n.write(ctx, viewer, owner, func(s *session) error {
		current, number, err := s.load(id)
		if err != nil {
			return err
		}
		if err := requireInTrash(current, startedFrom); err != nil {
			return err
		}
		if err := s.execute(`DELETE FROM waiting_revisions WHERE note_id = ?`, id); err != nil { // They hold the purged text too.
			return err
		}
		// A device that heard from this database after the purge must notice if it is put back to a backup from before.
		if _, err := s.drawChange(); err != nil {
			return err
		}
		return s.execute(`DELETE FROM notes WHERE number = ?`, number) // The other tables follow. Search has no trash.
	})
}

func requireLive(current Note, startedFrom string) error {
	if startedFrom != current.RevisionID {
		return &ConflictError{current}
	}
	if current.InTrash() {
		return fmt.Errorf("note %s: %w", current.ID, ErrInTrash)
	}
	return nil
}

func requireInTrash(current Note, startedFrom string) error {
	if startedFrom != current.RevisionID {
		return &ConflictError{current}
	}
	if !current.InTrash() {
		return fmt.Errorf("note %s: %w", current.ID, ErrNotInTrash)
	}
	return nil
}

// update replaces the state of a note by what decide returns, unless that is the same.
func (n *Notebook) update(ctx context.Context, viewer Viewer, needed role, id string,
	decide func(*session, Note) (state, error)) (Note, error) {
	return n.revise(ctx, viewer, needed, id, nil, decide)
}

// revise is update that adds a revision with this id, if there is one, even if the state is the same.
//
// It decides twice. The first time is only to know the new text and read it, which can take long, while other programs can
// still write. If the note has changed when the lock is taken, the second decision is about the changed note.
func (n *Notebook) revise(ctx context.Context, viewer Viewer, needed role, id string, revisionID *string,
	decide func(*session, Note) (state, error)) (updated Note, err error) {
	if err := viewer.require(needed); err != nil {
		return Note{}, err
	}
	var current Note
	var next state
	decideNow := func(s *session) (err error) {
		if current, _, err = s.load(id); err != nil {
			return err
		}
		if next, err = decide(s, current); err != nil {
			return err
		}
		next, err = next.after(current)
		return err
	}
	checkCounts := func(found *reading) error {
		if next.Content.equal(current.content()) {
			return nil
		}
		return found.checkCounts(len(next.Aliases))
	}
	if err := n.read(ctx, viewer, decideNow); err != nil {
		return Note{}, err
	}
	ready := readContent(next.Content)
	if err := checkCounts(ready); err != nil {
		return Note{}, err
	}
	err = n.writeReading(ctx, viewer, needed, ready, func(s *session) error {
		if err := decideNow(s); err != nil {
			return err
		}
		if err := checkCounts(s.readingOf(next.Content)); err != nil {
			return err
		}
		if next.equal(current.state()) && (revisionID == nil || *revisionID == current.RevisionID) {
			updated = current
			return nil
		}
		updated, err = s.replace(current, next, revisionID)
		return err
	})
	return updated, err
}

// after applies the rules to a state that will replace the current one of a note. If the content stays the same, no rule
// or limit of the content can refuse it: moving a note to the trash must always work.
func (s state) after(current Note) (state, error) {
	if s.Content.equal(current.content()) {
		return s, nil
	}
	if titleKey(strings.TrimSpace(s.Title)) != titleKey(current.Title) {
		s.Aliases = append(slices.Clone(s.Aliases), current.Title)
	}
	var err error
	s.Content, err = s.Content.clean()
	return s, err
}

func (s *session) replace(current Note, next state, revisionID *string) (Note, error) {
	previous := current.state()
	becomesLive := previous.deleted && !next.deleted
	if previous.Kind == KindSource && !previous.deleted && (next.deleted || next.Kind != KindSource) {
		if err := s.requireNoLiterature(current.ID); err != nil {
			return Note{}, err
		}
	}
	if current.ID != SchemaID {
		if err := s.requireFit(current.ID, next.Content, &previous.Content); err != nil {
			return Note{}, err
		}
	}
	if titleKey(next.Title) != titleKey(previous.Title) || becomesLive {
		if err := s.checkTitleFree(next.Title, current.ID); err != nil {
			return Note{}, err
		}
	}
	if err := s.checkNewAttachments(next.Content, current.ID); err != nil {
		return Note{}, err
	}
	if next.hidden && !previous.hidden {
		if err := s.forgetAgentUploads(current.ID); err != nil {
			return Note{}, err
		}
	}
	added := revision{noteID: current.ID, parentID: current.RevisionID, noteCreated: current.Created.UnixMilli(),
		created: max(s.now, current.Updated.UnixMilli()), // The clock may have been set back.
		author:  s.viewer.author(), state: next}
	replaceIfGiven(&added.id, revisionID)
	saved, err := s.save(added, nil)
	if err != nil || !next.hidden || previous.hidden {
		return saved, err
	}
	return saved, s.hideConflictNotes(saved.ID, true)
}

// checkTitleFree looks only at the notes that the viewer may see. The database itself allows equal titles.
func (s *session) checkTitleFree(title, id string) error {
	var holder string
	err := s.queryRow(`SELECT id FROM notes n WHERE title_key = ? AND deleted_at IS NULL AND id <> ? AND `+s.viewer.sees("n")+`
		ORDER BY `+firstByTitle("n")+` LIMIT 1`, titleKey(title), id).Scan(&holder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &TitleTakenError{title, holder}
}

// save writes the next revision of a note, makes the note match it, and updates what is derived from the note. It gives the
// revision an id, unless it has one. A note with the id of this one is replaced. aliasesSince is as for indexSaved.
func (s *session) save(added revision, aliasesSince map[string]int64) (Note, error) {
	if added.id == "" {
		added.id = rand.Text()
	}
	if err := s.storeNote(added); err != nil {
		return Note{}, err
	}
	sequence, err := s.storeRevision(added)
	if err != nil {
		return Note{}, err
	}
	if err := s.indexRevision(sequence, s.readingOf(added.Content).attachments); err != nil {
		return Note{}, fmt.Errorf("index the revision: %w", err)
	}
	return s.indexSaved(added.noteID, added.parentID == "", aliasesSince)
}

// indexSaved updates what is derived from a note that was just stored. aliasesSince tells since when it has its aliases. It can only
// be nil if one revision was added that continues from the one before.
func (s *session) indexSaved(id string, isNew bool, aliasesSince map[string]int64) (Note, error) {
	saved, number, err := s.loadAny(id)
	if err != nil {
		return Note{}, err
	}
	if aliasesSince == nil {
		before, err := s.loadAliasesSince(number)
		if err != nil {
			return Note{}, err
		}
		aliasesSince = followAliases(before, saved.Aliases, saved.Updated.UnixMilli())
	}
	if err := s.storeDerived(number, s.derive(saved, aliasesSince)); err != nil {
		return Note{}, fmt.Errorf("index the note: %w", err)
	}
	if isNew {
		return saved, s.markDerived(number)
	}
	// A save does not compute what belongs to older revisions. If that is outdated, the whole note is left to a rebuild.
	return saved, s.execute(`DELETE FROM derived_versions WHERE note = ? AND version <> ?`, number, s.version)
}

// ownNoteID is only the exact form that newNoteID makes: an id that is corrected could not be found again by who sent it.
var ownNoteID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// requireNewRevisionID refuses an id from outside that a revision of any note has, also of a hidden one, or that the other places of
// sync would refuse.
func (s *session) requireNewRevisionID(id string) error {
	if !revisionIDPattern.MatchString(id) {
		return fmt.Errorf("%w: a revision has 26 of the characters A-Z and 2-7", ErrBadID)
	}
	if strings.HasPrefix(id, hidingPrefix) {
		return fmt.Errorf("%w: only revisions that knoten makes by itself start with %s", ErrBadID, hidingPrefix)
	}
	var isUsed bool
	if err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM revisions WHERE id = ?)`, id).Scan(&isUsed); err != nil {
		return err
	}
	if isUsed {
		return fmt.Errorf("%w: another revision has it", ErrBadID)
	}
	return nil
}

// storeNote makes a note equal to its new current revision, which must be stored in the same transaction, and gives the change
// a number.
func (s *session) storeNote(current revision) error {
	aliases, err := json.Marshal(current.Aliases)
	if err != nil {
		return err
	}
	var deletedAt sql.NullInt64
	if current.deleted {
		deletedAt = sql.NullInt64{Int64: current.created, Valid: true}
	}
	var number int64
	err = s.queryRow(`INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, deleted_at,
			title, title_key, kind, aliases, properties, body)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)
		ON CONFLICT (id) DO UPDATE SET revision_id = ?2, hidden = ?3, created_at = ?4, updated_at = ?5, deleted_at = ?6,
			title = ?7, title_key = ?8, kind = ?9, aliases = ?10, properties = ?11, body = ?12
		RETURNING number`,
		current.noteID, current.id, current.hidden, current.noteCreated, current.created, deletedAt,
		current.Title, titleKey(current.Title), current.Kind, string(aliases), current.Properties.String(), current.Body).Scan(&number)
	if err != nil {
		return fmt.Errorf("save the note: %w", err)
	}
	return s.numberChange(number)
}

// storeRevision adds a revision whose parents are stored already, so that the sequence of a parent is always the lower one.
func (s *session) storeRevision(added revision) (sequence int64, err error) {
	aliases, err := json.Marshal(added.Aliases)
	if err != nil {
		return 0, err
	}
	err = s.queryRow(`INSERT INTO revisions (id, note_id, parent_id, second_parent_id, parent_withheld, created_at, note_created_at, author, hash,
			hidden, deleted, title, kind, aliases, properties, body, unsent)
		VALUES (?, ?, nullif(?, ''), nullif(?, ''), 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0) RETURNING sequence`,
		added.id, added.noteID, added.parentID, added.secondParentID, added.created, added.noteCreated, added.author, added.hash(),
		added.hidden, added.deleted, added.Title, added.Kind, string(aliases), added.Properties.String(), added.Body).Scan(&sequence)
	if err != nil {
		return 0, fmt.Errorf("save the revision: %w", err)
	}
	return sequence, nil
}

// newNoteID returns a UUID of version 7: the time in milliseconds, then random bits. Nothing may trust that time or depend on it,
// because an id can come from outside.
func newNoteID(now int64) string {
	var id [16]byte
	rand.Read(id[:])
	for position := range 6 {
		id[position] = byte(now >> (40 - 8*position))
	}
	id[6] = 0x70 | id[6]&0x0f // Version 7.
	id[8] = 0x80 | id[8]&0x3f // The variant of RFC 9562.
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
