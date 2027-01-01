package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Sync joins the notes of a server with those of the owner's devices. Each note is on its own: a device takes over what the
// server has, merges it with its own changes, and sends the result. The server never merges. It accepts only what continues from
// the revision that it has.
//
// One round on a device, where S is a call on the server and D one on the device:
//
//	send what D Unsent returns for hiding, because a pull can take long or fail, and until then agents can read those notes on S
//	D SyncState, then S Changes and D TakeChanges for each page
//	for each of D Wanted: S RevisionsAfter and D Receive for each part, then D Merge, or D SetProblem
//	send what D Unsent returns for hiding
//	for each file of D FilesToSend that S MissingFiles returns: D SharedFile and D ReadAttachment, then S ReceiveFile
//	send the rest of D Unsent
//	for each of D WantedFiles that S has: S SharedFile and S ReadAttachment, then D ReceiveFile
//
// So a note comes to the server after its files, and to the device before them. Only a note that hides something, or one whose files do
// not all fit in one round, comes before its files. D FilesToSend still returns those, because it looks at what has changed and not only
// at what waits. For this the device goes on from the newest change when it began to list the files, and only once every file of that
// round has arrived. A file that cannot be sent or read stops no note.
//
// To send a note: D RevisionsAfter and S Receive for each part, S Accept, then D Confirm, or D SetSendProblem.
//
// S Changes, S RevisionsAfter, S Receive and S Accept get the proof that D SyncState has at that moment. A server that
// was restored since must not let the device confirm or forget something, nor take revisions that it cannot use.
//
// A device needs one lock for its database during a whole round, also against other programs. Otherwise one round can find out that
// the server was restored and compare everything, while the other one still confirms what it received before, and that note would
// never be sent again. Reading and writing notes needs no such lock.
//
// Every call can be repeated, and a round can stop after any of them. ErrUnknownPosition, and ErrMissingParent from S, lead to
// D CompareAll and a new round. After ErrOutdated the note is pulled again, so before the pull it means nothing. After
// ErrChangedMeanwhile and ErrWaitingFull the note waits for the next round. No error of one note may stop the others.
//
// A server can be hostile too. The device must stop when a part brings no new revision, and after a number of pages that it chooses.

var (
	// ErrUnknownPosition means that this database never had a change with that number and mark: it was restored from a backup, or
	// it is another one.
	ErrUnknownPosition = errors.New("the changes until now are not known here, so everything must be compared")
	// ErrMissingParent means that a revision continues from one that is not here.
	ErrMissingParent = errors.New("an earlier revision of the note is missing")
	// ErrOutdated means that the note has changed on the server, and that what was sent does not continue from that.
	ErrOutdated = errors.New("the note has changed on the server")
	// ErrBadChanges means that a list of changes cannot come from a server that works.
	ErrBadChanges = errors.New("not a valid list of changes")
	// ErrWaitingFull means that the revisions of other notes take the place where revisions wait. Later there can be room again.
	ErrWaitingFull = errors.New("too much of other notes waits here")
	// ErrBadRevision means that a revision from elsewhere breaks a rule, so it is not stored.
	ErrBadRevision = errors.New("not a valid revision")
)

// Position names a change in a database. The mark is random, so a restored database does not know the changes made since the
// backup, even if it has given their numbers again. The zero Position is before the first change.
type Position struct {
	Number int64
	Mark   string
}

// ChangedNote is a note with the revision that it has after its latest change.
type ChangedNote struct {
	NoteID     string
	RevisionID string
	Number     int64 // Of the change.
}

// ChangeList is a page of the notes that changed, earliest first. A note is only at the place of its latest change.
type ChangeList struct {
	Notes []ChangedNote
	// Last is where the next page starts.
	Last Position
	// Newest is the latest change of all. A device keeps it as its proof: if the server is restored before the next page, a note of
	// that page can go back to a place before this one, and nothing else would tell.
	Newest Position
	More   bool
}

// Changes returns the notes that changed after a position, trashed and hidden ones included. The proof is another position that
// must be known, or the zero one. It returns ErrUnknownPosition if one of the two is not. Only the owner may use it.
func (n *Notebook) Changes(ctx context.Context, viewer Viewer, after, proof Position, limit int) (list ChangeList, err error) {
	if err := viewer.require(owner); err != nil {
		return ChangeList{}, err
	}
	limit = min(max(limit, 1), MaxPageSize)
	err = n.read(ctx, viewer, func(s *session) error {
		for _, position := range []Position{after, proof} {
			if err := s.requireKnown(position); err != nil {
				return err
			}
		}
		list.Notes, err = queryAll(s, func(row scanner) (note ChangedNote, err error) {
			err = row.Scan(&note.NoteID, &note.RevisionID, &note.Number)
			return note, err
		}, `SELECT n.id, n.revision_id, y.change_number FROM note_sync y JOIN notes n ON n.number = y.note
			WHERE y.change_number > ? ORDER BY y.change_number LIMIT ?`, after.Number, limit+1)
		if err != nil {
			return err
		}
		if list.More = len(list.Notes) > limit; list.More {
			list.Notes = list.Notes[:limit]
		}
		list.Last = after
		if list.Newest, err = s.newestPosition(); err != nil {
			return err
		}
		if len(list.Notes) == 0 {
			return nil
		}
		list.Last.Number = list.Notes[len(list.Notes)-1].Number
		return s.queryRow(`SELECT mark FROM changes WHERE number = ?`, list.Last.Number).Scan(&list.Last.Mark)
	})
	return list, err
}

func (s *session) requireKnown(position Position) error {
	if position == (Position{}) {
		return nil
	}
	var isKnown bool
	err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM changes WHERE number = ? AND mark = ?)`, position.Number, position.Mark).Scan(&isKnown)
	if err == nil && !isKnown {
		return ErrUnknownPosition
	}
	return err
}

// drawChange returns the next number, which gets a random mark.
func (s *session) drawChange() (change int64, err error) {
	err = s.queryRow(`INSERT INTO changes (mark) VALUES (lower(hex(randomblob(8)))) RETURNING number`).Scan(&change)
	if err != nil {
		return 0, fmt.Errorf("number the change: %w", err)
	}
	return change, nil
}

// numberChange gives the latest change of a note, by its number in this database, the next number.
func (s *session) numberChange(note int64) error {
	change, err := s.drawChange()
	if err != nil {
		return err
	}
	return s.execute(`INSERT INTO note_sync (note, change_number) VALUES (?, ?)
		ON CONFLICT (note) DO UPDATE SET change_number = excluded.change_number`, note, change)
}

func (s *session) newestPosition() (newest Position, err error) {
	err = s.queryRow(`SELECT number, mark FROM changes ORDER BY number DESC LIMIT 1`).Scan(&newest.Number, &newest.Mark)
	if errors.Is(err, sql.ErrNoRows) {
		return Position{}, nil
	}
	return newest, err
}

// SharedRevision is a revision in full, as the server and the devices exchange it. The hash covers all other fields.
type SharedRevision struct {
	ID             string
	NoteID         string
	ParentID       string // Empty for the first revision.
	SecondParentID string // Only for a merge.
	// Created and NoteCreated are exact to the millisecond.
	Created     time.Time
	NoteCreated time.Time
	Author      string
	Hash        []byte
	Content     Content
	Hidden      bool
	Deleted     bool
}

func (r revision) shared() SharedRevision {
	return SharedRevision{ID: r.id, NoteID: r.noteID, ParentID: r.parentID, SecondParentID: r.secondParentID,
		Created: timeFrom(r.created), NoteCreated: timeFrom(r.noteCreated), Author: r.author, Hash: r.storedHash,
		Content: r.Content, Hidden: r.hidden, Deleted: r.deleted}
}

// size is about how many bytes the revision takes.
func (r SharedRevision) size() int64 {
	const otherFields, eachAlias = 500, 16
	size := otherFields + len(r.Content.Title) + len(r.Content.Body) + len(r.Content.Properties.String())
	for _, alias := range r.Content.Aliases {
		size += eachAlias + len(alias)
	}
	return int64(size)
}

// RevisionPart is a part of the revisions that lead to the current one of a note, each after its parents.
type RevisionPart struct {
	// Head is the current revision of the note. It can change from one part to the next, and the one of the last part counts.
	Head      string
	Revisions []SharedRevision
	// Size is about how many bytes the revisions take.
	Size int64
	More bool
	// Newest is the latest change of all. It proves later that the server was not put back to before this answer: that it still
	// has Head, or that the note was gone.
	Newest Position
}

// MaxPartRevisions is how many revisions a part has at most, however short they are. A server takes as many in one request.
const MaxPartRevisions = 1000

// mostKnown is how many known revisions count. More would only save some repetition.
const mostKnown = 100

// RevisionsAfter returns what the other side lacks to have the current revision of a note. have names revisions that it has with
// everything before them. Unknown ones do not matter. after is the last revision of the part before, or empty. A part has at most size
// bytes and MaxPartRevisions, but always one revision, however large.
//
// proof is as for Changes, and zero when a device reads its own revisions. If it is not known here, the error is ErrUnknownPosition:
// a server restored from the wrong backup would otherwise say that a note is gone. If there is no such note, the error is ErrNotFound,
// and the part has only Newest, for SetProblem. Only the owner may use it.
func (n *Notebook) RevisionsAfter(ctx context.Context, viewer Viewer, noteID string, have []string, after string, proof Position,
	size int64) (part RevisionPart, err error) {
	if err := viewer.require(owner); err != nil {
		return RevisionPart{}, err
	}
	known, err := json.Marshal(have[:min(len(have), mostKnown)])
	if err != nil {
		return RevisionPart{}, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		if err := s.requireKnown(proof); err != nil {
			return err
		}
		if part.Newest, err = s.newestPosition(); err != nil {
			return err
		}
		err := s.queryRow(`SELECT revision_id FROM notes WHERE id = ?`, noteID).Scan(&part.Head)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("note %s: %w", Shorten(noteID), ErrNotFound)
		}
		if err != nil {
			return err
		}
		return s.eachRow(func(row scanner) (goOn bool, err error) {
			found, err := scanRevision(row)
			if err != nil {
				return false, err
			}
			shared := found.shared()
			isFull := len(part.Revisions) == MaxPartRevisions || part.Size+shared.size() > size
			if part.More = len(part.Revisions) > 0 && isFull; part.More {
				return false, nil
			}
			part.Revisions = append(part.Revisions, shared)
			part.Size += shared.size()
			return true, nil
		}, `WITH RECURSIVE known(id) AS (
				SELECT id FROM revisions WHERE note_id = ?1 AND id IN (SELECT value FROM json_each(?2))
				UNION SELECT p.id FROM known k JOIN revisions c ON c.id = k.id JOIN revisions p ON p.id IN (c.parent_id, c.second_parent_id))
			SELECT `+revisionColumns+` FROM revisions r WHERE r.note_id = ?1 AND r.id NOT IN (SELECT id FROM known)
				AND r.sequence > coalesce((SELECT sequence FROM revisions WHERE id = ?3 AND note_id = ?1), 0)
			ORDER BY r.sequence`, noteID, string(known), after)
	})
	return part, err
}

// SyncState is where a device is in the changes of the server.
type SyncState struct {
	// Read is the last change that was read.
	Read Position
	// Proof is the newest change of the server at its last answer that was used here. If the server no longer knows it, something from
	// before may be gone.
	Proof Position
}

// SyncState returns where this device is. Both positions are zero before the first round. Only the owner may use it.
func (n *Notebook) SyncState(ctx context.Context, viewer Viewer) (state SyncState, err error) {
	if err := viewer.require(owner); err != nil {
		return SyncState{}, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		return s.queryRow(`SELECT read_number, read_mark, proof_number, proof_mark FROM sync_state`).
			Scan(&state.Read.Number, &state.Read.Mark, &state.Proof.Number, &state.Proof.Mark)
	})
	return state, err
}

var markPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (p Position) isValid() bool {
	return p == (Position{}) || p.Number > 0 && markPattern.MatchString(p.Mark)
}

// check requires that the list goes forward from the position that was asked for.
func (l ChangeList) check(after Position) error {
	last := after.Number
	for _, changed := range l.Notes {
		if !idPattern.MatchString(changed.NoteID) || !revisionIDPattern.MatchString(changed.RevisionID) {
			return fmt.Errorf("%w: change %d has no valid ids", ErrBadChanges, changed.Number)
		}
		if changed.Number <= last {
			return fmt.Errorf("%w: change %d comes after %d", ErrBadChanges, changed.Number, last)
		}
		last = changed.Number
	}
	isEmpty := len(l.Notes) == 0
	if !l.Last.isValid() || !l.Newest.isValid() || l.Last.Number != last || l.Newest.Number < last || isEmpty && (l.More || l.Last != after) ||
		len(l.Notes) > MaxPageSize {
		return fmt.Errorf("%w: it has %d changes after %d and ends at %d of %d", ErrBadChanges, len(l.Notes), after.Number, l.Last.Number, l.Newest.Number)
	}
	return nil
}

// TakeChanges notes on a device what the server has: which revisions it confirms, and which notes are wanted. after is the position
// for which the list was asked. The next page is then read from the end of this one, also after a stop. If the device is at another
// position by now, the list is out of date and changes nothing. It returns ErrBadChanges if the list cannot be right. Only the owner
// may use it.
func (n *Notebook) TakeChanges(ctx context.Context, viewer Viewer, after Position, list ChangeList) error {
	if err := viewer.require(owner); err != nil {
		return err
	}
	if err := list.check(after); err != nil {
		return err
	}
	return n.write(ctx, viewer, owner, func(s *session) error {
		var isCurrent bool
		err := s.queryRow(`SELECT read_number = ? AND read_mark = ? FROM sync_state`, after.Number, after.Mark).Scan(&isCurrent)
		if err != nil || !isCurrent {
			return err
		}
		for _, changed := range list.Notes {
			isHere, err := s.confirm(changed.NoteID, changed.RevisionID)
			if err != nil {
				return err
			}
			if isHere {
				err = s.execute(`DELETE FROM sync_wanted WHERE note_id = ? AND change_number <= ?`, changed.NoteID, changed.Number)
			} else {
				err = s.execute(`INSERT INTO sync_wanted VALUES (?, ?, '')
					ON CONFLICT (note_id) DO UPDATE SET change_number = max(change_number, excluded.change_number)`, changed.NoteID, changed.Number)
			}
			if err != nil {
				return err
			}
		}
		if err := s.keepProof(list.Newest); err != nil {
			return err
		}
		return s.execute(`UPDATE sync_state SET read_number = ?, read_mark = ?`, list.Last.Number, list.Last.Mark)
	})
}

// keepProof does nothing for an older position, which would prove less.
func (s *session) keepProof(proof Position) error {
	return s.execute(`UPDATE sync_state SET proof_number = ?1, proof_mark = ?2 WHERE proof_number < ?1`, proof.Number, proof.Mark)
}

// confirm records that the server has a revision of a note. It returns false if that revision is not here.
func (s *session) confirm(noteID, revisionID string) (isHere bool, err error) {
	err = s.queryRow(`SELECT EXISTS (SELECT 1 FROM revisions WHERE id = ? AND note_id = ?)`, revisionID, noteID).Scan(&isHere)
	if err != nil || !isHere {
		return false, err
	}
	return true, s.execute(`UPDATE note_sync SET confirmed_id = ?, problem = '' WHERE note = (SELECT number FROM notes WHERE id = ?)`, revisionID, noteID)
}

// WantedNote is a note that the server has in a version that is not here yet. Have and After are for RevisionsAfter.
type WantedNote struct {
	NoteID string
	Number int64 // Of the change on the server, for the next page.
	Have   []string
	After  string
	// Problem says why the last try failed, or is empty.
	Problem string
}

// Wanted returns the notes that a device must still take over, in the order in which the server changed them, after the change
// with this number. Those with a problem are tried again in each round. Only the owner may use it.
func (n *Notebook) Wanted(ctx context.Context, viewer Viewer, after int64, limit int) (wanted []WantedNote, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		wanted, err = queryAll(s, func(row scanner) (note WantedNote, err error) {
			err = row.Scan(&note.NoteID, &note.Number, &note.Problem, &note.After)
			return note, err
		}, `SELECT w.note_id, w.change_number, w.problem,
				coalesce((SELECT id FROM waiting_revisions WHERE sender = ?1 AND note_id = w.note_id ORDER BY number DESC LIMIT 1), '')
			FROM sync_wanted w WHERE w.change_number > ?2 ORDER BY w.change_number LIMIT ?3`, fromServer, after, min(max(limit, 1), MaxPageSize))
		if err != nil {
			return err
		}
		for position := range wanted {
			// The server knows the latest ones only if they were sent. The confirmed one is known unless the server was restored.
			wanted[position].Have, err = queryAll(s, scanText, `SELECT y.confirmed_id FROM note_sync y JOIN notes n ON n.number = y.note
					WHERE n.id = ?1 AND y.confirmed_id IS NOT NULL
				UNION ALL SELECT id FROM (SELECT id FROM revisions WHERE note_id = ?1 ORDER BY sequence DESC LIMIT ?2)`,
				wanted[position].NoteID, mostKnown-1)
			if err != nil {
				return err
			}
		}
		return nil
	})
	return wanted, err
}

// SetProblem records on a device why a wanted note could not be taken over, and forgets what was received of it, so that the next
// round starts again. With ErrNotFound the note is wanted no more, unless the server has changed it since: the server does not have it
// any longer.
//
// proof is Newest of the answer that said ErrNotFound. Without it, a server restored since could have the note again, and the device
// would never notice. So ErrNotFound without a valid one changes nothing and returns ErrBadChanges: the answer may not even be from the
// server. The zero Position proves nothing either. It is no error if the note is not wanted any more, as after CompareAll: an empty
// server has no other position. For any other problem the proof does not count. Only the owner may use it.
func (n *Notebook) SetProblem(ctx context.Context, viewer Viewer, wanted WantedNote, problem error, proof Position) error {
	if err := viewer.require(owner); err != nil {
		return err
	}
	errNoProof := fmt.Errorf("%w: note %s is said to be gone, but without the newest change of the server", ErrBadChanges, wanted.NoteID)
	isGone := errors.Is(problem, ErrNotFound)
	if isGone && !proof.isValid() {
		return errNoProof
	}
	return n.write(ctx, viewer, owner, func(s *session) error {
		if isGone && proof == (Position{}) {
			var isWanted bool
			err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM sync_wanted WHERE note_id = ? AND change_number <= ?)`, wanted.NoteID, wanted.Number).Scan(&isWanted)
			if err == nil && isWanted {
				return errNoProof
			}
			return err
		}
		if err := s.execute(`DELETE FROM waiting_revisions WHERE sender = ? AND note_id = ?`, fromServer, wanted.NoteID); err != nil {
			return err
		}
		if isGone {
			if err := s.keepProof(proof); err != nil {
				return err
			}
			return s.execute(`DELETE FROM sync_wanted WHERE note_id = ? AND change_number <= ?`, wanted.NoteID, wanted.Number)
		}
		return s.execute(`UPDATE sync_wanted SET problem = ? WHERE note_id = ?`, problem.Error(), wanted.NoteID)
	})
}

// SetSendProblem records on a device why the server refused a note. The note still waits to be sent, and the next round tries it again.
// The problem is gone when the server confirms a revision of the note. Only the owner may use it.
func (n *Notebook) SetSendProblem(ctx context.Context, viewer Viewer, noteID string, problem error) error {
	return n.write(ctx, viewer, owner, func(s *session) error {
		return s.execute(`UPDATE note_sync SET problem = ? WHERE note = (SELECT number FROM notes WHERE id = ?)`, problem.Error(), noteID)
	})
}

// UnsentNote is a note that the server does not have in its current version.
type UnsentNote struct {
	NoteID     string
	RevisionID string
	// ConfirmedID is the revision that the server has, or empty. It is what RevisionsAfter needs to know.
	ConfirmedID string
	Number      int64 // Of the change on this device, for the next page.
	// Problem says why the server refused it last, or is empty.
	Problem string
}

// Unsent returns the notes that wait to be sent, in the order of their changes, after the one with this number. Those that hide a
// note are asked for apart, because they must be sent before everything else: until then, agents can read the note on the server.
//
// A note that is wanted is left out, because the server would refuse it. Only the owner may use it.
func (n *Notebook) Unsent(ctx context.Context, viewer Viewer, hiding bool, after int64, limit int) (unsent []UnsentNote, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		// The inner query reads two small indexes and no note.
		unsent, err = queryAll(s, func(row scanner) (note UnsentNote, err error) {
			err = row.Scan(&note.NoteID, &note.RevisionID, &note.ConfirmedID, &note.Number, &note.Problem)
			return note, err
		}, `SELECT n.id, n.revision_id, coalesce(y.confirmed_id, ''), y.change_number, y.problem
			FROM note_sync y JOIN notes n ON n.number = y.note LEFT JOIN revisions c ON c.id = y.confirmed_id
			WHERE y.note IN (SELECT i.number FROM notes i INDEXED BY notes_revision CROSS JOIN note_sync u ON u.note = i.number
					WHERE u.confirmed_id IS NOT i.revision_id)
				AND y.change_number > ? AND (n.hidden AND NOT coalesce(c.hidden, 0)) = ?
				AND n.id NOT IN (SELECT note_id FROM sync_wanted)
			ORDER BY y.change_number LIMIT ?`, after, hiding, min(max(limit, 1), MaxPageSize))
		return err
	})
	return unsent, err
}

// Unsynced is what a device still has to exchange with the server, as far as it knows. It is for the owner: a round asks Unsent, Wanted
// and WantedFiles.
type Unsynced struct {
	// NotesToSend counts the notes of Unsent, NotesToReceive those of Wanted, and FilesToReceive the files of WantedFiles. The note with the
	// schema only counts once the owner has changed it.
	NotesToSend, NotesToReceive, FilesToReceive int
	// NotesToHide counts the notes that are hidden here, or will be once they are here, and that agents can perhaps still read on the
	// server. A note counts unless this device knows that the server hides it: also if it was never sent, if the server has a version
	// that is not here yet, and if a visible version was perhaps sent and no answer came. It is 0 once every note went across.
	NotesToHide int
	// Problems are the notes that the last try left with a problem, and MoreProblems counts those that the list leaves out.
	Problems     []SyncProblem
	MoreProblems int
}

// SyncProblem is why a note could not be sent, or not be taken over.
type SyncProblem struct {
	NoteID   string
	ToServer bool
	Reason   string
}

// Unsynced counts what waits, and lists some of the problems. The settings ask for it every few seconds, so it reads no text of a note.
// Only the owner may use it.
func (n *Notebook) Unsynced(ctx context.Context, viewer Viewer, mostProblems int) (found Unsynced, err error) {
	if err := viewer.require(owner); err != nil {
		return Unsynced{}, err
	}
	// The notes here that must be pulled first, and those whose current version the server does not have.
	const lists = `WITH wanted(note) AS (SELECT n.number FROM sync_wanted w CROSS JOIN notes n ON n.id = w.note_id),
		unsent(note) AS (SELECT i.number FROM notes i INDEXED BY notes_revision CROSS JOIN note_sync u ON u.note = i.number
			WHERE u.confirmed_id IS NOT i.revision_id) `
	err = n.read(ctx, viewer, func(s *session) error {
		var here, coming int
		// A version that the server can have taken without an answer continues from the confirmed one, so it was stored here later.
		err := s.queryRow(lists+`SELECT
			(SELECT count(*) FROM unsent WHERE note NOT IN (SELECT note FROM wanted UNION ALL SELECT number FROM notes WHERE revision_id = '`+startSchemaRevision+`')),
			(SELECT count(*) FROM sync_wanted),
			(SELECT count(DISTINCT hash) FROM revision_attachments u WHERE NOT EXISTS (SELECT 1 FROM attachments WHERE hash = u.hash)),
			(SELECT count(*) FROM notes n JOIN note_sync y ON y.note = n.number
				WHERE n.number IN (SELECT note FROM unsent UNION SELECT note FROM wanted) AND n.hidden
					AND (n.number IN (SELECT note FROM wanted) OR y.confirmed_id IS NULL
						OR EXISTS (SELECT 1 FROM revisions v WHERE v.note_id = n.id AND v.hidden = 0
							AND v.sequence >= (SELECT sequence FROM revisions WHERE id = y.confirmed_id)))),
			(SELECT count(DISTINCT f.note_id) FROM waiting_revisions f JOIN notes o ON o.id = substr(f.author, 10)
				WHERE f.sender = ? AND `+isConflictNote+` AND o.hidden AND NOT EXISTS (SELECT 1 FROM notes WHERE id = f.note_id))`, fromServer).
			Scan(&found.NotesToSend, &found.NotesToReceive, &found.FilesToReceive, &here, &coming)
		if err != nil {
			return err
		}
		found.NotesToHide = here + coming
		problems, err := queryPage(s, Page{Limit: mostProblems}, func(row scanner) (problem SyncProblem, err error) {
			err = row.Scan(&problem.NoteID, &problem.ToServer, &problem.Reason)
			return problem, err
		}, lists+`SELECT id, to_server, problem FROM (
				SELECT n.id, 1 AS to_server, y.problem, n.hidden, y.change_number FROM note_sync y JOIN notes n ON n.number = y.note
					WHERE y.problem <> '' AND y.confirmed_id IS NOT n.revision_id AND y.note NOT IN (SELECT note FROM wanted)
				UNION ALL SELECT note_id, 0, problem, 0, change_number FROM sync_wanted WHERE problem <> '')
			ORDER BY to_server DESC, hidden DESC, change_number`)
		found.Problems, found.MoreProblems = problems.Items, problems.Total-len(problems.Items)
		return err
	})
	return found, err
}

// Confirm records on a device that the server accepted a revision, with the position that Accept returned. Only the owner
// may use it.
func (n *Notebook) Confirm(ctx context.Context, viewer Viewer, noteID, revisionID string, proof Position) error {
	return n.write(ctx, viewer, owner, func(s *session) error {
		if _, err := s.confirm(noteID, revisionID); err != nil {
			return err
		}
		return s.keepProof(proof)
	})
}

// CompareAll makes a device forget what the server has. The next round then reads the current revision of every note there, and
// sends what is missing. No note is changed. Only the owner may use it.
func (n *Notebook) CompareAll(ctx context.Context, viewer Viewer) error {
	return n.write(ctx, viewer, owner, func(s *session) error {
		if err := s.execute(`DELETE FROM waiting_revisions WHERE sender = ?`, fromServer); err != nil {
			return err
		}
		for _, statement := range []string{
			`UPDATE note_sync SET confirmed_id = NULL, problem = '' WHERE confirmed_id IS NOT NULL OR problem <> ''`,
			`DELETE FROM sync_wanted`,
			`UPDATE sync_state SET read_number = 0, read_mark = '', proof_number = 0, proof_mark = ''`,
		} {
			if err := s.execute(statement); err != nil {
				return err
			}
		}
		return nil
	})
}
