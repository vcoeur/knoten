package sync

import (
	"cmp"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

const greetingPath = "GET /api/v1/sync"

// onFile calls before for each file that is sent or fetched, with its number from 1. The line does the rest as it did.
func (d *device) onFile(before func(number int, request *http.Request) (*http.Response, error)) {
	files, others := 0, d.line.before
	d.line.set(func(number int, request *http.Request) (*http.Response, error) {
		if strings.HasPrefix(request.URL.Path, "/api/v1/sync/files") && request.URL.Path != "/api/v1/sync/files/missing" {
			files++
			return before(files, request)
		}
		if others != nil {
			return others(number, request)
		}
		return nil, nil
	}, nil)
}

// onSlowFile is onFile on a line on which each file takes all the time that a round has for files.
func (d *device) onSlowFile(before func(number int, request *http.Request) (*http.Response, error)) {
	var ahead atomic.Int64
	clock := d.now
	d.now = func() time.Time { return clock().Add(time.Duration(ahead.Load())) }
	d.onFile(func(number int, request *http.Request) (*http.Response, error) {
		ahead.Add(int64(d.fileTime))
		return before(number, request)
	})
}

func passes(int, *http.Request) (*http.Response, error) { return nil, nil }

// createWithFiles makes a note with some small files, and returns their contents in the order of their hashes, in which they are tried.
func (d *device) createWithFiles(title string, count int) (contents []string) {
	d.Helper()
	links := ""
	for number := range count {
		content := fmt.Sprintf("%s %d", title, number)
		contents, links = append(contents, content), links+attachIn(d.T, d.book, "leaf.txt", content)+" "
	}
	createIn(d.T, d.book, title, links)
	slices.SortFunc(contents, func(one, other string) int { return cmp.Compare(hashOf(one), hashOf(other)) })
	return contents
}

// joined is a body whose start was read before.
type joined struct {
	io.Reader
	io.Closer
}

// isAbout tells whether a request sends or fetches the file with this content.
func isAbout(request *http.Request, content string) bool {
	if request.Method == http.MethodGet {
		return strings.HasSuffix(request.URL.Path, hashOf(content))
	}
	start := make([]byte, 200) // Of the line that describes the file.
	length, _ := request.Body.Read(start)
	request.Body = &joined{io.MultiReader(strings.NewReader(string(start[:length])), request.Body), request.Body}
	return strings.Contains(string(start[:length]), hashOf(content))
}

// inBothDirections runs a test with a device that sends files and with one that fetches them. moved says how many went that way.
func inBothDirections(t *testing.T, files int, test func(s *site, d *device, contents []string, moved func(Result) int)) {
	t.Run("sending", func(t *testing.T) {
		s := newSite(t)
		a := s.device("laptop")
		test(s, a, a.createWithFiles("Leaf", files), func(result Result) int { return result.FilesSent })
	})
	t.Run("fetching", func(t *testing.T) {
		s := newSite(t)
		a, b := s.device("laptop"), s.device("phone")
		contents := a.createWithFiles("Leaf", files)
		a.sync()
		test(s, b, contents, func(result Result) int { return result.FilesReceived })
	})
}

// Agents can read a note on the server until the server knows that it is hidden, so that must not wait for many files.
func TestAHiddenNoteWaitsForOneFileOnly(t *testing.T) {
	inBothDirections(t, 4, func(s *site, d *device, _ []string, moved func(Result) int) {
		tree := createIn(d.T, s.notes, "Tree", "An oak.")
		d.onFile(func(number int, request *http.Request) (*http.Response, error) {
			return answerWith(request, http.StatusRequestEntityTooLarge, ""), nil
		})
		check(d.Round(d.Context()))(d.T) // Now the device has the note, and no file has moved.
		d.line.calm()
		d.goForward(longestPause)

		d.onSlowFile(func(number int, _ *http.Request) (*http.Response, error) {
			if number == 1 {
				hideIn(d.T, d.book, tree.ID)
			} else if note := check(s.notes.Get(d.Context(), notes.Owner(), tree.ID))(d.T); !note.Hidden {
				d.Errorf("when file %d begins, agents can still read the note on the server", number)
			}
			return nil, nil
		})
		if result := d.sync(); moved(result) != 4 || result.NotesSent != 1 {
			d.Errorf("the sync did %+v", result)
		}
		s.requireSame(d)
	})
}

// Sync goes on for as long as it moves files, however many rounds that takes.
func TestOneSyncMovesMoreFilesThanItsRoundsHaveTimeFor(t *testing.T) {
	const files = 2*mostRounds + 2
	inBothDirections(t, files, func(s *site, d *device, _ []string, moved func(Result) int) {
		d.onSlowFile(passes)
		result := d.sync()
		if rounds := d.line.count(greetingPath); moved(result) != files || result.NotesSent+result.NotesReceived != 1 || rounds != files {
			d.Errorf("in %d rounds, the sync did %+v", rounds, result)
		}
		s.requireSame(d)
		d.requireQuiet()
	})
}

// A round has time for files in each direction, so sending many does not keep others from coming.
func TestSendingAndFetchingHaveTheirOwnTime(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	a.createWithFiles("Leaf", 2)
	b.createWithFiles("Bark", 2)
	a.sync()
	b.onSlowFile(passes)
	if result := check(b.Round(t.Context()))(t); result.FilesSent != 1 || result.FilesReceived != 1 || result.NotesSent != 1 || !result.Again {
		t.Errorf("the round did %+v", result)
	}
	b.sync()
	a.sync()
	s.requireSame(a, b)
}

// makeServerLack lets the server take files, and say each time that it lacks all of them.
func (d *device) makeServerLack(contents []string) {
	missing := exchange.SyncMissing{MaxSize: 1000}
	for _, content := range contents {
		missing.Data = append(missing.Data, hashOf(content))
	}
	d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v1/sync/files/missing" {
			return answerWith(request, http.StatusOK, inJSON(missing)), nil
		}
		return nil, nil
	}, nil)
}

// A server can take a file and say again that it lacks it. That brings nothing forward, and each file has a pause, so the sync ends.
func TestAServerThatAlwaysLacksTheSameFiles(t *testing.T) {
	a := newSite(t).device("laptop")
	a.makeServerLack(a.createWithFiles("Leaf", 3))
	a.onSlowFile(func(number int, _ *http.Request) (*http.Response, error) {
		if number > 3*mostRounds {
			t.Fatal("the sync has no end")
		}
		return nil, nil
	})
	// The first pause of each file is over when the others had their turn, and the second one is not.
	if result, err := a.Sync(t.Context()); err != nil || result.Again || result.FilesSent != 6 || len(result.Waiting) != 3 || result.NeedOwner != 0 {
		t.Errorf("the sync did %+v, %v", result, err)
	}
}

// What must be tried later, with longer and longer pauses, concerns notes. Files that still have to come do not wait for it.
func TestFilesGoOnWhileANoteWaitsForLater(t *testing.T) {
	const files = 3
	for kind, wantError := range map[string]bool{"waiting_full": false, exchange.KindDiskFull: true} {
		s := newSite(t)
		a, b := s.device("laptop"), s.device("phone")
		a.createWithFiles("Leaf", files)
		a.sync()
		createIn(t, b.book, "Tree", "An oak.")
		b.refuseEveryNoteAs(kind, "there is no room")
		if wantError {
			b.line.set(func(_ int, request *http.Request) (*http.Response, error) {
				if request.URL.Path == "/api/v1/sync/push" {
					return answerWith(request, http.StatusInsufficientStorage, `{"error":"disk_full","message":"there is no room"}`), nil
				}
				return nil, nil
			}, nil)
		}
		b.onSlowFile(passes)
		result, err := b.Sync(t.Context())
		if isKind(err, kind) != wantError || (err != nil) != wantError || result.FilesReceived != files || result.NotesSent != 0 ||
			result.RetryAfter != firstPause || result.Again {
			t.Errorf("%s: the sync did %+v, %v", kind, result, err)
		}
		b.line.calm()
		b.sync()
		s.requireSame(b)
	}
}

// handFollow is a Follow without its goroutine and its waiting: the clock of the device goes forward instead.
type handFollow struct {
	*follower
	device *device
	log    *following
	atOnce int // After how many syncs it went on without a pause.
}

func (d *device) followByHand() *handFollow {
	log := &following{T: d.T}
	return &handFollow{&follower{Device: d.Device, pace: UsualPace, log: slog.New(slog.NewTextHandler(log, nil))}, d, log, 0}
}

// syncs runs some syncs, each when it is due.
func (h *handFollow) syncs(count int) {
	h.device.Helper()
	for range count {
		h.next = time.Time{}
		h.look(h.device.Context())
		if h.next.IsZero() {
			h.atOnce++
		} else {
			h.device.goForward(h.pace.Rest)
		}
	}
}

// A server can say that it has a file and not give it, or take a file and lack it again. Each file still has its turn, the loop comes to
// rest, and the log says how many wait.
func TestFollowWithAServerThatIsWrongAboutFiles(t *testing.T) {
	const files = 2*mostRounds + 2
	inBothDirections(t, files, func(s *site, d *device, contents []string, _ func(Result) int) {
		isSending := d.name == "laptop"
		if isSending {
			d.makeServerLack(contents)
		}
		tries, tried := 0, map[string]bool{}
		d.onSlowFile(func(_ int, request *http.Request) (*http.Response, error) {
			tries++
			tried[contents[slices.IndexFunc(contents, func(content string) bool { return isAbout(request, content) })]] = true
			if isSending {
				return nil, nil
			}
			return answerWith(request, http.StatusNotFound, `{"error":"content_missing","message":"its content is not here"}`), nil
		})
		follows := d.followByHand()
		follows.syncs(4)
		if len(tried) != files {
			d.Errorf("after 4 syncs, %d of %d files had their turn", len(tried), files)
		}
		follows.syncs(56)
		before := tries
		follows.syncs(60) // An hour, which is the longest pause of a file.
		if tries-before > files {
			d.Errorf("in the second hour, files were tried %d times", tries-before)
		}
		if follows.atOnce != 0 { // The second round knows already that the server lacks what it took, so new files are no reason to go on.
			d.Errorf("the loop went on at once after %d syncs", follows.atOnce)
		}
		follows.log.requireLog(d.private("Leaf", hashOf(contents[0])), "wait and are tried again later", fmt.Sprintf("count=%d", files))

		d.line.calm()
		d.goForward(longestPause)
		follows.syncs(2)
		if log := follows.log.log(); !strings.HasSuffix(log, "msg=\"sync works\"\n") {
			d.Errorf("once the server is right again, the log is\n%s", log)
		}
		s.requireSame(d)
	})
}

// The end of a pause changes nothing in the log if the server says the same again.
func TestFilesThatTheServerDoesNotGiveAreOneState(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	a.createWithFiles("Leaf", 3)
	a.sync()
	b.onFile(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, http.StatusNotFound, `{"error":"not_found","message":"there is no such file"}`), nil
	})
	follows := b.followByHand()
	follows.syncs(20)
	follows.log.requireLog(nil, `msg="sync works"`, "count=3") // The first time, the server can have lost them since it was asked.
}

// A server that takes every file and keeps none is noticed at the next sync, and gets each file less and less often. A file that was only
// taken has not arrived: otherwise the device would not ask about it for a day, and the log would say that all is well.
func TestAServerThatKeepsNoFile(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	a.makeServerLack(a.createWithFiles("Leaf", 2))
	follows := a.followByHand()
	follows.syncs(2)
	follows.log.requireLog(nil, `msg="sync works"`, "count=2")
	sent := a.line.count(filePath)
	if sent != 4 {
		t.Errorf("in the first minute, %d files were sent", sent)
	}
	var sentAfter []int
	for minute := range 128 {
		follows.syncs(1)
		if now := a.line.count(filePath); now != sent {
			sentAfter, sent = append(sentAfter, minute+2), now
		}
	}
	if want := []int{3, 7, 15, 31, 63, 123}; !slices.Equal(sentAfter, want) {
		t.Errorf("the files were sent again after %v minutes, want %v", sentAfter, want)
	}
	follows.log.requireLog(nil, `msg="sync works"`, "count=2")
	result := check(a.Round(t.Context()))(t)
	if len(result.Waiting) != 2 || result.NeedOwner != 0 || !strings.Contains(result.Waiting[0].Reason, "then said that it lacks it") {
		t.Errorf("a round did %+v", result)
	}

	a.line.calm()
	a.goForward(longestPause)
	follows.syncs(2)
	follows.log.requireLog(nil, `msg="sync works"`, "count=2", `msg="sync works"`)
	s.requireSame(a)
}

// The owner learns of such a server before all files were sent to it, which can take hours.
func TestAServerThatKeepsNoneOfManyFiles(t *testing.T) {
	const files, soon = 60, 5 * time.Minute
	a := newSite(t).device("laptop")
	a.makeServerLack(a.createWithFiles("Leaf", files))
	a.onSlowFile(passes)
	began, follows := a.now(), a.followByHand()
	follows.syncs(1)
	if took := a.now().Sub(began); took > soon {
		t.Errorf("the first sync took %v", took)
	}
	follows.log.requireLog(nil, "wait and are tried again later")
}

// The memory of a file lasts for a day. A sync that takes longer still has an end, because no file becomes new again while it runs.
func TestASyncOfMoreThanADayHasAnEnd(t *testing.T) {
	const files = 30 // Each takes an hour.
	for name, keepsFor := range map[string]time.Duration{"the server keeps nothing": 0, "the server keeps each file for a day": 25 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			a := newSite(t).device("laptop")
			a.fileTime = time.Hour
			contents := a.createWithFiles("Leaf", files)
			takenAt := map[string]time.Time{}
			a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
				if request.URL.Path != "/api/v1/sync/files/missing" {
					return nil, nil
				}
				missing := exchange.SyncMissing{Data: []string{}, MaxSize: 1000}
				for _, content := range contents {
					if taken, isTaken := takenAt[content]; !isTaken || a.now().Sub(taken) >= keepsFor {
						missing.Data = append(missing.Data, hashOf(content))
					}
				}
				return answerWith(request, http.StatusOK, inJSON(missing)), nil
			}, nil)
			a.onSlowFile(func(number int, request *http.Request) (*http.Response, error) {
				if number > files+mostRounds {
					t.Fatal("the sync has no end")
				}
				takenAt[contents[slices.IndexFunc(contents, func(content string) bool { return isAbout(request, content) })]] = a.now()
				return nil, nil
			})
			if result, err := a.Sync(t.Context()); err != nil || !result.Again || result.newFiles > files {
				t.Errorf("the sync did %+v, %v", result, err)
			}
		})
	}
}

// With a server that works, a sync goes on for as long as it takes, and moves each file once.
func TestASyncOfMoreThanADayIsNotCutShort(t *testing.T) {
	const files = 30 // Each takes an hour.
	inBothDirections(t, files, func(s *site, d *device, _ []string, moved func(Result) int) {
		d.fileTime = time.Hour
		d.onSlowFile(passes)
		result := d.sync()
		if tried := d.line.count(filePath) + d.countFetched(); moved(result) != files || tried != files {
			d.Errorf("files were tried %d times, and the sync did %+v", tried, result)
		}
		s.requireSame(d)
		d.requireQuiet()
	})
}

// liesAboutFiles makes the server take files and then say that it lacks some of them: others each time with isVaried, or all. With
// comparesAll, it also asks to compare everything in every second round, after the files.
func (d *device) liesAboutFiles(contents []string, isVaried, comparesAll bool) {
	d.refuseEveryNoteAs("changed_meanwhile", "changed all the time") // So each round has something to send after the files.
	others, questions, pushes := d.line.before, 0, 0
	d.line.set(func(number int, request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/api/v1/sync/files/missing":
			lacking := contents
			if half := len(contents) / 2; isVaried {
				questions++
				lacking = contents[questions%2*half:][:half]
			}
			missing := exchange.SyncMissing{MaxSize: 1000}
			for _, content := range lacking {
				missing.Data = append(missing.Data, hashOf(content))
			}
			return answerWith(request, http.StatusOK, inJSON(missing)), nil
		case "/api/v1/sync/push":
			if pushes++; comparesAll && pushes%2 == 1 {
				return answerWith(request, http.StatusConflict, `{"error":"unknown_position","message":"the changes are not known"}`), nil
			}
		}
		return others(number, request)
	}, nil)
}

// However a server lies about its files, one sync has an end, and the loop comes to rest.
func TestAServerThatLiesAboutFilesGivesNoEndlessWork(t *testing.T) {
	const files, mostSent = 4, 100
	for _, lies := range []struct{ isVaried, comparesAll bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("%+v", lies), func(t *testing.T) {
			a := newSite(t).device("laptop")
			a.liesAboutFiles(a.createWithFiles("Leaf", files), lies.isVaried, lies.comparesAll)
			sent := 0
			a.onSlowFile(func(int, *http.Request) (*http.Response, error) {
				if sent++; sent > mostSent {
					t.Fatalf("%d files were sent without a rest", sent)
				}
				return nil, nil
			})
			follows := a.followByHand()
			for range 20 {
				sent = 0
				follows.syncs(1)
			}
			if follows.atOnce > 1 { // Only while it takes files for the first time, they seem to come across.
				t.Errorf("the loop went on at once after %d of 20 syncs", follows.atOnce)
			}
		})
	}
}

// A server can remove a file that no note needs any more. If a note needs it again on the same day, it goes at once, and nothing says that
// it waits.
func TestAFileThatIsNeededAgain(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	follows := a.followByHand()
	note := createIn(t, a.book, "Tree", attachIn(t, a.book, "bark.txt", "Brown"))
	follows.syncs(1)
	trashIn(t, a.book, note.ID)
	follows.syncs(1)
	trashed := check(s.notes.Get(t.Context(), notes.Owner(), note.ID))(t)
	if err := s.notes.Purge(t.Context(), notes.Owner(), note.ID, trashed.RevisionID); err != nil {
		t.Fatal(err)
	}
	if removed := check(s.notes.RemoveUnusedAttachments(t.Context(), notes.Owner(), time.Now().Add(time.Hour)))(t); removed != 1 {
		t.Fatalf("the server removed %d files", removed)
	}
	createIn(t, a.book, "Leaf", attachIn(t, a.book, "bark.txt", "Brown"))
	a.line.calm()
	follows.syncs(1)
	if got := contentIn(t, s.notes, hashOf("Brown")); got != "Brown" || a.line.count(filePath) != 1 {
		t.Errorf("after the next sync, the server has %q", got)
	}
	follows.syncs(3)
	follows.log.requireLog(nil, `msg="sync works"`)
	a.requireQuiet()
}

// A file that was taken twice has not arrived either.
func TestFilesThatTheServerLacksAgainStayWaiting(t *testing.T) {
	a := newSite(t).device("laptop")
	a.makeServerLack(a.createWithFiles("Leaf", 2))
	usual := a.fileTime
	a.fileTime = 0 // One file in each round, until the first one was taken twice.
	a.onFile(func(number int, _ *http.Request) (*http.Response, error) {
		if number == 2 {
			a.fileTime = usual
		}
		return nil, nil
	})
	follows := a.followByHand()
	follows.syncs(20)
	follows.log.requireLog(nil, "count=1", "count=2")
}

// Files that fail slowly use the line for five rounds, and then the loop rests. A file behind them still has its turn, because each of
// them has a pause and what was tried less often goes first.
func TestFollowRestsWhileFilesFailSlowly(t *testing.T) {
	const files = 2*mostRounds + 1
	inBothDirections(t, files, func(s *site, d *device, contents []string, _ func(Result) int) {
		good := contents[files-1]
		var goodAt []int
		follows := d.followByHand()
		d.onSlowFile(func(number int, request *http.Request) (*http.Response, error) {
			if isAbout(request, good) {
				goodAt = append(goodAt, number)
				return nil, nil
			}
			return answerWith(request, http.StatusGatewayTimeout, ""), nil
		})
		follows.syncs(2)
		if follows.atOnce != 0 || len(goodAt) != 0 {
			d.Errorf("while no file moves, the loop went on at once after %d syncs", follows.atOnce)
		}
		follows.syncs(1)
		if follows.atOnce != 1 || !slices.Equal(goodAt, []int{files}) {
			d.Errorf("the good file had its turn at %v, and the loop went on at once after %d syncs", goodAt, follows.atOnce)
		}
		follows.syncs(20)
		if follows.atOnce != 1 {
			d.Errorf("after the good file, the loop went on at once after %d syncs", follows.atOnce-1)
		}
	})
}

// After a restore, what the server took before says nothing. So a sync goes on until every file is there again.
func TestAServerThatIsRestoredWhileFilesAreSent(t *testing.T) {
	const files, sentBefore = 2*mostRounds + 2, mostRounds + 2
	s := newSite(t)
	a := s.device("laptop")
	a.createWithFiles("Leaf", files)
	backup, greetings := s.backUp(), 0
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.Method+" "+request.URL.Path == greetingPath {
			if greetings++; greetings == sentBefore+1 {
				a.client.CloseIdleConnections()
				s.restore(backup)
			}
		}
		return nil, nil
	}, nil)
	a.onSlowFile(passes)
	if result := a.sync(); result.FilesSent != sentBefore+files || !result.ComparedAll {
		t.Errorf("the sync did %+v", result)
	}
	s.requireSame(a)
	a.goForward(2 * refusalLasts) // A program can run for months.
	check(a.Round(t.Context()))(t)
	if len(a.leftAlone) != 0 {
		t.Errorf("after two days, the device still remembers %d files", len(a.leftAlone))
	}
}

// Files that each fail after a long time leave no time for the others of their round. The log tells the state without a count until
// every file had its turn.
func TestTheLogWhileFilesFailSlowly(t *testing.T) {
	const files = mostRounds + 3
	s := newSite(t)
	a := s.device("laptop")
	contents := a.createWithFiles("Leaf", files)
	a.onSlowFile(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, http.StatusGatewayTimeout, ""), nil
	})
	f := a.follow(Pace{Look: 10 * time.Millisecond, Rest: 10 * time.Millisecond, Longest: time.Hour})
	const waits = "wait and are tried again later"
	f.eventuallyLogs(fmt.Sprintf("count=%d", files))
	f.stop()
	f.requireLog(append(a.private("Leaf"), hashOf(contents[0])), waits, waits)
	if first, _, _ := strings.Cut(f.log(), "\n"); strings.Contains(first, "count") {
		t.Errorf("before every file had its turn, the log says %s", first)
	}
}

// A round that had no time for all files does not know what else waits, so it is no new state.
func TestFilesThatAreLeftAreOneStateInTheLog(t *testing.T) {
	log := &following{T: t}
	looks := &follower{log: slog.New(slog.NewTextHandler(log, nil))}
	one := []Waiting{{FileHash: "A"}}
	for range 2 {
		looks.tellSuccess(Result{Waiting: one, MoreWaiting: 7, NeedOwner: 2})
		looks.tellSuccess(Result{Waiting: one, Again: true, filesLeft: true})
		looks.tellSuccess(Result{Again: true, filesLeft: true})
	}
	log.requireLog(nil, "need the owner")
}

// Two failures in a row stop the files of a round. Those behind them have their turn in the next ones.
func TestAFileBehindOthersThatFail(t *testing.T) {
	inBothDirections(t, 6, func(_ *site, d *device, contents []string, moved func(Result) int) {
		good := contents[5]
		d.onFile(func(_ int, request *http.Request) (*http.Response, error) {
			if isAbout(request, good) {
				return nil, nil
			}
			return answerWith(request, http.StatusGatewayTimeout, ""), nil
		})
		for minute, want := range []int{0, 0, 1} {
			if result := check(d.Round(d.Context()))(d.T); moved(result) != want || len(result.Waiting) != 6-want || result.RetryAfter != 0 {
				d.Errorf("after %d minutes, the round did %+v", minute, result)
			}
			d.goForward(time.Minute)
		}
	})
}

// Only failures one after the other mean that the line or the server is in trouble.
func TestAFileThatArrivesEndsTheFailuresInARow(t *testing.T) {
	inBothDirections(t, 5, func(_ *site, d *device, _ []string, moved func(Result) int) {
		d.onFile(func(number int, request *http.Request) (*http.Response, error) {
			if number == 1 || number == 3 {
				return answerWith(request, http.StatusBadGateway, ""), nil
			}
			return nil, nil
		})
		if result := check(d.Round(d.Context()))(d.T); moved(result) != 3 || len(result.Waiting) != 2 {
			d.Errorf("the round did %+v", result)
		}
	})
}

// A proxy can refuse just the question for the missing files. That concerns no note, and the files are listed.
func TestTheQuestionForFilesFails(t *testing.T) {
	inBothDirections(t, 2, func(s *site, d *device, contents []string, moved func(Result) int) {
		d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
			if request.URL.Path == "/api/v1/sync/files/missing" {
				return answerWith(request, http.StatusForbidden, "<html>No</html>"), nil
			}
			return nil, nil
		}, nil)
		for round := range 3 {
			tree := createIn(d.T, d.book, fmt.Sprintf("Tree %d", round), "An oak.")
			result := check(d.Round(d.Context()))(d.T)
			if !has(d.T, s.notes, tree.ID) || result.RetryAfter != 0 || result.Again || len(result.Waiting) != 2 || result.NeedOwner != 0 {
				d.Fatalf("round %d did %+v", round, result)
			}
			for position, waiting := range result.Waiting {
				if waiting.FileHash != hashOf(contents[position]) || waiting.ToServer != (d.name == "laptop") || !strings.Contains(waiting.Reason, "403") {
					d.Errorf("in round %d, this waits: %+v", round, waiting)
				}
			}
		}
		d.line.calm()
		if result := d.sync(); moved(result) != 2 {
			d.Errorf("once the question passes, the sync did %+v", result)
		}
		s.requireSame(d)
	})
}

// The server confirms the first version of a note after the owner has changed it, and then refuses the second one. The status must
// go on telling why, although the note is not tried again.
func TestTheReasonOfARefusalStays(t *testing.T) {
	a := newSite(t).device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	const refusal = "it breaks a rule"
	a.line.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
		if request.URL.Path == "/api/v1/sync/push" {
			writeIn(t, a.book, tree.ID, "A beech.")
			a.refuseEveryNote(refusal)
		}
		return answer, nil
	})
	check(a.Round(t.Context()))(t)
	for round := range 3 { // The second one reads in the changes of the server that it has the first version.
		result := check(a.Round(t.Context()))(t)
		status := check(a.Status(t.Context()))(t)
		if len(result.Waiting) != 1 || a.line.count(pushPath) != 1 || len(status.Problems) != 1 || !strings.Contains(status.Problems[0].Reason, refusal) {
			t.Errorf("round %d did %+v, and the status is %+v", round, result, status)
		}
	}
}

// The file with the connection can become unusable between the look and the round. That is one state and not two.
func TestAConnectionThatIsDamagedBeforeTheRound(t *testing.T) {
	a := newSite(t).device("laptop")
	log := &following{T: t}
	looks := &follower{Device: a.Device, pace: onlyChanges, log: slog.New(slog.NewTextHandler(log, nil))}
	looks.look(t.Context())
	if err := os.WriteFile(a.ConnectionPath(), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	looks.sync(t.Context())
	looks.look(t.Context())
	log.requireLog(nil, "sync works", "waits for a usable connection")
}

// A fault outside of a round must not end the program either, and one that each look meets is logged once.
func TestFollowSurvivesAFaultInALook(t *testing.T) {
	a := newSite(t).device("laptop")
	for name, breaks := range map[string]func(*follower){
		"while it looks for a change":       func(f *follower) { f.notes = nil },
		"while it looks for the connection": func(f *follower) { f.Device = nil },
	} {
		log := &following{T: t}
		looks := &follower{Device: a.anotherProgram(), pace: onlyChanges, log: slog.New(slog.NewTextHandler(log, nil))}
		looks.lookSafely(t.Context())
		breaks(looks)
		for range 3 {
			looks.lookSafely(t.Context())
		}
		log.requireLog(nil, "sync works", "nil pointer dereference", "has stopped")
		if !strings.Contains(log.log(), "lookSafely") {
			t.Errorf("%s: the log has no place: %s", name, log.log())
		}
	}
}

// A fault while a file is read leaves its place in the log, and the file needs the owner.
func TestFollowLogsAFaultWhileAFileIsRead(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	contents := a.createWithFiles("Leaf", 1)
	// The device asks for the time right before it reads the file, and right after. In between, it has a notebook without a database.
	good, isNext := a.notes, false
	a.now = func() time.Time {
		if a.notes = good; isNext {
			a.notes = &notes.Notebook{}
		}
		isNext = false
		return time.Now()
	}
	a.line.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
		isNext = request.URL.Path == "/api/v1/sync/files/missing"
		return answer, nil
	})
	f := a.follow(onlyChanges)
	f.eventuallyLogs("count=1")
	f.stop()
	f.requireLog(append(a.private("Leaf"), hashOf(contents[0])), "ReadAttachment", "need the owner")
}
