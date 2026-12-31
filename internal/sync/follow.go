package sync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// Pace is how often Follow works.
type Pace struct {
	// Look is the time between two looks at the notes and the connection of this database. A look asks nothing of the server.
	Look time.Duration
	// Rest is the longest time without a sync, because only a sync tells what changed on the server.
	Rest time.Duration
	// Longest is after how long a sync is stopped, because nothing else limits it. What was exchanged stays, and the next one goes on
	// from there.
	Longest time.Duration
}

// UsualPace leaves a first sync 12 hours: 20 GB of files take about 9 hours on a line of 5 Mbit/s.
var UsualPace = Pace{Look: 5 * time.Second, Rest: time.Minute, Longest: 12 * time.Hour}

// final are the errors after which only another connection helps. Asking again would also count as a wrong secret on the server.
var final = []error{ErrDeviceRemoved, ErrOtherServer, ErrOtherProtocol, ErrSameDatabase}

var errFault = errors.New("the sync failed inside knoten: please report this")

// fault is an errFault with what the log needs to find it. Nothing of that is in the text of the error.
type fault struct{ cause, stack string }

func (f *fault) Error() string { return errFault.Error() }

func (f *fault) Unwrap() error { return errFault }

// newFault describes a panic. Only the function that recovers it may call this, so that the stack still has its place.
func newFault(cause any) *fault {
	what := fmt.Sprintf("%T", cause) // Without its text, which could hold a part of a note, unless it comes from Go itself.
	if failure, isFromGo := cause.(runtime.Error); isFromGo {
		what = failure.Error()
	}
	return &fault{what, string(debug.Stack())}
}

// State is how the sync of Follow is.
type State string

const (
	Starting   State = "starting" // No sync has ended since Follow began, or since the database was connected.
	Works      State = "works"
	Waits      State = "waits"       // Sync works, but some notes or files wait for a later one.
	NeedsOwner State = "needs_owner" // Sync works, but some notes or files need the owner.
	Failed     State = "failed"      // The next sync can work.
	Stopped    State = "stopped"     // No later sync can work with this connection.
)

// Following is what Follow knows at one moment. Nothing in it is changed later. It is for the owner: Err and Waiting can hold more than a
// log may have.
type Following struct {
	State State
	// Message has the words of the log for the state. It is empty while Starting.
	Message string
	// Err is why a sync failed or no other one follows, or nil.
	Err error
	// LastSuccess is when the last sync that worked ended, or zero.
	LastSuccess time.Time
	// Waiting, MoreWaiting and NeedOwner are those of the Result of that sync.
	Waiting                []Waiting
	MoreWaiting, NeedOwner int

	pairing pairing
	// quietUntil is the end of a pause that SyncNow must not cut short, or zero.
	quietUntil time.Time
}

// demand is what SyncNow and Follow tell each other.
type demand struct {
	woken chan struct{} // Has one entry if Follow shall look at once.

	mutex sync.Mutex
	// isAsked means that a sync was asked for and has not begun, and isRunning that one runs, or that Follow looks whether it can.
	isAsked, isRunning bool
}

func (d *demand) ask() {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	d.isAsked = true
}

// take tells whether a sync was asked for, which then counts as running. What is asked for from here on is about the next one.
func (d *demand) take() (wasAsked bool) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	wasAsked = d.isAsked
	d.isAsked, d.isRunning = false, wasAsked
	return wasAsked
}

func (d *demand) setRunning(isRunning bool) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	d.isRunning = isRunning
}

// SyncNow asks Follow, which must run on this Device, for a sync at once, and does not wait for it. If one runs, a single other one
// follows it, however often this is called.
//
// It does nothing if no sync can work with the connection, or if there is none. A pause after a round stays too: the server has asked for
// it, or the pauses keep a server that does not work from keeping this device busy. Only one after ErrUnreachable is cut short, because
// nobody asked for that one, and the network can be back.
func (d *Device) SyncNow() {
	connection, err := d.Connection()
	if err != nil {
		return
	}
	if known := d.Following(connection); known.State == Stopped || time.Now().Before(known.quietUntil) {
		return
	}
	d.demand.ask()
	select {
	case d.demand.woken <- struct{}{}:
	default:
	}
}

// IsSyncing tells whether Follow runs a sync, or was asked for one that has not begun. Once it is false, Following tells how that sync
// ended.
func (d *Device) IsSyncing() bool {
	d.demand.mutex.Lock()
	defer d.demand.mutex.Unlock()
	return d.demand.isAsked || d.demand.isRunning
}

// Following tells how the sync with a connection is, if Follow runs on this Device. It never waits for a round. A connection that cannot
// be used is no state of its own: Connection tells that.
func (d *Device) Following(connection Connection) Following {
	known := d.following.Load()
	if known == nil || known.pairing != (pairing{connection.DeviceID, connection.ServerID}) { // Follow has not seen this connection yet.
		return Following{State: Starting}
	}
	return *known
}

// worksInPart starts the states in which notes or files wait.
const worksInPart = "sync works, but some notes or files "

// Follow syncs the database by itself until ctx is cancelled: at once, soon after a change of the notes, and at the latest after
// pace.Rest, or later if a round asks for more time. SyncNow brings a sync forward. If files are left and new ones have moved, it goes on
// at the next look. It returns when nothing of it runs any more, so the database can then be closed.
//
// It sees when another program connects or disconnects the database. Without a connection it only looks for one, and after an error
// that no later round can mend it waits for another connection.
//
// The log gets a line when the state of the sync changes, and one each time that conflict notes were made. It never has anything about a
// note or the server. Following tells the same at any moment.
func (d *Device) Follow(ctx context.Context, pace Pace, log *slog.Logger) {
	f := &follower{Device: d, pace: pace, log: log}
	for ctx.Err() == nil {
		f.isAsked = d.demand.take()
		f.lookSafely(ctx)
		known := f.known // A copy, because the next look changes f.known while others read this.
		d.following.Store(&known)
		d.demand.setRunning(false) // After the state is told, as IsSyncing promises.
		select {
		case <-ctx.Done():
		case <-d.demand.woken:
		case <-time.After(pace.Look):
		}
	}
}

// follower is what Follow knows between two looks.
type follower struct {
	*Device
	pace Pace
	log  *slog.Logger

	connection Connection // The zero one if there is none.
	isAsked    bool       // SyncNow has asked for this look.
	isOver     bool       // No round can succeed with this connection.
	next       time.Time  // When a round is due, also without a change.
	isPausing  bool       // A change does not bring the next round forward.
	// covered is the newest change of this database when the last round that ended well began.
	covered notes.Position
	told    string // The state that the log has.
	known   Following
}

// lookSafely is look, but a fault in knoten does not end the program, which has other work.
func (f *follower) lookSafely(ctx context.Context) {
	defer func() {
		if cause := recover(); cause != nil {
			if !f.isOver { // Each look could meet the same one.
				f.logFault(newFault(cause))
			}
			f.stop(errFault)
		}
	}()
	f.look(ctx)
}

func (f *follower) logFault(found *fault) {
	f.log.Error(errFault.Error(), "cause", found.cause, "stack", found.stack)
}

// stop ends the work for this connection.
func (f *follower) stop(reason error) {
	f.isOver = true
	f.become(Stopped, reason, slog.LevelError, "sync has stopped until this database is connected again or knoten starts again", "error", reason)
}

func (f *follower) look(ctx context.Context) {
	connection, err := f.Connection()
	if errors.Is(err, ErrNotConnected) {
		if f.connection != (Connection{}) {
			f.tell(slog.LevelInfo, "sync has ended: this database is not connected any more")
		}
		f.start(Connection{})
		return
	}
	if err != nil { // The owner can repair the file while this runs.
		f.tell(slog.LevelWarn, "sync waits for a usable connection", "error", err)
		return
	}
	if connection != f.connection {
		f.start(connection)
	}
	if !f.isOver && f.isDue(ctx) {
		f.sync(ctx)
	}
}

// start forgets everything about the connection before this one.
func (f *follower) start(connection Connection) {
	f.connection, f.isOver, f.next, f.isPausing, f.covered, f.told = connection, false, time.Time{}, false, notes.Position{}, ""
	f.known = Following{State: Starting, pairing: pairing{connection.DeviceID, connection.ServerID}}
}

func (f *follower) isDue(ctx context.Context) bool {
	now := time.Now()
	if !now.Before(f.next) || f.isAsked && !now.Before(f.known.quietUntil) {
		return true
	}
	if f.isPausing {
		return false
	}
	newest, err := f.newestChange(ctx)
	return err == nil && newest != f.covered
}

// newestChange returns the last change of any note. It reads a few rows, however many notes there are.
func (d *Device) newestChange(ctx context.Context) (notes.Position, error) {
	list, err := d.notes.Changes(ctx, notes.Owner(), notes.Position{}, notes.Position{}, 1)
	return list.Newest, err
}

func (f *follower) sync(ctx context.Context) {
	f.demand.setRunning(true)
	// From before the round, so that a change during it is not missed. What the round receives is a change too, so a short round follows.
	newest, _ := f.newestChange(ctx) // If the database fails, the round tells it.
	limited, cancel := context.WithTimeout(ctx, f.pace.Longest)
	defer cancel()
	result, err := f.Sync(limited)
	if result.fault != nil {
		f.logFault(result.fault)
	}
	if result.Conflicts > 0 { // Also after an error: they are there.
		f.log.Warn("sync has made conflict notes, because notes were changed in two places. `knoten search conflict` finds them, and the web pages compare them",
			"count", result.Conflicts)
	}
	f.next, f.isPausing = time.Now().Add(max(f.pace.Rest, result.RetryAfter)), result.RetryAfter > 0
	f.known.quietUntil = time.Time{}
	if f.isPausing && !errors.Is(err, ErrUnreachable) {
		f.known.quietUntil = f.next
	}
	switch {
	case ctx.Err() != nil:
	case err == nil:
		f.covered = newest
		if result.Again && result.bringsFilesForward() { // Without a new file, going on at once could have no end.
			f.next = time.Time{}
		}
		f.tellSuccess(result)
	case errors.Is(err, ErrRoundRunning), errors.Is(err, ErrNotConnected), errors.Is(err, ErrBadConnection):
		f.next = time.Time{} // Another program is at work. The next look tries again, or tells what is wrong with the connection.
		if f.isAsked && errors.Is(err, ErrRoundRunning) {
			f.demand.ask()
		}
	case limited.Err() != nil:
		f.become(Failed, nil, slog.LevelWarn, "a sync took too long and was stopped. The next one goes on from there", "limit", f.pace.Longest)
	case slices.ContainsFunc(final, func(reason error) bool { return errors.Is(err, reason) }):
		f.stop(err)
	default:
		f.become(Failed, err, slog.LevelWarn, "sync failed, and is tried again later", "error", err)
	}
}

func (f *follower) tellSuccess(result Result) {
	const waits = worksInPart + "wait and are tried again later. `knoten sync` lists them"
	waiting := len(result.Waiting) + result.MoreWaiting
	f.known.LastSuccess = time.Now()
	if result.filesLeft && strings.HasPrefix(f.told, worksInPart) { // It says enough until the last file had its turn.
		return
	}
	f.known.Waiting, f.known.MoreWaiting, f.known.NeedOwner = result.Waiting, result.MoreWaiting, result.NeedOwner
	state := Waits
	if result.NeedOwner > 0 {
		state = NeedsOwner
	}
	switch {
	case result.filesLeft && waiting > 0: // Without a count, which would change each time: not every file had its turn.
		f.become(state, nil, slog.LevelWarn, waits)
	case result.NeedOwner > 0:
		f.become(state, nil, slog.LevelWarn, worksInPart+"need the owner. `knoten sync` lists them", "count", result.NeedOwner)
	case waiting > 0:
		f.become(state, nil, slog.LevelWarn, waits, "count", waiting)
	default:
		f.become(Works, nil, slog.LevelInfo, "sync works")
	}
}

// become changes the state for Following and for the log.
func (f *follower) become(state State, reason error, level slog.Level, message string, attributes ...any) {
	f.known.State, f.known.Err, f.known.Message = state, reason, message
	f.tell(level, message, attributes...)
}

// tell writes a state to the log, unless it is there already.
func (f *follower) tell(level slog.Level, message string, attributes ...any) {
	state := fmt.Sprint(append([]any{message}, attributes...)...)
	if state == f.told {
		return
	}
	f.told = state
	f.log.Log(context.Background(), level, message, attributes...)
}
