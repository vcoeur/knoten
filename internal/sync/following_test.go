package sync

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

func (d *device) known() Following {
	d.Helper()
	return d.Following(check(d.Connection())(d.T))
}

func (f *following) eventuallyIs(d *device, state State) Following {
	f.Helper()
	var known Following
	f.eventually("the state "+string(state), func() bool { known = d.known(); return known.State == state })
	return known
}

func TestFollowingTellsEachState(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	if known := a.known(); known.State != Starting || known.Message != "" {
		t.Errorf("before Follow it is %+v", known)
	}
	f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: time.Hour})
	works := f.eventuallyIs(a, Works)
	if works.Message != "sync works" || works.Err != nil || time.Since(works.LastSuccess) > time.Minute {
		t.Errorf("it works, and it is %+v", works)
	}
	f.eventually("a later sync that works", func() bool { return a.known().LastSuccess.After(works.LastSuccess) })

	a.refuseEveryNote("the note Tree breaks a rule")
	tree := createIn(t, a.book, "Tree", "An oak.")
	needs := f.eventuallyIs(a, NeedsOwner)
	if needs.NeedOwner != 1 || len(needs.Waiting) != 1 || needs.Waiting[0].NoteID != tree.ID || needs.LastSuccess.IsZero() {
		t.Errorf("a note is refused, and it is %+v", needs)
	}

	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, http.StatusServiceUnavailable, `{"error":"in_use","message":"busy"}`), nil
	}, nil)
	failed := f.eventuallyIs(a, Failed)
	var refused *ServerError
	if !errors.As(failed.Err, &refused) || failed.LastSuccess.IsZero() || len(failed.Waiting) != 1 {
		t.Errorf("the server refuses, and it is %+v", failed)
	}
	f.stop()

	a.line.calm()
	check(s.access.RemoveDevice(t.Context(), notes.Owner(), check(a.Connection())(t).DeviceID))(t)
	f = a.follow(onlyChanges)
	if stopped := f.eventuallyIs(a, Stopped); !errors.Is(stopped.Err, ErrDeviceRemoved) || !strings.Contains(stopped.Message, "has stopped") {
		t.Errorf("the device is removed, and it is %+v", stopped)
	}

	// The state of one connection says nothing about the next.
	other := check(a.Connection())(t)
	other.DeviceID = "ANOTHER"
	if known := a.Following(other); known.State != Starting || known.Err != nil {
		t.Errorf("another connection is %+v", known)
	}
}

func TestFollowingTellsOfAFileThatWaits(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "photo.jpg", strings.Repeat("x", 2000)))
	a.refuseLargeFiles()
	f := a.follow(onlyChanges)
	if waits := f.eventuallyIs(a, Waits); len(waits.Waiting) != 1 || waits.Waiting[0].FileHash == "" || waits.NeedOwner != 0 {
		t.Errorf("a file waits, and it is %+v", waits)
	}
}

// Many ask while rounds run, and a round that hangs keeps nobody waiting. `go test -race` looks at the handover.
func TestFollowingWaitsForNoRound(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	connection := check(a.Connection())(t)
	a.refuseEveryNote("no")
	createIn(t, a.book, "Tree", "An oak.")
	f := a.follow(Pace{Look: time.Millisecond, Rest: time.Millisecond, Longest: time.Hour})
	f.eventuallyIs(a, NeedsOwner)
	for range 2000 {
		if known := a.Following(connection); len(known.Waiting) != 1 || known.Waiting[0].Reason == "" {
			t.Fatalf("it is %+v", known)
		}
	}
	asked := a.block()
	<-asked
	begun := time.Now()
	if known := a.Following(connection); known.State != NeedsOwner || time.Since(begun) > 5*time.Second {
		t.Errorf("during a round it is %+v after %v", known, time.Since(begun))
	}
}

func TestSyncCountsConflictNotes(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	tree := createIn(t, a.book, "Tree", "A tree.")
	a.sync()
	b.sync()
	contradict := func(one, other string) {
		t.Helper()
		writeIn(t, a.book, tree.ID, one)
		a.sync()
		writeIn(t, b.book, tree.ID, other)
	}
	contradict("An oak.", "An elm.")
	if done := b.sync(); done.Conflicts != 1 {
		t.Errorf("the sync tells of %d conflict notes, want 1", done.Conflicts)
	}
	if done := b.sync(); done.Conflicts != 0 {
		t.Errorf("the next sync tells of %d", done.Conflicts)
	}
	if done := a.sync(); done.Conflicts != 0 { // It gets the conflict note, and makes none.
		t.Errorf("the other device tells of %d", done.Conflicts)
	}

	contradict("A beech.", "A birch.")
	f := b.follow(onlyChanges)
	f.eventuallyLogs("sync works")
	f.stop()
	f.requireLog(b.private("Tree", tree.ID, "birch"), "`knoten search conflict` finds them, and the web pages compare them\" count=1", "sync works")

	// What contradicts nothing makes no conflict note, also if both sides have changed the note.
	writeIn(t, a.book, tree.ID, "A lime.")
	a.sync()
	if done := b.sync(); done.NotesReceived == 0 || done.Conflicts != 0 {
		t.Errorf("an ordinary change gives %+v", done)
	}
	title := "Lime"
	changeIn(t, a.book, tree.ID, notes.Change{Title: &title})
	a.sync()
	writeIn(t, b.book, tree.ID, "A lime with leaves.")
	if done := b.sync(); done.NotesReceived != 1 || done.NotesSent != 1 || done.Conflicts != 0 {
		t.Errorf("a merge without a conflict gives %+v", done)
	}
	if merged := check(b.book.Get(t.Context(), notes.Owner(), tree.ID))(t); merged.Title != title || merged.Body != "A lime with leaves." {
		t.Errorf("the merged note is %+v", merged)
	}

	// A conflict note is there although the sync fails after it, so it counts.
	a.sync()
	contradict("A maple.", "A willow.")
	b.line.breakFrom(false, func(_ int, path string) bool { return path == "/api/v1/sync/push" })
	if done, err := b.Sync(t.Context()); !errors.Is(err, ErrUnreachable) || done.Conflicts != 1 {
		t.Errorf("a sync that fails after a conflict gives %+v, %v", done, err)
	}
	b.line.calm()
	b.sync()
	contradict("A pine.", "A fir.")
	b.line.breakFrom(false, func(_ int, path string) bool { return path == "/api/v1/sync/push" })
	f = b.follow(onlyChanges)
	f.eventuallyLogs("sync failed")
	f.stop()
	f.requireLog(b.private("Lime", tree.ID, "fir"), "the web pages compare them\" count=1", "sync failed")
}
