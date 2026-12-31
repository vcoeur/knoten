package sync

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// rarely is a pace at which only SyncNow starts a second round soon.
var rarely = Pace{Look: time.Hour, Rest: time.Hour, Longest: time.Hour}

const unavailable = `{"error":"in_use","message":"busy"}`

// rounds counts how many rounds have reached the server.
func (d *device) rounds() int { return d.line.count("GET /api/v1/sync") }

func (f *following) eventuallyRests(d *device) {
	f.Helper()
	f.eventually("no sync runs", func() bool { return !d.IsSyncing() })
}

func (d *device) refuseEverything(status int, header ...string) {
	d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, status, unavailable, header...), nil
	}, nil)
}

func TestSyncNowDoesNotWaitForTheNextLook(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	f := a.follow(rarely)
	first := f.eventuallyIs(a, Works)
	f.eventuallyRests(a)
	root := createIn(t, b.book, "Root", "Deep.")
	b.sync()
	time.Sleep(aWhile)
	if has(t, a.book, root.ID) {
		t.Fatal("a sync came by itself, so this proves nothing")
	}
	a.SyncNow()
	if !a.IsSyncing() && !has(t, a.book, root.ID) {
		t.Error("a sync was asked for, and nothing tells so")
	}
	f.eventuallyRests(a)
	if known := a.known(); !has(t, a.book, root.ID) || !known.LastSuccess.After(first.LastSuccess) {
		t.Errorf("after the sync it is %+v", known)
	}
}

func TestManyAskForASyncDuringOne(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	asked, goOn := make(chan struct{}), make(chan struct{})
	isFirst := sync.OnceFunc(func() { close(asked); <-goOn })
	a.line.set(func(int, *http.Request) (*http.Response, error) { isFirst(); return nil, nil }, nil)
	f := a.follow(rarely)
	<-asked
	if !a.IsSyncing() {
		t.Error("a sync runs, and nothing tells so")
	}
	before := a.rounds()
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			for range 20 {
				a.SyncNow()
			}
		})
	}
	group.Wait()
	if got := a.rounds(); got != before {
		t.Errorf("%d rounds run beside the first", got-before)
	}
	close(goOn)
	f.eventuallyRests(a)
	time.Sleep(aWhile)
	if got := a.rounds(); got != before+1 || a.IsSyncing() {
		t.Errorf("%d rounds followed, want 1", got-before)
	}
}

// The server has asked for the pause, or it keeps the device from asking a server in trouble again and again.
func TestSyncNowKeepsAPause(t *testing.T) {
	for name, header := range map[string][]string{"asked for": {"Retry-After", "3000"}, "after an error": nil} {
		t.Run(name, func(t *testing.T) {
			a := newSite(t).device("laptop")
			a.refuseEverything(http.StatusServiceUnavailable, header...)
			f := a.follow(rarely)
			f.eventuallyIs(a, Failed)
			f.eventuallyRests(a)
			a.SyncNow()
			if a.IsSyncing() {
				t.Error("a sync is said to begin during the pause")
			}
			time.Sleep(aWhile)
			if got := a.rounds(); got != 1 {
				t.Errorf("%d rounds, want 1", got)
			}
		})
	}
}

// What was asked for during a round that ends with a pause waits for the end of the pause, and is not told as running until then.
func TestAPauseAfterSyncWasAskedFor(t *testing.T) {
	a := newSite(t).device("laptop")
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		a.SyncNow()
		return answerWith(request, http.StatusServiceUnavailable, unavailable), nil
	}, nil)
	f := a.follow(rarely)
	f.eventuallyIs(a, Failed)
	f.eventuallyRests(a)
	time.Sleep(aWhile)
	if got := a.rounds(); got != 1 || a.IsSyncing() {
		t.Errorf("%d rounds, want 1", got)
	}
}

// Nobody asked for the pause after no answer came, and the owner knows best that the network is back.
func TestSyncNowTriesAnUnreachableServerAgain(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.line.breakFrom(false, func(int, string) bool { return true })
	f := a.follow(rarely)
	if failed := f.eventuallyIs(a, Failed); !errors.Is(failed.Err, ErrUnreachable) {
		t.Fatalf("it is %+v", failed)
	}
	f.eventuallyRests(a)
	a.line.calm()
	a.SyncNow()
	f.eventuallyIs(a, Works)
	if !has(t, s.notes, tree.ID) {
		t.Error("the note has not arrived")
	}
}

func TestSyncNowWithoutAUsableConnection(t *testing.T) {
	s := newSite(t)
	a := newDatabase(t, "laptop")
	f := a.follow(onlyChanges)
	a.SyncNow()
	if a.IsSyncing() {
		t.Error("a database without a connection is said to sync")
	}
	f.stop()
	check(a.Connect(t.Context(), s.pairingCode(), "laptop"))(t)
	check(s.access.RemoveDevice(t.Context(), notes.Owner(), check(a.Connection())(t).DeviceID))(t)
	f = a.follow(onlyChanges)
	f.eventuallyIs(a, Stopped)
	f.eventuallyRests(a)
	a.line.calm()
	a.SyncNow()
	time.Sleep(aWhile)
	if asked := a.line.all(); len(asked) > 0 || a.IsSyncing() {
		t.Errorf("a removed device asked %v", asked)
	}
}

// The round of another program can have begun before what the owner waits for.
func TestSyncNowBesideAnotherProgram(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	f := a.follow(onlyChanges)
	f.eventuallyIs(a, Works)
	f.eventuallyRests(a)
	var release func()
	err := untilFree(func() (err error) { release, err = a.anotherProgram().lock(); return err })
	if err != nil {
		t.Fatal(err)
	}
	root := createIn(t, b.book, "Root", "Deep.")
	b.sync()
	a.SyncNow()
	for range 20 {
		if !a.IsSyncing() {
			t.Fatal("what was asked for is forgotten")
		}
		time.Sleep(aWhile / 20)
	}
	release()
	f.eventuallyRests(a)
	if !has(t, a.book, root.ID) {
		t.Error("nothing came after the other program had ended")
	}
	f.stop()
	if log := f.log(); strings.Count(log, "\n") != 1 {
		t.Errorf("the log is\n%s", log)
	}
}
