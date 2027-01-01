package sync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// Result tells what one round did, also if it ended with an error.
type Result struct {
	// How many notes and files went to the server and came from it. A note that was merged here counts in both, and a file each time
	// that the server took it.
	NotesSent, NotesReceived, FilesSent, FilesReceived int
	// Waiting are the notes and files that this round could not bring across, and MoreWaiting counts those that the list leaves out.
	// Files that only wait for the next round at once are in neither.
	Waiting     []Waiting
	MoreWaiting int
	// NeedOwner counts those that need the owner, also among those that the list leaves out.
	NeedOwner int
	// Conflicts counts the notes that were made here to keep the version of this device, because the server's version contradicts it.
	Conflicts int
	// ComparedAll means that the server did not know what this device had read, as after a restore from a backup. The device has
	// forgotten what the server has, and the next round compares every note.
	ComparedAll bool
	// Again means that another round should follow at once: everything must be compared, notes changed all the time, or the round had no
	// time for all files.
	Again bool
	// RetryAfter is how long to wait before the next round, because trying earlier would not help: the server is full, busy or out of
	// reach. It grows with each such round in a row. It is zero if the usual pause is enough, also if only files wait: each of them has
	// a pause of its own, which the device remembers.
	RetryAfter time.Duration

	// filesLeft means that the time for files was over before the last one.
	filesLeft bool
	// newFiles counts the files that were fetched, and those that the server took at the first try.
	newFiles int
	// lacksTaken means that the server lacked a file that it had taken, so what it takes may not stay there.
	lacksTaken bool
	// fault is a panic while a file was read, or nil. Only Follow has a log for it.
	fault *fault
}

// Waiting is a note or a file that a round could not bring across.
type Waiting struct {
	// NoteID or FileHash names it, and the other one is empty.
	NoteID, FileHash string
	// ToServer tells the way that it should go.
	ToServer bool
	// Kind names the error as docs/api.md lists it, such as over_limit, or is empty.
	Kind string
	// Reason is for the owner. It can repeat words of the server, which can name a note, so it does not belong in a log.
	Reason string
	// NeedsOwner means that later rounds will not help by themselves.
	NeedsOwner bool
}

// DatabaseError is a failure of the database of this device during a round. Error leaves out what the cause says, because that can
// name a note: Unwrap returns the cause, for the owner.
type DatabaseError struct{ cause error }

func (e *DatabaseError) Error() string {
	kind := exchange.KindOf(e.cause)
	if kind.Name == exchange.KindSystem {
		return "the database of this device failed during the sync"
	}
	return fmt.Sprintf("the database of this device failed during the sync: %s (%s)", kind.Meaning, kind.Name)
}

// Unwrap returns what the database said.
func (e *DatabaseError) Unwrap() error { return e.cause }

const (
	// mostListed is how many notes and files a result or a status names.
	mostListed = 100
	// mostRounds is how many rounds Sync runs before it leaves the rest to a later call. Those that bring files forward do not count.
	mostRounds = 5
	// firstPause is how long to wait after the first round that has to be tried later. It doubles each time, up to longestPause.
	firstPause = time.Minute
	// troublesOffline is how many rounds in a row count at most after one without an answer: enough for the longest pause of such
	// rounds. The first other error after a long time without a network then does not cost an hour.
	troublesOffline = 3
)

// round is one round of a device: the state that ends with it.
type round struct {
	*Device
	ctx        context.Context
	connection Connection
	server     *remote
	result     Result
	// refusals counts how often the server called a note outdated after it was pulled.
	refusals map[string]int
	// isPulled tells that the changes of the server were read in this round, so an outdated note is one that changed since.
	isPulled bool
	// isOutdated tells that the last pass left a note that must be pulled and sent again.
	isOutdated bool
	// later is set if something must wait for longer than the usual pause. Trouble with one file never sets it.
	later bool
	// isListed has the notes that are in the result as waiting, because a round can meet one several times.
	isListed map[Waiting]bool
}

// Sync runs rounds until nothing is left that another round at once can do, and adds up what they did. A program that runs for long
// calls it now and then, and waits for at least RetryAfter in between.
//
// It has an end whatever the server says about the same files: only new ones let it go on without a limit, and unless everything must be
// compared, each file is new once at most in one Sync.
func (d *Device) Sync(ctx context.Context) (Result, error) {
	var total Result
	began := d.now()
	for counted := 0; counted < mostRounds; {
		result, err := d.roundOfSync(ctx, began)
		total.NotesSent += result.NotesSent
		total.NotesReceived += result.NotesReceived
		total.FilesSent += result.FilesSent
		total.FilesReceived += result.FilesReceived
		total.Conflicts += result.Conflicts
		total.newFiles += result.newFiles
		total.ComparedAll = total.ComparedAll || result.ComparedAll
		total.Waiting, total.MoreWaiting, total.NeedOwner = result.Waiting, result.MoreWaiting, result.NeedOwner
		total.Again, total.RetryAfter = result.Again, result.RetryAfter
		total.filesLeft, total.lacksTaken = result.filesLeft, result.lacksTaken
		if result.fault != nil {
			total.fault = result.fault
		}
		if err != nil || !result.Again {
			return total, err
		}
		if !result.bringsFilesForward() {
			counted++
		}
	}
	return total, nil
}

// bringsFilesForward tells whether files are left and new ones have moved, so that going on at once is worth it. It is not if the server
// lacks what it took: the owner must learn that before all other files are sent too. After everything had to be compared, all files
// count as new again, so a server that asks for that each time would give work without end.
func (r Result) bringsFilesForward() bool {
	return r.filesLeft && r.newFiles > 0 && !r.lacksTaken && !r.ComparedAll
}

// Round runs one round of sync with the server: it sends what changed here, takes over what changed there, and exchanges the files.
// It can be stopped through ctx at any moment, and a later round goes on from there. A second round on the same database, in this
// program or another one, gets ErrRoundRunning.
//
// The errors are ErrNotConnected, ErrBadConnection, ErrRoundRunning, ErrDeviceRemoved, ErrOtherServer, ErrOtherProtocol, ErrSameDatabase,
// ErrUnreachable, ErrRedirected, ErrBadAnswer, a *ServerError for another refusal of a whole request, such as disk_full and in_use, a
// *DatabaseError, and the one of ctx. If the server asks to compare everything in two rounds in a row, the second one ends with
// notes.ErrUnknownPosition or notes.ErrMissingParent. What is wrong with one note or one file is no error: it is in Result.Waiting.
func (d *Device) Round(ctx context.Context) (Result, error) { return d.roundOfSync(ctx, d.now()) }

// roundOfSync is Round in a sync that began at some moment. What was not too old then is remembered until the sync ends, however long it
// takes. Otherwise files that were sent at its start could be new again before its end.
func (d *Device) roundOfSync(ctx context.Context, began time.Time) (Result, error) {
	release, err := d.lock()
	if err != nil {
		return Result{}, err
	}
	defer release()
	connection, err := d.Connection()
	if err != nil {
		return Result{}, err
	}
	if current := (pairing{connection.DeviceID, connection.ServerID}); current != d.remembered { // Another program can pair too.
		d.forgetServer()
		d.remembered = current
	}
	for key, left := range d.leftAlone { // Kept for a day after its pause, so that the next try of the same file does not count as the first.
		if began.Sub(left.until) >= refusalLasts {
			delete(d.leftAlone, key)
		}
	}
	r := &round{Device: d, ctx: ctx, connection: connection, refusals: map[string]int{}, isListed: map[Waiting]bool{},
		server: &remote{client: d.client, address: connection.Address, token: connection.token, silence: d.silence}}
	return r.finish(r.run())
}

// finish decides what follows from the way in which the round ended.
func (r *round) finish(err error) (Result, error) {
	if r.ctx.Err() != nil {
		r.result.Again = false
		return r.result, r.ctx.Err()
	}
	if errors.Is(err, notes.ErrUnknownPosition) || errors.Is(err, notes.ErrMissingParent) {
		if err := r.notes.CompareAll(r.ctx, notes.Owner()); err != nil {
			return r.result, r.local(err)
		}
		// What was refused says nothing about the server as it is now.
		r.filesSentUntil = 0
		clear(r.leftAlone)
		r.result.ComparedAll = true
		// A server that works needs this once. One that asks for it again and again shall not keep the device busy, and the caller
		// learns why nothing arrives.
		if r.comparisons++; r.comparisons == 1 {
			r.result.Again = true
			return r.result, nil
		}
		r.later = true
	} else if err == nil {
		r.comparisons = 0
	}
	if err == nil && !r.later {
		r.troubles = 0
		return r.result, nil
	}
	if (err == nil || isKind(err, exchange.KindDiskFull)) && r.result.bringsFilesForward() {
		return r.result, nil // A note that must be tried later keeps no file waiting. The last of these rounds tells of it.
	}
	r.troubles++
	r.result.Again = false
	longest := longestPause
	if errors.Is(err, ErrUnreachable) {
		longest = longestUnreachable
	}
	r.result.RetryAfter = pauseAfter(r.troubles, longest, err)
	if errors.Is(err, ErrUnreachable) {
		r.troubles = min(r.troubles, troublesOffline)
	}
	return r.result, err
}

// pauseAfter is how long to wait after some failures in a row, the last one with err: longer each time, or as long as the server asks.
func pauseAfter(failures int, longest time.Duration, err error) time.Duration {
	pause := min(firstPause<<min(failures-1, 10), longest)
	var refused *ServerError
	if errors.As(err, &refused) {
		pause = max(pause, refused.RetryAfter)
	}
	return pause
}

// local is for an error of the database of this device that ends the round.
func (r *round) local(err error) error { return ofDatabase(r.ctx, err) }

// ofDatabase wraps an error of the database of this device, unless the work was stopped.
func ofDatabase(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return &DatabaseError{err}
}

func (r *round) run() error {
	if err := r.greet(); err != nil {
		return err
	}
	// A server whose disk is full takes nothing, but it still gives. So the round goes on without sending, and ends with that error.
	var full error
	send := func(hiding bool) error {
		if full != nil {
			return nil
		}
		err := r.sendNotes(hiding)
		if isKind(err, exchange.KindDiskFull) {
			full, err = err, nil
		}
		return err
	}
	// What hides a note goes first: the pull can take long or fail, and until then agents can read the note on the server.
	if err := send(true); err != nil {
		return err
	}
	for pass := 1; ; pass++ {
		r.isOutdated = false
		if err := r.takeChanges(); err != nil {
			return err
		}
		r.isPulled = true
		if err := r.pull(); err != nil {
			return err
		}
		if err := send(true); err != nil {
			return err
		}
		if pass == 1 && full == nil { // A merge adds no file, so once is enough.
			if err := r.sendFiles(); err != nil {
				return err
			}
		}
		if err := send(false); err != nil {
			return err
		}
		if !r.isOutdated {
			break
		}
		if pass == mostRefusals {
			r.result.Again = true
			break
		}
	}
	if err := r.fetchFiles(); err != nil {
		return err
	}
	return full
}

// greet makes sure that the server is the one that was paired, and that it has the same calls.
func (r *round) greet() error {
	server, err := ask[exchange.SyncServer](r.ctx, r.server, http.MethodGet, "/api/v1/sync", nil, smallAnswer)
	if err != nil {
		return err
	}
	if server.Protocol != exchange.SyncProtocol {
		older := "the server"
		if server.Protocol > exchange.SyncProtocol {
			older = "this program"
		}
		return fmt.Errorf("%w: it has %d, and this program %d. Update %s", ErrOtherProtocol, server.Protocol, exchange.SyncProtocol, older)
	}
	if server.ServerID != r.connection.ServerID {
		return ErrOtherServer
	}
	identity, err := r.identity(r.ctx)
	if err != nil {
		return r.local(err)
	}
	if identity == server.ServerID { // The database was replaced by a copy of the server's since it was paired.
		return ErrSameDatabase
	}
	state, err := r.state()
	if state == (notes.SyncState{}) { // Before the first round, or another program has made this device forget what the server has.
		r.filesSentUntil = 0
	}
	return err
}

// state returns where the device is in the changes of the server at this moment. Every request carries its proof.
func (r *round) state() (notes.SyncState, error) {
	state, err := r.notes.SyncState(r.ctx, notes.Owner())
	if err != nil {
		return state, r.local(err)
	}
	return state, nil
}

func positionText(position notes.Position) string {
	text, _ := exchange.Position(position).MarshalText() // It never fails.
	return string(text)
}

// takeChanges reads the list of what changed on the server, page by page.
func (r *round) takeChanges() error {
	for range mostPages {
		state, err := r.state()
		if err != nil {
			return err
		}
		query := url.Values{"after": {positionText(state.Read)}, "proof": {positionText(state.Proof)}, "limit": {strconv.Itoa(mostNotes)}}
		page, err := ask[exchange.SyncChanges](r.ctx, r.server, http.MethodGet, "/api/v2/sync/changes?"+query.Encode(), nil, listAnswer)
		if err != nil {
			return err
		}
		list := notes.ChangeList{Last: notes.Position(page.Last), Newest: notes.Position(page.Newest), More: page.More}
		for _, changed := range page.Data {
			list.Notes = append(list.Notes, notes.ChangedNote{NoteID: changed.ID, RevisionID: changed.Revision, Number: changed.Number})
		}
		if err := r.notes.TakeChanges(r.ctx, notes.Owner(), state.Read, list); errors.Is(err, notes.ErrBadChanges) {
			return fmt.Errorf("%w: its list of changes does not go forward", ErrBadAnswer)
		} else if err != nil {
			return r.local(err)
		}
		if !page.More {
			return nil
		}
	}
	return fmt.Errorf("%w: its list of changes has no end", ErrBadAnswer)
}

// wait adds a note or a file to those that the round leaves behind.
func (r *round) wait(waiting Waiting) {
	if waiting.NoteID != "" {
		note := Waiting{NoteID: waiting.NoteID, ToServer: waiting.ToServer}
		if r.isListed[note] {
			return
		}
		r.isListed[note] = true
	}
	if waiting.NeedsOwner {
		r.result.NeedOwner++
	}
	if len(r.result.Waiting) == mostListed {
		r.result.MoreWaiting++
		return
	}
	r.result.Waiting = append(r.result.Waiting, waiting)
}

// kindOf names an error for a program, or returns nothing if the error is of no kind that has a name.
func kindOf(err error) string {
	var refused *ServerError
	if errors.As(err, &refused) && refused.Kind != "" {
		return refused.Kind
	}
	if name := exchange.KindOf(err).Name; name != exchange.KindSystem {
		return name
	}
	return ""
}

// forOwnerOf returns the error with what the server said, if it is a refusal of the server.
func forOwnerOf(err error) error {
	var refused *ServerError
	if errors.As(err, &refused) {
		return forOwner{refused}
	}
	return err
}

// isOfOneNote tells whether an error of the database of this device is about one note only, so that the round goes on.
func isOfOneNote(err error) bool {
	switch exchange.KindOf(err).Name {
	case "bad_revision", exchange.KindOverLimit, exchange.KindInvalid, "waiting_full", "damaged":
		return true
	}
	return false
}

func pullKey(note notes.WantedNote) string {
	return "pull " + note.NoteID + " " + strconv.FormatInt(note.Number, 10)
}

func sendKey(note notes.UnsentNote) string { return "send " + note.NoteID + " " + note.RevisionID }

// leaveAlone lists a note or a file as waiting, and lets no round try it before the end of a pause.
func (r *round) leaveAlone(key string, waiting Waiting, pause time.Duration) {
	r.leftAlone[key] = leftAlone{r.now().Add(pause), r.leftAlone[key].tries + 1, waiting}
	r.wait(waiting)
}

// skips tells whether a note or a file is still left alone, a note in the same version, and lists it as waiting then.
func (r *round) skips(key string) bool {
	left, isKnown := r.leftAlone[key]
	if !isKnown || !r.now().Before(left.until) {
		return false
	}
	r.wait(left.waiting)
	return true
}

// pull takes over the notes that the server has in another version.
func (r *round) pull() error {
	for after := int64(0); ; {
		wanted, err := r.notes.Wanted(r.ctx, notes.Owner(), after, mostNotes)
		if err != nil {
			return r.local(err)
		}
		if len(wanted) == 0 {
			return nil
		}
		after = wanted[len(wanted)-1].Number
		asked := make([]notes.WantedNote, 0, len(wanted))
		for _, note := range wanted {
			if !r.skips(pullKey(note)) {
				asked = append(asked, note)
			}
		}
		if err := r.pullAll(asked); err != nil {
			return err
		}
	}
}

// pullAll asks for some notes at once, and again for those that the answer left out or brought in part.
func (r *round) pullAll(wanted []notes.WantedNote) error {
	// The revisions that came for each note. A server could send the same parts again and again, or take turns with two of them.
	came := map[string]map[string]bool{}
	for _, note := range wanted {
		came[note.NoteID] = map[string]bool{}
	}
	for asked := 0; len(wanted) > 0; asked++ {
		if asked == mostPages {
			return fmt.Errorf("%w: its notes have no end", ErrBadAnswer)
		}
		state, err := r.state()
		if err != nil {
			return err
		}
		request := exchange.SyncReadRequest{Proof: (*exchange.Position)(&state.Proof)}
		for _, note := range wanted {
			request.Notes = append(request.Notes, exchange.SyncReadNote{ID: note.NoteID, Have: append([]string{}, note.Have...), After: note.After})
		}
		answer, err := ask[partsAnswer](r.ctx, r.server, http.MethodPost, "/api/v2/sync/read", request, revisionsAnswer)
		if err != nil {
			return err
		}
		if len(answer.Data) == 0 || len(answer.Data) > len(wanted) {
			return fmt.Errorf("%w: it has %d notes for %d that were asked", ErrBadAnswer, len(answer.Data), len(wanted))
		}
		left := append([]notes.WantedNote{}, wanted[len(answer.Data):]...)
		for position, part := range answer.Data {
			note := wanted[position]
			if part.ID != note.NoteID {
				return fmt.Errorf("%w: it has other notes than those that were asked", ErrBadAnswer)
			}
			hasMore, err := r.take(&note, part, came[note.NoteID])
			if err != nil {
				return err
			}
			if hasMore {
				left = append(left, note)
			}
		}
		wanted = left
	}
	return nil
}

// take stores a part of a note. If the part is the last one, the note is joined with what this device has. hasMore asks for the
// next part, from the place that the note then names. came has the revisions of the parts before, and gets those of this one.
func (r *round) take(note *notes.WantedNote, part exchange.SyncPart, came map[string]bool) (hasMore bool, err error) {
	newest := notes.Position(part.Newest)
	if part.Error != nil {
		return false, r.refusePull(*note, refusalOfNote(part.NoteFailure), newest)
	}
	if part.Head == nil {
		return false, fmt.Errorf("%w: a note has no current revision", ErrBadAnswer)
	}
	received := make([]notes.SharedRevision, 0, len(part.Revisions))
	for _, revision := range part.Revisions {
		if revision.ID != note.NoteID {
			return false, fmt.Errorf("%w: a note comes with revisions of another one", ErrBadAnswer)
		}
		shared, err := revision.Shared()
		if err != nil {
			return false, r.refusePull(*note, err, newest)
		}
		received = append(received, shared)
	}
	problems, err := r.notes.Receive(r.ctx, notes.Owner(), "", received, notes.Position{})
	if err != nil {
		return false, r.local(err)
	}
	if len(problems) > 0 {
		return false, r.refusePull(*note, problems[0].Err, newest)
	}
	if part.More {
		bringsNew := false
		for _, revision := range received {
			bringsNew = bringsNew || !came[revision.ID]
			came[revision.ID] = true
		}
		if !bringsNew {
			return false, fmt.Errorf("%w: a part of a note brings nothing new", ErrBadAnswer)
		}
		note.After = received[len(received)-1].ID
		return true, nil
	}
	madeConflict, err := r.notes.Merge(r.ctx, notes.Owner(), *note, *part.Head, r.connection.Name, newest)
	switch {
	case err == nil:
		r.result.NotesReceived++
		if madeConflict {
			r.result.Conflicts++
		}
		return false, nil
	case r.ctx.Err() != nil:
		return false, r.ctx.Err()
	case errors.Is(err, notes.ErrMissingParent):
		return false, notes.ErrMissingParent // Without the words of the core, which name the note.
	case errors.Is(err, notes.ErrChangedMeanwhile):
		r.wait(Waiting{NoteID: note.NoteID, Kind: kindOf(err), Reason: err.Error()})
		return false, nil
	case isOfOneNote(err):
		return false, r.refusePull(*note, err, newest)
	}
	return false, r.local(err)
}

// refusePull records why a note of the server cannot be taken over, and goes on. newest is the proof that came with the note.
func (r *round) refusePull(note notes.WantedNote, problem error, newest notes.Position) error {
	if isKind(problem, exchange.KindNotFound) { // The note was purged there. With a proof, it is wanted no more.
		err := r.notes.SetProblem(r.ctx, notes.Owner(), note, notes.ErrNotFound, newest)
		if errors.Is(err, notes.ErrBadChanges) {
			r.wait(Waiting{NoteID: note.NoteID, Kind: exchange.KindNotFound, Reason: "the server says that the note is gone, but does not prove it"})
			return nil
		}
		if err != nil {
			return r.local(err)
		}
		return nil
	}
	problem = forOwnerOf(problem)
	if err := r.notes.SetProblem(r.ctx, notes.Owner(), note, problem, newest); err != nil {
		return r.local(err)
	}
	waiting := Waiting{NoteID: note.NoteID, Kind: kindOf(problem), Reason: problem.Error()}
	if errors.Is(problem, notes.ErrWaitingFull) { // Only that one passes by itself.
		r.wait(waiting)
		return nil
	}
	waiting.NeedsOwner = true
	r.leaveAlone(pullKey(note), waiting, refusalLasts)
	return nil
}

// sendNotes sends the notes that the server does not have in their current version: those that hide something, or the others.
func (r *round) sendNotes(hiding bool) error {
	var full error
	after := int64(0)
	for range mostPages { // Somebody could change notes all the time. Then the next round goes on.
		unsent, err := r.notes.Unsent(r.ctx, notes.Owner(), hiding, after, mostNotes)
		if err != nil {
			return r.local(err)
		}
		if len(unsent) == 0 {
			break
		}
		after = unsent[len(unsent)-1].Number
		err = r.sendPage(unsent, hiding)
		if hiding && isKind(err, exchange.KindDiskFull) {
			full = err
		} else if err != nil {
			return err
		}
	}
	return full
}

// batch is a request with several notes, each in full.
type batch struct {
	notes     []notes.UnsentNote
	heads     []string
	revisions []exchange.SyncRevision
	size      int64
}

// sendPage sends short notes together, and each long one alone, in parts. What hides a note goes alone too, because the server takes
// such a request on a nearly full disk if it is small.
func (r *round) sendPage(unsent []notes.UnsentNote, hiding bool) error {
	var together batch
	var full error
	flush := func() error {
		sent := together
		together = batch{}
		return r.sendTogether(sent)
	}
	for _, note := range unsent {
		if key := sendKey(note); r.skips(key) {
			if note.Problem == "" { // It was removed when the server confirmed an earlier version, which was still on its way.
				if err := r.notes.SetSendProblem(r.ctx, notes.Owner(), note.NoteID, errors.New(r.leftAlone[key].waiting.Reason)); err != nil {
					return r.local(err)
				}
			}
			continue
		}
		part, err := r.notes.RevisionsAfter(r.ctx, notes.Owner(), note.NoteID, []string{note.ConfirmedID}, "", notes.Position{}, r.partSize)
		if errors.Is(err, notes.ErrNotFound) && r.ctx.Err() == nil { // Purged since it was listed.
			continue
		}
		if err != nil {
			return r.local(err)
		}
		isAlone := hiding || part.More || part.Size > r.partSize
		isFull := together.size+part.Size > r.partSize || len(together.revisions)+len(part.Revisions) > notes.MaxPartRevisions ||
			len(together.notes) == mostNotes
		if isAlone || isFull {
			if err := flush(); err != nil {
				return err
			}
		}
		if isAlone {
			err := r.sendAlone(note, part)
			if hiding && isKind(err, exchange.KindDiskFull) { // The next one can be small enough to pass on a nearly full disk.
				full = err
			} else if err != nil {
				return err
			}
			continue
		}
		together.notes, together.heads = append(together.notes, note), append(together.heads, part.Head)
		together.revisions = append(together.revisions, exchange.ListOf(part.Revisions, exchange.NewSyncRevision).Data...)
		together.size += part.Size
	}
	if err := flush(); err != nil {
		return err
	}
	return full
}

// push sends revisions, and returns the result of each note that the request names.
func (r *round) push(revisions []exchange.SyncRevision, accept []exchange.SyncAccept) (map[string]exchange.SyncPushed, error) {
	state, err := r.state()
	if err != nil {
		return nil, err
	}
	request := exchange.SyncPushRequest{Proof: (*exchange.Position)(&state.Proof), Revisions: revisions, Accept: accept}
	if request.Revisions == nil {
		request.Revisions = []exchange.SyncRevision{}
	}
	if request.Accept == nil {
		request.Accept = []exchange.SyncAccept{}
	}
	answer, err := ask[exchange.SyncResults[exchange.SyncPushed]](r.ctx, r.server, http.MethodPost, "/api/v2/sync/push", request, resultsAnswer)
	if err != nil {
		return nil, err
	}
	results := map[string]exchange.SyncPushed{}
	for _, result := range answer.Data {
		results[result.ID] = result
	}
	return results, nil
}

func (r *round) sendTogether(together batch) error {
	if len(together.notes) == 0 {
		return nil
	}
	accept := make([]exchange.SyncAccept, len(together.notes))
	for position, note := range together.notes {
		accept[position] = exchange.SyncAccept{ID: note.NoteID, Revision: together.heads[position]}
	}
	results, err := r.push(together.revisions, accept)
	if err != nil {
		return err
	}
	for position, note := range together.notes {
		if err := r.pushed(note, together.heads[position], results, true); err != nil {
			return err
		}
	}
	return nil
}

// sendAlone sends one note in as many requests as it needs. Only the last one asks the server to accept it.
func (r *round) sendAlone(note notes.UnsentNote, part notes.RevisionPart) error {
	for {
		var accept []exchange.SyncAccept
		if !part.More {
			accept = []exchange.SyncAccept{{ID: note.NoteID, Revision: part.Head}}
		}
		results, err := r.push(exchange.ListOf(part.Revisions, exchange.NewSyncRevision).Data, accept)
		if err != nil {
			return err
		}
		if err := r.pushed(note, part.Head, results, !part.More); err != nil || !part.More || results[note.NoteID].Error != nil {
			return err
		}
		after := part.Revisions[len(part.Revisions)-1].ID
		part, err = r.notes.RevisionsAfter(r.ctx, notes.Owner(), note.NoteID, []string{note.ConfirmedID}, after, notes.Position{}, r.partSize)
		if errors.Is(err, notes.ErrNotFound) && r.ctx.Err() == nil {
			return nil
		}
		if err != nil {
			return r.local(err)
		}
	}
}

// pushed does what the result of a note asks for. isLast tells whether the request asked the server to accept the note.
func (r *round) pushed(note notes.UnsentNote, head string, results map[string]exchange.SyncPushed, isLast bool) error {
	result, isThere := results[note.NoteID]
	if !isThere {
		return fmt.Errorf("%w: it has no result for a note that was sent", ErrBadAnswer)
	}
	if result.Error == nil {
		if result.Accepted != isLast || result.Accepted && result.Newest == nil {
			return fmt.Errorf("%w: it does not say whether it accepted a note", ErrBadAnswer)
		}
		if !isLast {
			return nil
		}
		if err := r.notes.Confirm(r.ctx, notes.Owner(), note.NoteID, head, notes.Position(*result.Newest)); err != nil {
			return r.local(err)
		}
		r.result.NotesSent++
		return nil
	}
	refused := refusalOfNote(result.NoteFailure)
	waiting := Waiting{NoteID: note.NoteID, ToServer: true, Kind: refused.Kind, Reason: forOwner{refused}.Error()}
	switch {
	case errors.Is(refused, notes.ErrMissingParent):
		return notes.ErrMissingParent
	case errors.Is(refused, notes.ErrOutdated):
		if !r.isPulled { // The pull that follows brings what the server has.
			return nil
		}
		r.isOutdated = true
		if r.refusals[note.NoteID]++; r.refusals[note.NoteID] == mostRefusals {
			r.wait(waiting)
		}
		return nil
	case errors.Is(refused, notes.ErrChangedMeanwhile):
	case errors.Is(refused, notes.ErrWaitingFull):
		r.later = true
	default: // The server will never take this revision, or the owner must look at the server first.
		waiting.NeedsOwner = true
		if err := r.notes.SetSendProblem(r.ctx, notes.Owner(), note.NoteID, forOwner{refused}); err != nil {
			return r.local(err)
		}
		r.leaveAlone(sendKey(note), waiting, refusalLasts)
		return nil
	}
	r.wait(waiting)
	return nil
}
