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

// worksInPart starts the states in which notes or files wait.
const worksInPart = "sync works, but some notes or files "

// Follow syncs the database by itself until ctx is cancelled: at once, soon after a change of the notes, and at the latest after
// pace.Rest, or later if a round asks for more time. If files are left and new ones have moved, it goes on at the next look. It
// returns when nothing of it runs any more, so the database can then be closed.
//
// It sees when another program connects or disconnects the database. Without a connection it only looks for one, and after an error
// that no later round can mend it waits for another connection.
//
// The log gets a line when the state of the sync changes, and never anything about a note or the server.
func (d *Device) Follow(ctx context.Context, pace Pace, log *slog.Logger) {
	f := &follower{Device: d, pace: pace, log: log}
	for ctx.Err() == nil {
		f.lookSafely(ctx)
		select {
		case <-ctx.Done():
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
	isOver     bool       // No round can succeed with this connection.
	next       time.Time  // When a round is due, also without a change.
	isPausing  bool       // A change does not bring the next round forward.
	// covered is the newest change of this database when the last round that ended well began.
	covered notes.Position
	told    string // The state that the log has.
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
	f.tell(slog.LevelError, "sync has stopped until this database is connected again or knoten starts again", "error", reason)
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
}

func (f *follower) isDue(ctx context.Context) bool {
	if !time.Now().Before(f.next) {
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
	// From before the round, so that a change during it is not missed. What the round receives is a change too, so a short round follows.
	newest, _ := f.newestChange(ctx) // If the database fails, the round tells it.
	limited, cancel := context.WithTimeout(ctx, f.pace.Longest)
	defer cancel()
	result, err := f.Sync(limited)
	if result.fault != nil {
		f.logFault(result.fault)
	}
	f.next, f.isPausing = time.Now().Add(max(f.pace.Rest, result.RetryAfter)), result.RetryAfter > 0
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
	case limited.Err() != nil:
		f.tell(slog.LevelWarn, "a sync took too long and was stopped. The next one goes on from there", "limit", f.pace.Longest)
	case slices.ContainsFunc(final, func(reason error) bool { return errors.Is(err, reason) }):
		f.stop(err)
	default:
		f.tell(slog.LevelWarn, "sync failed, and is tried again later", "error", err)
	}
}

func (f *follower) tellSuccess(result Result) {
	const waits = worksInPart + "wait and are tried again later. `knoten sync` lists them"
	waiting := len(result.Waiting) + result.MoreWaiting
	switch {
	case result.filesLeft && strings.HasPrefix(f.told, worksInPart): // It says enough until the last file had its turn.
	case result.filesLeft && waiting > 0: // Without a count, which would change each time: not every file had its turn.
		f.tell(slog.LevelWarn, waits)
	case result.NeedOwner > 0:
		f.tell(slog.LevelWarn, worksInPart+"need the owner. `knoten sync` lists them", "count", result.NeedOwner)
	case waiting > 0:
		f.tell(slog.LevelWarn, waits, "count", waiting)
	default:
		f.tell(slog.LevelInfo, "sync works")
	}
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
