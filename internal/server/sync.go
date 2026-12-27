package server

import (
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

const (
	// mostSyncNotes is for one page of changes, and for the notes of one request.
	mostSyncNotes = 200
	// mostSizeToHide is for a request that hides notes although the disk is nearly full.
	mostSizeToHide = 1 << 20

	// deviceRequests is how many requests of one device are at work at the same time. A device syncs in one round at a time, so a second
	// one only repeats a request whose answer was lost, and waits until the first one has ended.
	deviceRequests = 1
	// revisionTransfers is how many requests with revisions are at work for all devices together, slow lines included. Each one can
	// hold a text of 10 MB several times.
	revisionTransfers = 2
)

// viewerForSync is the only right on notes that a device has: sync needs that of the owner, because it moves hidden notes and whole
// histories. The visitor itself has no viewer, so every other call would refuse a device even if its route let one in.
func (q *request) viewerForSync() notes.Viewer {
	if q.visitor.level != device {
		return notes.Viewer{}
	}
	return notes.Owner()
}

// withRevisions returns a route for devices that takes a JSON object and moves revisions. Its requests use up little, however many
// devices there are and however slow: few of them are let in before their body is read, and only one works at a time, in turn with the
// large notes of agents. So the owner never waits for more than one of them.
func withRevisions[Body any](path string, size bodySize, call func(*request, Body) (any, error)) route {
	return route{method: post, path: path, who: device, takesBody: true, isLong: true, run: func(q *request) error {
		done, err := q.server.transfers.Take(q.Context(), q.server.limits.turn)
		if err != nil {
			return err
		}
		defer done()
		_, parse, err := receiveObject[Body](q, size)
		if err != nil {
			return err
		}
		var answer encoded
		err = q.oneAtATime(math.MaxInt64, func() error { // This asks for admission again: the device can have been removed while the body came.
			body, err := parse()
			if err != nil {
				return err
			}
			document, err := call(q, body)
			if err != nil {
				return err
			}
			answer, err = encode(document)
			return err
		})
		if err != nil {
			return err
		}
		q.sendInPieces(answer)
		return nil
	}}
}

// sendInPieces gives a slow line time as long as something arrives, but not for ever.
func (q *request) sendInPieces(document encoded) {
	const pieceSize = 256 << 10
	setTextHeaders(q.answer.Header(), jsonType, len(document))
	q.answer.WriteHeader(http.StatusOK)
	limits, controller := q.server.limits, http.NewResponseController(q.answer)
	for end := time.Now().Add(limits.transfer); len(document) > 0; {
		piece := document[:min(len(document), pieceSize)]
		controller.SetWriteDeadline(time.Now().Add(min(limits.send, time.Until(end))))
		if _, err := io.WriteString(q.answer, string(piece)); err != nil {
			return // The visitor has gone, or is too slow. The length tells it that a part is missing.
		}
		document = document[len(piece):]
	}
}

func (q *request) position(name string) (position exchange.Position, err error) {
	if !q.query.Has(name) {
		return position, failed(exchange.KindUsage, "%s is needed: a position from an answer before, or 0", name)
	}
	if err := position.UnmarshalText([]byte(q.query.Get(name))); err != nil {
		return position, failed(exchange.KindUsage, "%s: %w", name, err)
	}
	return position, nil
}

var errNoProof = failed(exchange.KindUsage, `"proof" is needed: the newest position of the last answer that was used, or "0" if there is none`)

func listChanges(q *request) (any, error) {
	limit, err := q.number("limit", mostSyncNotes, 1, mostSyncNotes)
	if err != nil {
		return nil, err
	}
	after, afterErr := q.position("after")
	proof, proofErr := q.position("proof")
	if err := errors.Join(afterErr, proofErr); err != nil {
		return nil, err
	}
	list, err := q.notes().Changes(q.Context(), q.viewerForSync(), notes.Position(after), notes.Position(proof), limit)
	return exchange.NewSyncChanges(list), err
}

// ofOneNote are the errors that say something about one note only. The others end the request, because the next note would fail too.
var ofOneNote = []error{notes.ErrNotFound, notes.ErrMissingParent, notes.ErrOutdated, notes.ErrBadRevision, notes.ErrTooLong, notes.ErrWaitingFull, notes.ErrChangedMeanwhile, store.ErrDamaged}

func isOfOneNote(err error) bool {
	return slices.ContainsFunc(ofOneNote, func(one error) bool { return errors.Is(err, one) })
}

// describeFailure also lets the log name the kind if something is wrong with the server: the status will not tell it.
func (q *request) describeFailure(err error) exchange.NoteFailure {
	kind := exchange.KindOf(err)
	message := err.Error()
	if kind.Status >= http.StatusInternalServerError {
		message, q.answer.kind = brokenMessage, kind.Name
	}
	return exchange.NewNoteFailure(kind, message)
}

// readRevisions answers for as many of the notes as fit, and always for the first one.
func readRevisions(q *request, body exchange.SyncReadRequest) (any, error) {
	if body.Proof == nil {
		return nil, errNoProof
	}
	if len(body.Notes) > mostSyncNotes {
		return nil, failed(exchange.KindOverLimit, "one request can ask for at most %d notes", mostSyncNotes)
	}
	if err := requireEachOnce("notes", body.Notes, func(wanted exchange.SyncReadNote) string { return wanted.ID }); err != nil {
		return nil, err
	}
	results := exchange.SyncResults[exchange.SyncPart]{Data: []exchange.SyncPart{}}
	left := q.server.limits.syncPage
	for _, wanted := range body.Notes {
		part, err := q.notes().RevisionsAfter(q.Context(), q.viewerForSync(), wanted.ID, wanted.Have, wanted.After, notes.Position(*body.Proof), left)
		if err != nil && !isOfOneNote(err) {
			return nil, err
		}
		if err != nil {
			part = notes.RevisionPart{Newest: part.Newest}
		}
		if part.Size > left && len(results.Data) > 0 { // A large revision goes alone, with the next request.
			break
		}
		result := exchange.NewSyncPart(wanted.ID, part)
		if err != nil {
			result.NoteFailure = q.describeFailure(err)
		}
		results.Data = append(results.Data, result)
		if left -= part.Size; left <= 0 {
			break
		}
	}
	return results, nil
}

// requireEachOnce refuses a list of a request that names a note twice: its results would contradict each other or repeat the work.
func requireEachOnce[Item any](field string, items []Item, idOf func(Item) string) error {
	isNamed := map[string]bool{}
	for _, item := range items {
		if isNamed[idOf(item)] {
			return failed(exchange.KindUsage, "%q names the note %q twice", field, notes.Shorten(idOf(item)))
		}
		isNamed[idOf(item)] = true
	}
	return nil
}

// pushNotes lets revisions wait, then makes the named ones the current ones of their notes.
func pushNotes(q *request, body exchange.SyncPushRequest) (any, error) {
	if body.Proof == nil {
		return nil, errNoProof
	}
	if len(body.Accept) > mostSyncNotes || len(body.Revisions) > notes.MaxPartRevisions {
		return nil, failed(exchange.KindOverLimit, "one request can bring at most %d revisions and name %d notes to accept", notes.MaxPartRevisions, mostSyncNotes)
	}
	if err := requireEachOnce("accept", body.Accept, func(wanted exchange.SyncAccept) string { return wanted.ID }); err != nil {
		return nil, err
	}
	if err := q.requireSpace(body); err != nil {
		return nil, err
	}
	order := []string{} // Of the notes, as the request names them.
	results := map[string]*exchange.SyncPushed{}
	resultOf := func(noteID string) *exchange.SyncPushed {
		if results[noteID] == nil {
			order = append(order, noteID)
			results[noteID] = &exchange.SyncPushed{ID: noteID}
		}
		return results[noteID]
	}
	problems := []notes.NoteProblem{}
	received := []notes.SharedRevision{}
	for _, sent := range body.Revisions {
		resultOf(sent.ID)
		revision, err := sent.Shared()
		if err != nil {
			problems = append(problems, notes.NoteProblem{NoteID: sent.ID, Err: err}) // Said instead of what Receive says of it.
		}
		received = append(received, revision)
	}
	viewer, sender, proof := q.viewerForSync(), q.visitor.device.ID, notes.Position(*body.Proof)
	refused, err := q.notes().Receive(q.Context(), viewer, sender, received, proof)
	if err != nil {
		return nil, err
	}
	for _, problem := range append(refused, problems...) {
		resultOf(problem.NoteID).NoteFailure = q.describeFailure(problem.Err)
	}
	for _, wanted := range body.Accept {
		result := resultOf(wanted.ID)
		if result.Error != nil {
			continue
		}
		newest, err := q.notes().Accept(q.Context(), viewer, sender, wanted.ID, wanted.Revision, proof)
		if err != nil && !isOfOneNote(err) {
			return nil, err
		}
		if err != nil {
			result.NoteFailure = q.describeFailure(err)
			continue
		}
		result.Accepted, result.Newest = true, (*exchange.Position)(&newest)
	}
	document := exchange.SyncResults[exchange.SyncPushed]{Data: []exchange.SyncPushed{}}
	for _, noteID := range order {
		document.Data = append(document.Data, *results[noteID])
	}
	return document, nil
}

// requireSpace refuses before the disk is full, because then the owner could save nothing either. Hiding needs less,
// because agents can read the note until then, and the owner may be far from the server.
func (q *request) requireSpace(body exchange.SyncPushRequest) error {
	free, err := q.server.Store.FreeSpace()
	if err != nil {
		return err
	}
	needed := q.server.limits.freeSpace
	onlyHides, isBrought := len(body.Revisions) > 0 && q.bodyLength <= mostSizeToHide, map[string]bool{}
	for _, sent := range body.Revisions {
		onlyHides = onlyHides && sent.Hidden
		isBrought[sent.ID] = true
	}
	for _, wanted := range body.Accept {
		onlyHides = onlyHides && isBrought[wanted.ID] // Something else can wait from before, and be large and visible.
	}
	if onlyHides {
		needed = q.server.limits.freeSpaceToHide
	}
	if free < needed {
		return failed(exchange.KindDiskFull, "the disk of the server has too little free space, so it takes no notes from devices")
	}
	return nil
}
