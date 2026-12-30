package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// Follow looks often in these tests, and only a change or the connection starts a round.
var onlyChanges = Pace{Look: 10 * time.Millisecond, Rest: time.Hour, Longest: time.Hour}

// aWhile is enough for many looks of Follow, to see that nothing happens.
const aWhile = 200 * time.Millisecond

// following is a Follow that runs in a goroutine, with what it wrote to its log.
type following struct {
	*testing.T
	mutex sync.Mutex
	text  bytes.Buffer
	stop  func() // Stops it and waits for its end.
}

func (f *following) Write(line []byte) (int, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.text.Write(line)
}

func (f *following) log() string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.text.String()
}

func (d *device) follow(pace Pace) *following {
	d.Helper()
	f := &following{T: d.T}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		d.Follow(ctx, pace, slog.New(slog.NewTextHandler(f, nil)))
	}()
	f.stop = sync.OnceFunc(func() {
		cancel()
		select {
		case <-ended:
		case <-time.After(30 * time.Second):
			d.Error("Follow does not end")
		}
	})
	d.Cleanup(f.stop)
	return f
}

// eventually waits until something is so, which can take long on a busy computer.
func (f *following) eventually(what string, isSo func() bool) {
	f.Helper()
	for end := time.Now().Add(30 * time.Second); !isSo(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			f.Fatalf("%s: this did not happen. The log is\n%s", what, f.log())
		}
	}
}

func (f *following) eventuallyLogs(part string) {
	f.Helper()
	f.eventually("the log has "+part, func() bool { return strings.Contains(f.log(), part) })
}

// requireLog requires these states in this order, one line for each, and nothing private.
func (f *following) requireLog(private []string, states ...string) {
	f.Helper()
	log := f.log()
	lines := strings.Split(strings.TrimSuffix(log, "\n"), "\n")
	if log == "" {
		lines = nil
	}
	if len(lines) != len(states) {
		f.Errorf("the log has %d lines, want %d:\n%s", len(lines), len(states), log)
		return
	}
	for position, state := range states {
		if !strings.Contains(lines[position], state) {
			f.Errorf("line %d of the log is without %q: %s", position+1, state, lines[position])
		}
	}
	requireNothingPrivate(f.T, errors.New(log), private...)
}

// private returns what no log may have of a device.
func (d *device) private(more ...string) []string {
	d.Helper()
	connection := check(d.Connection())(d.T)
	return append(more, string(connection.token), connection.DeviceID, connection.ServerID, connection.Name)
}

func has(t *testing.T, book *notes.Notebook, id string) bool {
	t.Helper()
	_, err := book.Get(t.Context(), notes.Owner(), id)
	if err != nil && !errors.Is(err, notes.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

// anotherProgram returns the same database as a second program has it.
func (d *device) anotherProgram() *Device {
	d.Helper()
	return check(New(Options{Store: d.database, Notes: d.book, Database: d.path}))(d.T)
}

// untilFree repeats a call while a round of Follow holds the lock.
func untilFree(call func() error) error {
	for {
		if err := call(); !errors.Is(err, ErrRoundRunning) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFollowSyncsByItself(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	tree := createIn(t, a.book, "Tree", "An oak.")
	f := a.follow(onlyChanges)
	f.eventually("the first round", func() bool { return has(t, s.notes, tree.ID) })
	leaf := createIn(t, a.book, "Leaf", "Green.")
	f.eventually("a round after a change", func() bool { return has(t, s.notes, leaf.ID) })

	// Without a change, nothing is asked any more.
	asked := func() int { return len(a.line.all()) }
	f.eventually("rest", func() bool { before := asked(); time.Sleep(aWhile); return asked() == before })
	f.stop()
	f.requireLog(a.private("Tree", "Leaf", tree.ID, leaf.ID), "sync works")

	// What changed on the server comes without a change here.
	f = a.follow(Pace{Look: 10 * time.Millisecond, Rest: 50 * time.Millisecond, Longest: time.Hour})
	f.eventuallyLogs("sync works")
	root := createIn(t, b.book, "Root", "Deep.")
	b.sync()
	f.eventually("a round after the usual time", func() bool { return has(t, a.book, root.ID) })
	f.stop()
	s.requireSame(a, b)
}

func TestFollowSeesWhatAnotherProgramConnects(t *testing.T) {
	first, second := newSite(t), newSite(t)
	a := newDatabase(t, "laptop")
	other := a.anotherProgram()
	tree := createIn(t, a.book, "Tree", "An oak.")
	f := a.follow(onlyChanges)
	time.Sleep(aWhile)
	f.requireLog(nil)

	check(other.Connect(t.Context(), first.pairingCode(), "laptop"))(t)
	private := a.private("Tree", tree.ID)
	f.eventually("a round with the first server", func() bool { return has(t, first.notes, tree.ID) })
	f.eventuallyLogs("sync works")

	if err := untilFree(func() error { _, err := other.Disconnect(); return err }); err != nil {
		t.Fatal(err)
	}
	f.eventuallyLogs("not connected any more")
	a.line.calm()
	leaf := createIn(t, a.book, "Leaf", "Green.")
	time.Sleep(aWhile)
	if asked := a.line.all(); len(asked) > 0 {
		t.Errorf("a database without a connection asked %v", asked)
	}

	check(other.Connect(t.Context(), second.pairingCode(), "laptop"))(t)
	private = append(private, a.private("Leaf", leaf.ID)...)
	f.eventually("a round with the second server", func() bool { return has(t, second.notes, tree.ID) && has(t, second.notes, leaf.ID) })
	f.eventually("the second state", func() bool { return strings.Count(f.log(), "sync works") == 2 })
	f.stop()
	if has(t, first.notes, leaf.ID) {
		t.Error("the first server got a note after the end of the connection")
	}
	f.requireLog(private, "sync works", "not connected any more", "sync works")
}

// After these errors no later round can succeed, and each one would count as a wrong secret on the server.
func TestFollowStopsForGood(t *testing.T) {
	s := newSite(t)
	answerGreeting := func(answer string) func(*device) {
		return func(a *device) {
			a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
				return answerWith(request, http.StatusOK, answer), nil
			}, nil)
		}
	}
	for name, test := range map[string]struct {
		trouble func(*device)
		want    error
	}{
		"removed": {func(a *device) {
			check(s.access.RemoveDevice(t.Context(), notes.Owner(), check(a.Connection())(t).DeviceID))(t)
		}, ErrDeviceRemoved},
		"another server":   {answerGreeting(`{"protocol":1,"server_id":"ANOTHER","device":"laptop","time":"2026-01-01T00:00:00.000Z"}`), ErrOtherServer},
		"another protocol": {answerGreeting(`{"protocol":99,"server_id":"ANOTHER","device":"laptop","time":"2026-01-01T00:00:00.000Z"}`), ErrOtherProtocol},
		"the same database": {func(a *device) {
			identity := check(a.identity(t.Context()))(t)
			text := strings.ReplaceAll(string(check(os.ReadFile(a.ConnectionPath()))(t)), check(a.Connection())(t).ServerID, identity)
			if err := os.WriteFile(a.ConnectionPath(), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			answerGreeting(`{"protocol":1,"server_id":"` + identity + `","device":"laptop","time":"2026-01-01T00:00:00.000Z"}`)(a)
		}, ErrSameDatabase},
	} {
		t.Run(name, func(t *testing.T) {
			a := newDatabase(t, "laptop "+name)
			check(a.Connect(t.Context(), s.pairingCode(), a.name))(t)
			a.line.calm()
			test.trouble(a)
			private := a.private("Tree")

			// By hand, because the pause after an error is too long to wait for its end.
			looks := &follower{Device: a.anotherProgram(), pace: onlyChanges, log: slog.New(slog.DiscardHandler)}
			looks.client = a.client
			looks.look(t.Context())
			looks.next, looks.isPausing = time.Time{}, false
			looks.look(t.Context())
			if asked := a.line.all(); len(asked) != 1 {
				t.Errorf("after the pause it asked %v", asked)
			}

			f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: time.Hour})
			f.eventuallyLogs(test.want.Error())
			tree := createIn(t, a.book, "Tree", "An oak.")
			time.Sleep(aWhile)
			if asked := a.line.all(); len(asked) != 2 {
				t.Errorf("after the end it asked %v", asked)
			}
			f.requireLog(append(private, tree.ID), "level=ERROR")

			// Another connection starts it again, also if no look saw the time between the two.
			next := newDatabase(t, "next "+name)
			check(next.Connect(t.Context(), s.pairingCode(), next.name))(t)
			a.line.calm()
			if err := os.Rename(next.ConnectionPath(), a.ConnectionPath()); err != nil {
				t.Fatal(err)
			}
			f.eventually("a round with the new connection", func() bool { return has(t, s.notes, tree.ID) })
		})
	}
}

func TestFollowWaitsAsLongAsTheServerAsks(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, http.StatusServiceUnavailable, `{"error":"in_use","message":"the note Tree is in use"}`, "Retry-After", "3000"), nil
	}, nil)
	f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: time.Hour})
	f.eventuallyLogs("tried again later")
	tree := createIn(t, a.book, "Tree", "An oak.") // A change does not make the pause shorter.
	time.Sleep(aWhile)
	if asked := a.line.all(); len(asked) != 1 {
		t.Errorf("during the pause it asked %v", asked)
	}
	f.requireLog(a.private("Tree", tree.ID), "level=WARN")
}

// A state is logged once, however many rounds have it, and again when it comes back.
func TestFollowLogsEachStateOnce(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	other := a.anotherProgram()
	f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: time.Hour})
	f.eventuallyLogs("sync works")
	tree := createIn(t, a.book, "Tree", "An oak.")
	f.eventually("the note is sent", func() bool { return has(t, s.notes, tree.ID) })

	a.refuseEveryNote("the note Tree breaks a rule")
	writeIn(t, a.book, tree.ID, "A beech.")
	f.eventuallyLogs("need the owner")
	private := []string{"Tree", tree.ID, "breaks a rule", a.token()} // The path of the connection has the name of this device.
	time.Sleep(aWhile)
	states := []string{"sync works", "count=1"}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(a.ConnectionPath(), 0o640); err != nil {
			t.Fatal(err)
		}
		f.eventuallyLogs("waits for a usable connection")
		time.Sleep(aWhile)
		if err := os.Chmod(a.ConnectionPath(), 0o600); err != nil {
			t.Fatal(err)
		}
		states = append(states, "waits for a usable connection", "count=1")
		f.eventually("the state from before", func() bool { return strings.Count(f.log(), "count=1") == 2 })
	}
	f.requireLog(private, states...)
	if status := check(other.Status(t.Context()))(t); len(status.Problems) != 1 {
		t.Errorf("the status beside it is %+v", status)
	}
}

func TestFollowBesideAnotherRound(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	release := check(a.anotherProgram().lock())(t)
	f := a.follow(onlyChanges)
	time.Sleep(aWhile)
	f.requireLog(nil)
	release()
	f.eventually("a round after the other one", func() bool { return has(t, s.notes, tree.ID) })

	// The same without any change, which would bring the next round by itself.
	b := s.device("phone")
	release = check(b.anotherProgram().lock())(t)
	f = b.follow(onlyChanges)
	time.Sleep(aWhile)
	release()
	f.eventually("a round of a database without notes", func() bool { return has(t, b.book, tree.ID) })
}

// A change that comes too late for a running round has a round of its own soon after.
func TestFollowSeesAChangeDuringARound(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	// Only the last request of the round asks about a file that nobody has.
	createIn(t, a.book, "Tree", "See [gone](attachment:"+hashOf("gone")+").")
	var leaf notes.Note
	addLeaf := sync.OnceFunc(func() { leaf = createIn(t, a.book, "Leaf", "Green.") })
	a.line.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
		if request.URL.Path == "/api/v1/sync/files/missing" {
			addLeaf()
		}
		return answer, nil
	})
	f := a.follow(onlyChanges)
	f.eventuallyLogs("sync works")
	f.eventually("a round for the change", func() bool { return has(t, s.notes, leaf.ID) })
}

// Notes go across at the usual pace while a file waits, and the log says that one does.
func TestFollowGoesOnWhileAFileWaits(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	var ahead atomic.Int64 // How far the clock of the device is put forward.
	a.now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	photo := strings.Repeat("x", 2000)
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "photo.jpg", photo))
	a.refuseLargeFiles()
	f := a.follow(onlyChanges)
	const waits = "wait and are tried again later"
	f.eventuallyLogs(waits)
	for _, title := range []string{"Leaf", "Root"} {
		note := createIn(t, a.book, title, "Green.")
		f.eventually("a round after a change", func() bool { return has(t, s.notes, note.ID) })
	}
	if tried := a.line.count(filePath); tried != 1 {
		t.Errorf("the file was tried %d times", tried)
	}
	a.line.calm()
	ahead.Store(int64(firstPause))
	createIn(t, a.book, "Bark", "Brown.")
	f.eventually("the file arrives", func() bool { return contentIn(t, s.notes, hashOf(photo)) == photo })
	f.eventuallyLogs(`msg="sync works"`)
	f.stop()
	f.requireLog(a.private("Tree", "Leaf", hashOf(photo), "413"), waits, `msg="sync works"`)
	if !strings.Contains(f.log(), "count=1\n") {
		t.Errorf("the log has no count: %s", f.log())
	}
}

// The count in the log has everything that waits, also what the list leaves out and what was not tried, so it is the same in each round.
func TestFollowCountsAllThatWaits(t *testing.T) {
	const files = mostListed + 3
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	var links strings.Builder
	for number := range files {
		links.WriteString(attachIn(t, a.book, "leaf.txt", fmt.Sprintf("Green %d", number)) + " ")
	}
	createIn(t, a.book, "Tree", links.String())
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/sync/files" {
			return nil, nil
		}
		return answerWith(request, http.StatusInsufficientStorage, `{"error":"disk_full","message":"too little space"}`), nil
	}, nil)
	require := func(d *device, part string) {
		t.Helper()
		log := &following{T: t}
		looks := &follower{Device: d.Device, pace: onlyChanges, log: slog.New(slog.NewTextHandler(log, nil))}
		for range 5 {
			looks.next = time.Time{}
			looks.look(t.Context())
			d.goForward(firstPause)
		}
		log.requireLog(nil, fmt.Sprintf("%s. `knoten sync` lists them\" count=%d", part, files))
	}
	require(a, "wait and are tried again later")
	if sent := a.line.count(filePath); sent > 5 { // The first refusal stops the others of its round.
		t.Errorf("%d files were sent to a full disk", sent)
	}
	a.line.calm()
	a.goForward(longestPause)
	a.sync()
	b.freeSpace = math.MaxUint64
	require(b, "need the owner")
}

// block makes every request wait until it is stopped.
func (d *device) block() (isAsked <-chan struct{}) {
	asked := make(chan struct{})
	isFirst := sync.OnceFunc(func() { close(asked) })
	d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		isFirst()
		<-request.Context().Done()
		return nil, request.Context().Err()
	}, nil)
	return asked
}

func TestFollowEndsWithARunningRound(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	asked := a.block()
	f := a.follow(onlyChanges)
	<-asked
	f.stop()
	f.requireLog(nil)
	a.line.calm()
	a.sync() // Nothing holds the lock any more.
}

func TestFollowLimitsARound(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.block()
	f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: 2 * time.Second})
	f.eventuallyLogs("took too long")
	a.line.calm()
	f.eventually("the next round", func() bool { return has(t, s.notes, tree.ID) })
	f.eventuallyLogs("sync works")
	f.stop()
	f.requireLog(a.private("Tree", tree.ID), "took too long", "sync works")
}

// The server for the visitors runs in the same program, so a fault in sync must not end it.
func TestFollowSurvivesAFault(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	a.line.set(func(int, *http.Request) (*http.Response, error) { panic("a part of the note Tree") }, nil)
	f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: time.Hour})
	f.eventuallyLogs("has stopped")
	time.Sleep(aWhile)
	if asked := a.line.all(); len(asked) != 1 {
		t.Errorf("after the fault it asked %v", asked)
	}
	f.requireLog(a.private("Tree"), "stack=", "level=ERROR")
	a.line.calm()
	if _, err := a.anotherProgram().Round(t.Context()); err != nil {
		t.Errorf("a round after the fault: %v", err)
	}
}

// Go does not count the lock of a file as an order between goroutines, so `go test -race` finds a race here without the other lock.
// The rounds end at once: after more work, the race detector has forgotten what the round before did.
func TestTwoGoroutinesUseOneDevice(t *testing.T) {
	a := newSite(t).device("laptop")
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, http.StatusInternalServerError, ""), nil
	}, nil)
	const each = 10
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			for range each {
				if err := untilFree(func() error { _, err := a.Round(t.Context()); return err }); !errors.As(err, new(*ServerError)) {
					t.Error(err)
				}
			}
		})
	}
	group.Wait()
	if a.troubles != 2*each {
		t.Errorf("the device counts %d rounds that failed, want %d", a.troubles, 2*each)
	}
}
