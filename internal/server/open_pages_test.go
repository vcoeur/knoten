package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

const testGrace = 5 * time.Second

// watch lets a test see, in a bubble of synctest, when the last page counts as closed.
type watch struct {
	*openPages
	t        *testing.T
	lastWork time.Duration // How long the last work takes, unless a page stops it.
	works    int           // How often it began.
	mayEnd   bool
	hasEnded atomic.Bool
	stop     context.CancelFunc
}

func inBubble(t *testing.T, test func(*watch)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		w := &watch{openPages: newOpenPages(), t: t, mayEnd: true, stop: stop}
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			w.hasEnded.Store(w.awaitEnd(ctx, testGrace, func(ctx context.Context) {
				w.works++
				select {
				case <-ctx.Done():
				case <-time.After(w.lastWork):
				}
			}, func(context.Context) bool { return w.mayEnd }))
		}()
		test(w)
		stop()
		<-ended
	})
}

// after lets time pass, and checks whether it is over then.
func (w *watch) after(passed time.Duration, wantEnd bool) {
	w.t.Helper()
	time.Sleep(passed)
	synctest.Wait()
	if hasEnded := w.hasEnded.Load(); hasEnded != wantEnd {
		w.t.Fatalf("after %v it is over: %v, want %v", passed, hasEnded, wantEnd)
	}
}

func TestTheEndComesAfterTheLastGoodbye(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.lastWork = 20 * time.Second
		w.arrive("one")
		w.arrive("two")
		w.leave("one")
		w.after(time.Minute, false)
		w.leave("two")
		w.after(testGrace+w.lastWork-time.Millisecond, false)
		w.after(2*time.Millisecond, true)
	})
}

func TestSilenceIsNoEnd(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.after(24*time.Hour, false) // No page came yet, because the browser is slow.
		w.arrive("one")
		w.after(24*time.Hour, false)
		w.arrive("one")
		w.arrive("crashed")
		w.after(pageSilence-time.Second, false)
		w.arrive("one")
		w.leave("one")
		w.after(24*time.Hour, false) // The crashed one still counted at the goodbye.
		w.arrive("later")
		w.leave("later")
		w.after(testGrace+time.Millisecond, true)
	})
}

// A hidden page can be silent for two minutes.
func TestAPageThatIsSeldomHeardCounts(t *testing.T) {
	inBubble(t, func(w *watch) {
		for range 10 {
			w.arrive("hidden")
			w.after(2*time.Minute, false)
		}
		w.arrive("one")
		w.leave("one")
		w.after(time.Hour, false)
	})
}

func TestAPageThatComesPreventsTheEnd(t *testing.T) {
	for name, come := range map[string]func(*watch){"says that it is here": func(w *watch) { w.arrive("two") }, "is expected": func(w *watch) { w.expect() }} {
		for moment, passed := range map[string]time.Duration{"grace": testGrace - time.Millisecond, "last work": testGrace + time.Second} {
			t.Run(name+" during the "+moment, func(t *testing.T) {
				inBubble(t, func(w *watch) {
					w.lastWork = 20 * time.Second
					w.arrive("one")
					w.leave("one")
					w.after(passed, false)
					come(w)
					w.after(24*time.Hour, false)
					w.leave("two")
					w.after(testGrace+w.lastWork+time.Millisecond, true)
				})
			})
		}
	}
}

func TestOneLastWorkForManyGoodbyes(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.leave("never heard") // Its first word was lost, or a silent page is closed.
		w.after(testGrace-time.Second, false)
		w.leave("another") // The grace starts again.
		w.after(testGrace-time.Second, false)
		w.after(time.Second+time.Millisecond, true)
		if w.works != 1 {
			t.Errorf("the last work was done %d times", w.works)
		}
	})
}

// Otherwise it would undo that another page is expected, or begin the grace again.
func TestASecondGoodbyeOfAPageChangesNothing(t *testing.T) {
	for moment, passed := range map[string]time.Duration{"grace": testGrace - time.Second, "last work": testGrace + 10*time.Second} {
		t.Run("during the "+moment, func(t *testing.T) {
			inBubble(t, func(w *watch) {
				w.lastWork = 20 * time.Second
				w.arrive("one")
				w.leave("one")
				w.after(passed, false)
				w.leave("one")
				w.after(testGrace+w.lastWork-passed+time.Millisecond, true)
				if w.works != 1 {
					t.Errorf("the last work was done %d times", w.works)
				}
			})
		})
	}
	t.Run("after a page is expected", func(t *testing.T) {
		inBubble(t, func(w *watch) {
			w.leave("one")
			w.expect()
			w.leave("one")
			w.after(24*time.Hour, false)
		})
	})
}

// `knoten serve` can run for months without a goodbye.
func TestSilentPagesAreForgottenWithoutAGoodbye(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.arrive("one")
		w.arrive("two")
		w.after(pageSilence+time.Second, false)
		w.arrive("three")
		if len(w.lastSeen) != 1 {
			t.Errorf("%d pages are remembered, want 1", len(w.lastSeen))
		}
		w.leave("two") // The names of closed pages are forgotten in the same way.
		w.after(pageSilence+time.Second, false)
		w.arrive("four")
		if len(w.departed) != 0 {
			t.Errorf("%d closed pages are remembered, want 0", len(w.departed))
		}
		w.after(24*time.Hour, false)
	})
}

// Requests overtake each other: the last "I am here" of a page can arrive after its goodbye.
func TestAWordAfterTheGoodbyeDoesNotCount(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.arrive("one")
		w.leave("one")
		w.arrive("one")
		w.after(testGrace+time.Millisecond, true)
	})
}

func TestARefusedEndWaitsForTheNextGoodbye(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.mayEnd = false
		w.leave("one")
		w.after(time.Hour, false)
		w.mayEnd = true
		w.after(time.Hour, false)
		w.leave("two")
		w.after(testGrace+time.Millisecond, true)
	})
}

func TestTheWaitForTheEndCanBeStopped(t *testing.T) {
	inBubble(t, func(w *watch) {
		w.lastWork = time.Hour
		w.leave("one")
		w.after(testGrace+time.Second, false)
		w.stop()
		w.after(time.Millisecond, false)
	})
}

// ending is a server that ends with its pages after the grace.
func ending(t *testing.T, grace time.Duration, lastWork func(context.Context)) *running {
	t.Helper()
	return newServer(t, func(s *settings) { s.options.PageGrace, s.options.LastWork = grace, lastWork })
}

func noWork(context.Context) {}

func (r *running) hasEnded() bool {
	r.entrance.RLock()
	defer r.entrance.RUnlock()
	return r.isClosed
}

func (r *running) requireEnd() {
	r.Helper()
	for deadline := time.Now().Add(30 * time.Second); !r.hasEnded(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.Fatal("the server goes on")
		}
	}
}

func (r *running) requireNoEnd(during time.Duration) {
	r.Helper()
	time.Sleep(during)
	if r.hasEnded() {
		r.Fatal("the server has ended")
	}
}

const (
	hereCall = "/api/v1/pages/here"
	goneCall = "/api/v1/pages/gone"
)

func TestOnlyPagesOfTheOwnerEndTheServer(t *testing.T) {
	r := ending(t, time.Millisecond, noWork)
	login := r.logIn()
	page := func(path, name string, headers ...header) response {
		t.Helper()
		return r.ask("POST", path, inJSON(map[string]string{"page": name}), headers...)
	}
	page(hereCall, "one", login, r.origin()).require(http.StatusOK, `"here":true`)
	for _, path := range []string{hereCall, goneCall} {
		page(path, "one").require(http.StatusUnauthorized)
		for _, level := range []notes.Access{notes.ReadAccess, notes.AppendAccess, notes.WriteAccess} {
			page(path, "one", r.token(level.String()+strings.ReplaceAll(path, "/", "-"), level)).require(http.StatusForbidden)
		}
		page(path, "one", r.device("device"+strings.ReplaceAll(path, "/", "-"))).require(http.StatusForbidden)
		page(path, "one", login, "Origin: https://example.org").require(http.StatusForbidden)
		page(path, "one", login, "Sec-Fetch-Site: cross-site").require(http.StatusForbidden)
		page(path, "", login, r.origin()).require(http.StatusBadRequest)
		page(path, strings.Repeat("x", longestPageName+1), login, r.origin()).require(http.StatusBadRequest)
	}
	r.requireNoEnd(100 * time.Millisecond)
	page(goneCall, "one", login, "Sec-Fetch-Site: same-origin").require(http.StatusOK, `"here":false`)
	r.requireEnd()
	r.stop()
}

func TestAServerWithoutLastWorkGoesOn(t *testing.T) {
	r := newServer(t)
	r.asOwner("POST", goneCall, `{"page":"one"}`).require(http.StatusOK)
	r.requireNoEnd(100 * time.Millisecond)
	r.ask("GET", "/healthz", "").require(http.StatusOK)
}

// Run ends without Ctrl+C, and nobody gets an answer after that.
func TestTheServerEndsByItself(t *testing.T) {
	isWorking := make(chan struct{})
	r := ending(t, time.Millisecond, func(context.Context) { close(isWorking) })
	r.asOwner("POST", goneCall, `{"page":"one"}`).require(http.StatusOK)
	<-isWorking
	r.requireEnd()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		reservation, err := r.Store.ReserveServing()
		if err == nil {
			reservation.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("another server cannot start: %v", err)
		}
	}
	if answer, err := client.Do(r.request("GET", "/healthz", "")); err == nil {
		answer.Body.Close()
		t.Errorf("after the end it answers %d", answer.StatusCode)
	}
}

// A login that has its turn when the server ends is stopped by a panic.
func TestALoginAtTheEndGivesItsTurnBack(t *testing.T) {
	r := newServer(t)
	r.close()
	defer func() {
		if cause := recover(); cause != http.ErrAbortHandler {
			t.Errorf("the login ended with %v", cause)
		}
		if len(r.checkingPassword) != 0 {
			t.Error("the turn is lost")
		}
	}()
	logInByPassword(&request{Request: r.request("POST", "/api/v1/login", ""), server: r.Server}, loginRequest{ownerPassword})
}

// What a browser does before its page can say anything keeps the server too.
func TestALoginOrAPageOnItsWayPreventsTheEnd(t *testing.T) {
	for name, come := range map[string]func(r *running, login header){
		"a login link that is used": func(r *running, _ header) { r.logIn() },
		"a login with the password": func(r *running, _ header) {
			r.ask("POST", "/api/v1/login", inJSON(map[string]string{"password": ownerPassword}), r.origin()).require(http.StatusOK)
		},
		"a page that is loaded": func(r *running, login header) { r.ask("GET", "/notes", "", login).require(http.StatusOK) },
		"a page that says it is new": func(r *running, login header) {
			r.ask("POST", hereCall, `{"page":"two"}`, login, r.origin()).require(http.StatusOK)
		},
	} {
		t.Run(name, func(t *testing.T) {
			isWorking, isStopped := make(chan struct{}), make(chan struct{})
			r := newServer(t, withPages, func(s *settings) {
				s.options.PageGrace, s.options.LastWork = time.Millisecond, func(ctx context.Context) {
					close(isWorking)
					<-ctx.Done()
					close(isStopped)
				}
			})
			if err := r.Access.SetPassword(t.Context(), notes.Owner(), ownerPassword); err != nil {
				t.Fatal(err)
			}
			login := r.logIn()
			r.ask("POST", goneCall, `{"page":"one"}`, login, r.origin()).require(http.StatusOK)
			<-isWorking
			come(r, login)
			<-isStopped
			r.requireNoEnd(50 * time.Millisecond)
		})
	}
}

func TestStrangersDoNotPreventTheEnd(t *testing.T) {
	isWorking, release := make(chan struct{}), make(chan struct{})
	r := newServer(t, withPages, func(s *settings) {
		s.options.PageGrace, s.options.LastWork = time.Millisecond, func(context.Context) {
			close(isWorking)
			<-release
		}
	})
	agent := r.token("helper", notes.WriteAccess)
	r.asOwner("POST", goneCall, `{"page":"one"}`).require(http.StatusOK)
	<-isWorking
	r.ask("GET", "/", "").require(http.StatusOK)
	r.ask("GET", "/", "", agent).require(http.StatusOK)
	r.ask("GET", "/api/v1/notes", "", agent).require(http.StatusOK)
	r.ask("GET", "/login?code=wrong", "").require(http.StatusUnauthorized)
	r.ask("GET", "/healthz", "").require(http.StatusOK)
	close(release)
	r.requireEnd()
}

// `knoten open` makes a link and then asks whether the server answers. If it does, the link must work whenever it is used.
func TestALinkThatWaitsPreventsTheEnd(t *testing.T) {
	r := ending(t, time.Millisecond, noWork)
	login := r.logIn()
	code, _, err := r.Access.ReplaceLink(t.Context(), notes.Owner())
	if err != nil {
		t.Fatal(err)
	}
	r.ask("POST", goneCall, `{"page":"one"}`, login, r.origin()).require(http.StatusOK)
	r.requireNoEnd(200 * time.Millisecond)
	r.ask("GET", "/login?code="+code, "").require(http.StatusSeeOther)
	r.requireNoEnd(200 * time.Millisecond)
	r.ask("POST", goneCall, `{"page":"two"}`, login, r.origin()).require(http.StatusOK)
	r.requireEnd()
}

func TestEveryLinkOfAnAnsweringServerWorks(t *testing.T) {
	ends := 0
	for attempt := range 60 {
		r := ending(t, 2*time.Millisecond, noWork)
		login := r.logIn()
		r.ask("POST", goneCall, `{"page":"one"}`, login, r.origin()).require(http.StatusOK)
		time.Sleep(time.Duration(attempt%20) * 200 * time.Microsecond)
		code, _, err := r.Access.ReplaceLink(t.Context(), notes.Owner())
		if err != nil {
			t.Fatal(err)
		}
		answer, err := client.Do(r.request("GET", "/healthz", ""))
		if err != nil {
			ends++
			continue
		}
		io.Copy(io.Discard, answer.Body)
		answer.Body.Close()
		time.Sleep(5 * time.Millisecond)
		r.ask("GET", "/login?code="+code, "").require(http.StatusSeeOther)
		r.requireNoEnd(5 * time.Millisecond)
	}
	t.Logf("%d of 60 servers had ended before the link was made", ends)
}
