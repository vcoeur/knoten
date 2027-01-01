package notes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// fromServer is the sender of what a device receives. A server uses the ids of the devices.
const fromServer = ""

// mostRevisionsAtOnce and mostBytesAtOnce limit what a server adds to one note in one step, because nobody else can save meanwhile, and
// another program gives up after 10 seconds. A device has no such limit: a new one must get histories that grew in many steps. Only
// tests change them.
var (
	mostRevisionsAtOnce       = 100_000
	mostBytesAtOnce     int64 = 200 << 20
)

// longestWait is how long revisions wait for the others of their note.
const longestWait = 7 * 24 * time.Hour

// mostWaiting is how many bytes of revisions can wait for each sender. Only tests change it.
var mostWaiting int64 = 1 << 30

var revisionIDPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// checkedRevision is a revision that follows the rules, with what must be known of it when it is stored.
type checkedRevision struct {
	revision
	attachments []string
	size        int64
}

// check applies every rule that a revision must follow, wherever it comes from. The same function is used on the server and on
// the devices. What depends on other revisions is checked by findReceived.
//
// A date in the future is allowed. It comes from a clock that was wrong, and a note that waits for that date would be missing on the
// other side, or stay visible there although it is hidden.
func (r SharedRevision) check() (checkedRevision, error) {
	refuse := func(format string, arguments ...any) (checkedRevision, error) {
		return checkedRevision{}, fmt.Errorf("%w: revision %q: %w", ErrBadRevision, Shorten(r.ID), fmt.Errorf(format, arguments...))
	}
	if !revisionIDPattern.MatchString(r.ID) || !idPattern.MatchString(r.NoteID) {
		return refuse("it or its note, %q, has no valid id", Shorten(r.NoteID))
	}
	for _, parent := range []string{r.ParentID, r.SecondParentID} {
		if parent != "" && (!revisionIDPattern.MatchString(parent) || parent == r.ID) {
			return refuse("%q cannot be its parent", Shorten(parent))
		}
	}
	if r.SecondParentID != "" && (r.ParentID == "" || r.ParentID == r.SecondParentID) {
		return refuse("a merge needs two parents")
	}
	isFirst, isMerge := r.ParentID == "", r.SecondParentID != ""
	switch isConflict := strings.HasPrefix(r.Author, conflictPrefix); {
	case !isAuthor(r.Author), r.Author == authorWithheld:
		return refuse("it has no valid author")
	case isMerge && r.Author != authorSync, isFirst && r.Author == authorSync, !isFirst && (isConflict || r.Author == authorImport),
		r.Author == conflictPrefix+r.NoteID:
		return refuse("its author cannot have made it")
	}
	if r.NoteCreated.UTC().Year() < 1 || r.Created.Before(r.NoteCreated) || r.Created.UTC().Year() > 9999 {
		return refuse("it is from %v and its note from %v, which cannot be", r.Created, r.NoteCreated)
	}
	if r.NoteID == SchemaID && (r.Hidden || r.Deleted || r.Content.Kind != kindSchema) {
		return refuse("the note with the schema can be neither hidden nor deleted, nor get another kind")
	}
	content, err := r.Content.clean()
	if err != nil {
		return refuse("%w", err)
	}
	if !content.equal(r.Content) {
		return refuse("%w: its title or its aliases are not in the usual form", ErrBadTitle)
	}
	checked := revision{id: r.ID, noteID: r.NoteID, parentID: r.ParentID, secondParentID: r.SecondParentID,
		created: r.Created.UnixMilli(), noteCreated: r.NoteCreated.UnixMilli(), author: r.Author,
		state: state{Content: content, hidden: r.Hidden, deleted: r.Deleted}}
	if checked.storedHash = checked.hash(); !bytes.Equal(checked.storedHash, r.Hash) {
		return refuse("it does not match its hash")
	}
	isHiding := !isMerge && r.Author == authorSync
	if isHiding != strings.HasPrefix(r.ID, hidingPrefix) || isHiding && (!r.Hidden || r.ID != checked.hidingID()) {
		return refuse("only the hiding of a conflict note has such an id and is by sync")
	}
	found := readContent(content)
	if err := found.checkCounts(len(content.Aliases)); err != nil {
		return refuse("%w", err)
	}
	return checkedRevision{checked, found.attachments, r.size()}, nil
}

// NoteProblem says why nothing of a note was stored.
type NoteProblem struct {
	NoteID string
	Err    error
}

// Receive checks revisions that come from elsewhere and lets them wait until Accept or Merge finds all of their note. sender is
// the id of the device that sent them, or empty on a device. A note with a problem does not stop the others, and nothing of it
// from this sender waits any more: it would only take the place of the others.
//
// proof is as for Accept, and zero on a device. If it is not known here, the error is ErrUnknownPosition and nothing more is stored. Only
// the owner may use it.
func (n *Notebook) Receive(ctx context.Context, viewer Viewer, sender string, revisions []SharedRevision, proof Position) (problems []NoteProblem, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	if err := n.dropExpired(ctx, viewer); err != nil {
		return nil, err
	}
	var waiting int64 // In bytes. Added up once, because that takes longer the more waits.
	err = n.read(ctx, viewer, func(s *session) error {
		if err := s.requireKnown(proof); err != nil { // Also if there is no revision.
			return err
		}
		return s.queryRow(`SELECT coalesce(sum(size), 0) FROM waiting_revisions WHERE sender = ?`, sender).Scan(&waiting)
	})
	if err != nil {
		return nil, err
	}
	noteIDs, ofNote := []string{}, map[string][]SharedRevision{}
	for _, received := range revisions {
		if _, isKnown := ofNote[received.NoteID]; !isKnown {
			noteIDs = append(noteIDs, received.NoteID)
		}
		ofNote[received.NoteID] = append(ofNote[received.NoteID], received)
	}
	for _, id := range noteIDs {
		added, problem, err := n.receiveNote(ctx, viewer, sender, id, ofNote[id], waiting, proof)
		if err != nil {
			return problems, err
		}
		waiting += added
		if problem != nil {
			problems = append(problems, NoteProblem{id, problem})
		}
	}
	return problems, nil
}

// dropExpired removes what has waited for too long. Finding it means to look at everything that waits, so the write lock is only taken if
// there is something.
func (n *Notebook) dropExpired(ctx context.Context, viewer Viewer) error {
	const mostAtOnce = 10_000 // The next call removes the others.
	type group struct{ sender, noteID string }
	var expired []group
	oldest := n.now().Add(-longestWait).UnixMilli()
	err := n.read(ctx, viewer, func(s *session) (err error) {
		expired, err = queryAll(s, func(row scanner) (one group, err error) {
			err = row.Scan(&one.sender, &one.noteID)
			return one, err
		}, `SELECT sender, note_id FROM waiting_revisions GROUP BY sender, note_id HAVING max(received_at) < ? LIMIT ?`, oldest, mostAtOnce)
		return err
	})
	if err != nil || len(expired) == 0 {
		return err
	}
	return n.write(ctx, viewer, owner, func(s *session) error {
		return s.executeEach(len(expired), `DELETE FROM waiting_revisions WHERE sender = ?1 AND note_id = ?2
			AND NOT EXISTS (SELECT 1 FROM waiting_revisions WHERE sender = ?1 AND note_id = ?2 AND received_at >= ?3)`,
			func(position int) []any { return []any{expired[position].sender, expired[position].noteID, oldest} })
	})
}

// receiveNote returns how many bytes it added to those that wait already. This is negative if there is a problem, because then what
// waited of the note is removed.
func (n *Notebook) receiveNote(ctx context.Context, viewer Viewer, sender, noteID string, received []SharedRevision,
	waiting int64, proof Position) (added int64, problem, err error) {
	checked := make([]checkedRevision, len(received))
	for position, one := range received { // Before the lock is taken: it takes long for large notes.
		if checked[position], problem = one.check(); problem != nil {
			break
		}
	}
	err = n.write(ctx, viewer, owner, func(s *session) (err error) {
		if err := s.requireKnown(proof); err != nil {
			return err
		}
		if problem == nil {
			added, err = s.storeAllWaiting(sender, noteID, checked, waiting)
		}
		if errors.Is(err, ErrBadRevision) || errors.Is(err, ErrTooLong) || errors.Is(err, ErrWaitingFull) {
			problem, err = err, nil
		}
		if err != nil || problem == nil {
			return err
		}
		dropped, err := s.sizeWaiting(sender, noteID)
		if err != nil {
			return err
		}
		added -= dropped
		return s.dropWaiting(sender, noteID)
	})
	return added, problem, err
}

func (s *session) sizeWaiting(sender, noteID string) (size int64, err error) {
	err = s.queryRow(`SELECT coalesce(sum(size), 0) FROM waiting_revisions WHERE sender = ? AND note_id = ?`, sender, noteID).Scan(&size)
	return size, err
}

// storeAllWaiting returns ErrTooLong if there is never room for so much of this note, and ErrWaitingFull if other notes take it.
func (s *session) storeAllWaiting(sender, noteID string, checked []checkedRevision, waiting int64) (added int64, err error) {
	for _, one := range checked {
		isNew, err := s.storeWaiting(sender, one)
		if err != nil {
			return added, err
		}
		if isNew {
			added += one.size
		}
	}
	if waiting+added <= mostWaiting {
		return added, nil
	}
	ofNote, err := s.sizeWaiting(sender, noteID)
	if err != nil {
		return added, err
	}
	reason := ErrWaitingFull
	if ofNote > mostWaiting {
		reason = ErrTooLong
	}
	return added, fmt.Errorf("%w: %d bytes of revisions would wait, %d of them of this note, and the most is %d", reason, waiting+added, ofNote, mostWaiting)
}

// storeWaiting does nothing if the revision is here already, waiting or not.
func (s *session) storeWaiting(sender string, received checkedRevision) (isNew bool, err error) {
	var noteID string
	var hash []byte
	err = s.queryRow(`SELECT note_id, hash FROM revisions WHERE id = ?1
		UNION ALL SELECT note_id, hash FROM waiting_revisions WHERE sender = ?2 AND id = ?1 LIMIT 1`, received.id, sender).Scan(&noteID, &hash)
	if err == nil {
		if noteID != received.noteID || !bytes.Equal(hash, received.storedHash) {
			return false, fmt.Errorf("%w: revision %s is here already with other content", ErrBadRevision, received.id)
		}
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	aliases, aliasesErr := json.Marshal(received.Aliases)
	attachments, attachmentsErr := jsonList(received.attachments)
	if err := errors.Join(aliasesErr, attachmentsErr); err != nil {
		return false, err
	}
	return true, s.execute(`INSERT INTO waiting_revisions (sender, received_at, size, id, note_id, parent_id, second_parent_id, parent_withheld,
			created_at, note_created_at, author, hash, hidden, deleted, attachments, title, kind, aliases, properties, body)
		VALUES (?, ?, ?, ?, ?, nullif(?, ''), nullif(?, ''), 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sender, s.now, received.size, received.id, received.noteID, received.parentID, received.secondParentID,
		received.created, received.noteCreated, received.author, received.storedHash, received.hidden, received.deleted, attachments,
		received.Title, received.Kind, string(aliases), received.Properties.String(), received.Body)
}

// receivedSet is everything that waits and leads to a new version of a note. It is made before the write lock is taken, because a long
// history takes long. It stays right as long as the note has the same current revision, see requireUnchanged.
type receivedSet struct {
	sender, noteID, headID string
	// startedFrom is the current revision here, or empty.
	startedFrom string
	// numbers are those of the waiting revisions, each after its parents. There are none if the head is here already.
	numbers []int64
	// continuesFrom are the revisions here that the set starts from.
	continuesFrom map[string]bool
	// hasHidden tells whether one of the waiting revisions is hidden.
	hasHidden bool
	merges    int
	size      int64 // In bytes.

	// head is the last revision, and aliasesSince the dates of its aliases. Only readReceived sets them.
	head         revision
	aliasesSince map[string]int64
}

func (r receivedSet) isHere() bool { return len(r.numbers) == 0 }

func (r receivedSet) checkStep() error {
	if len(r.numbers) > mostRevisionsAtOnce || r.size > mostBytesAtOnce {
		return fmt.Errorf("%w: %d revisions with %d bytes are new, and the most at once is %d with %d",
			ErrTooLong, len(r.numbers), r.size, mostRevisionsAtOnce, mostBytesAtOnce)
	}
	return nil
}

// canReplace tells whether the head continues from the current revision, or there is no such note.
func (r receivedSet) canReplace() bool { return r.startedFrom == "" || r.continuesFrom[r.startedFrom] }

type waitingRevision struct {
	number, size int64
	parents      []string
	noteCreated  int64
	hidden       bool
}

// findReceived follows the parents from the head to what is here. It returns ErrMissingParent if one is neither here nor
// waiting, and ErrBadRevision if the revisions do not fit together.
func (s *session) findReceived(sender, noteID, head string) (receivedSet, error) {
	found := receivedSet{sender: sender, noteID: noteID, headID: head, continuesFrom: map[string]bool{}}
	current, err := s.findCurrent(noteID)
	if err != nil {
		return found, err
	}
	found.startedFrom = current.revisionID
	waiting, err := s.loadWaiting(sender, noteID)
	if err != nil {
		return found, err
	}
	const isOpen, isDone = 1, 2 // The parents of an open one are not all done.
	progress := map[string]int{}
	noteCreated := map[string]int64{}
	for path := []string{head}; len(path) > 0; {
		id := path[len(path)-1]
		one := waiting[id]
		if progress[id] == isOpen {
			if len(one.parents) > 0 && noteCreated[one.parents[0]] != one.noteCreated {
				return found, fmt.Errorf("%w: revision %s gives another date for the creation of the note", ErrBadRevision, id)
			}
			found.numbers = append(found.numbers, one.number)
			found.hasHidden = found.hasHidden || one.hidden
			found.size += one.size
			if len(one.parents) == 2 {
				found.merges++
			}
			noteCreated[id] = one.noteCreated
			progress[id] = isDone
		}
		if progress[id] == isDone {
			path = path[:len(path)-1]
			continue
		}
		var owner string
		var created int64
		err := s.queryRow(`SELECT note_id, note_created_at FROM revisions WHERE id = ?`, id).Scan(&owner, &created)
		if err == nil {
			if owner != noteID {
				return found, fmt.Errorf("%w: revision %s belongs to another note", ErrBadRevision, Shorten(id))
			}
			found.continuesFrom[id], noteCreated[id], progress[id] = true, created, isDone
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return found, err
		}
		if one.number == 0 {
			return found, fmt.Errorf("revision %s of note %s: %w", Shorten(id), Shorten(noteID), ErrMissingParent)
		}
		progress[id] = isOpen
		for _, parent := range one.parents {
			if progress[parent] == isOpen {
				return found, fmt.Errorf("%w: revision %s comes before itself", ErrBadRevision, parent)
			}
			path = append(path, parent)
		}
	}
	return found, nil
}

func (s *session) loadWaiting(sender, noteID string) (map[string]waitingRevision, error) {
	waiting := map[string]waitingRevision{}
	_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
		var id string
		var one waitingRevision
		var parentID, secondParentID sql.NullString
		err = row.Scan(&id, &one.number, &parentID, &secondParentID, &one.noteCreated, &one.hidden, &one.size)
		one.parents = namedParents(parentID, secondParentID)
		waiting[id] = one
		return none, err
	}, `SELECT id, number, parent_id, second_parent_id, note_created_at, hidden, size FROM waiting_revisions WHERE sender = ? AND note_id = ?`, sender, noteID)
	return waiting, err
}

// waitingColumns has the columns of revisionColumns, from waiting_revisions under the alias r.
var waitingColumns = strings.Replace(revisionColumns, "r.sequence", "r.number", 1)

func (s *session) loadWaitingRevision(number int64) (revision, error) {
	return scanRevision(s.queryRow(`SELECT `+waitingColumns+` FROM waiting_revisions r WHERE r.number = ?`, number))
}

// readReceived reads the texts of the set. It compares them with their hashes again, because they may have waited for days, and it
// refuses a history whose aliases need too much memory.
func (s *session) readReceived(set *receivedSet) error {
	for _, number := range set.numbers {
		found, err := s.loadWaitingRevision(number)
		if err != nil {
			return err
		}
		if !bytes.Equal(found.hash(), found.storedHash) {
			return fmt.Errorf("%w: revision %s was damaged while it waited", ErrBadRevision, found.id)
		}
		set.head = found
	}
	merges, err := s.countMerges(set.noteID)
	if err != nil {
		return err
	}
	search := aliasSearch{since: map[string]int64{}, most: mostFollowed}
	set.aliasesSince = search.since
	return search.run(set.headID, set.head.Aliases, set.merges+merges, s.walkReceived(*set))
}

func (s *session) walkReceived(set receivedSet) lineageWalk {
	return func(visit func(lineage) (bool, error)) error {
		for _, number := range slices.Backward(set.numbers) {
			found, err := scanLineage(s.queryRow(`SELECT id, parent_id, second_parent_id, created_at, aliases FROM waiting_revisions WHERE number = ?`, number))
			if err != nil {
				return err
			}
			if goOn, err := visit(found); err != nil || !goOn {
				return err
			}
		}
		return s.walkStored(set.noteID)(visit)
	}
}

// currentRevision is the zero one if there is no such note.
type currentRevision struct {
	revisionID string
	hidden     bool
}

func (s *session) findCurrent(noteID string) (current currentRevision, err error) {
	err = s.queryRow(`SELECT revision_id, hidden FROM notes WHERE id = ?`, noteID).Scan(&current.revisionID, &current.hidden)
	if errors.Is(err, sql.ErrNoRows) {
		return currentRevision{}, nil
	}
	return current, err
}

// ErrChangedMeanwhile means that a note was changed each time while it was joined with what was received. Nothing is lost, and
// the next round tries it again.
var ErrChangedMeanwhile = errors.New("the note was changed while it was joined with what was received")

// requireUnchanged returns ErrChangedMeanwhile if the set was made for another version of the note. Revisions are only added
// together with a new current one, so nothing else has to be compared.
func (s *session) requireUnchanged(set receivedSet) (current currentRevision, err error) {
	current, err = s.findCurrent(set.noteID)
	if err == nil && current.revisionID != set.startedFrom {
		err = ErrChangedMeanwhile
	}
	return current, err
}

// mostAttempts limits how often something is computed again because the note was changed meanwhile.
const mostAttempts = 5

func retryIfChanged(attempt func() error) (err error) {
	for range mostAttempts {
		if err = attempt(); !errors.Is(err, ErrChangedMeanwhile) {
			return err
		}
	}
	return err
}

// storeReceived adds the waiting revisions to the history of their note, which must exist. The database copies them by itself:
// everybody else waits meanwhile, and a history can be long.
func (s *session) storeReceived(set receivedSet) error {
	list, err := jsonList(set.numbers)
	if err != nil {
		return err
	}
	const chosen = `json_each(?1) o CROSS JOIN waiting_revisions w ON w.number = o.value`
	var last int64
	var isTaken bool // By another note, since the set was made.
	err = s.queryRow(`SELECT coalesce((SELECT max(sequence) FROM revisions), 0),
		EXISTS (SELECT 1 FROM `+chosen+` JOIN revisions r ON r.id = w.id)`, list).Scan(&last, &isTaken)
	if err != nil {
		return err
	}
	if isTaken {
		return ErrChangedMeanwhile
	}
	stored, err := s.transaction.ExecContext(s.ctx, `INSERT INTO revisions (sequence, id, note_id, parent_id, second_parent_id, parent_withheld,
			created_at, note_created_at, author, unsent, hash, hidden, deleted, title, kind, aliases, properties, body)
		SELECT ?2 + 1 + o.key, w.id, w.note_id, w.parent_id, w.second_parent_id, w.parent_withheld,
			w.created_at, w.note_created_at, w.author, 0, w.hash, w.hidden, w.deleted, w.title, w.kind, w.aliases, w.properties, w.body
		FROM `+chosen, list, last)
	if err != nil {
		return fmt.Errorf("save the received revisions: %w", err)
	}
	if count, err := stored.RowsAffected(); err != nil {
		return err
	} else if count != int64(len(set.numbers)) {
		return ErrChangedMeanwhile // They wait no more.
	}
	err = s.execute(`INSERT INTO revision_attachments SELECT ?2 + 1 + o.key, a.value FROM `+chosen+` JOIN json_each(w.attachments) a`, list, last)
	if err != nil || !set.hasHidden {
		return err
	}
	return s.forgetAgentUploads(set.noteID)
}

func (s *session) dropWaiting(sender, noteID string) error {
	return s.execute(`DELETE FROM waiting_revisions WHERE sender = ? AND note_id = ?`, sender, noteID)
}
