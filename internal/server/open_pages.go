package server

import (
	"context"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// pageSilence is after how long an open page that says nothing no longer counts. Browsers wake a hidden page as seldom as every
// two minutes.
const pageSilence = 5 * time.Minute

// openPages knows which pages of the owner are open, and decides when it is over. Only a goodbye can lead to the end, never a
// silence: then a page that is not heard keeps the server running, and never loses it.
type openPages struct {
	mutex    sync.Mutex
	lastSeen map[string]time.Time
	departed map[string]time.Time // What a page said before its goodbye can arrive after it.
	endQuiet context.CancelFunc
	// quiets has the time since the last page was closed. It is cancelled when another one comes.
	quiets chan context.Context
}

func newOpenPages() *openPages {
	return &openPages{lastSeen: map[string]time.Time{}, departed: map[string]time.Time{}, endQuiet: func() {}, quiets: make(chan context.Context, 1)}
}

// arrive notes that a page is open. A page that has said goodbye needs another name to come back.
func (p *openPages) arrive(page string) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.forgetSilent()
	if _, hasLeft := p.departed[page]; hasLeft {
		return
	}
	p.lastSeen[page] = time.Now()
	p.endQuiet()
}

// expect notes that a page is on its way, which will say its name later.
func (p *openPages) expect() {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.endQuiet()
}

// forgetSilent keeps the lists short. It never leads to the end, even if no page is left.
func (p *openPages) forgetSilent() {
	isOld := func(_ string, moment time.Time) bool { return time.Since(moment) > pageSilence }
	maps.DeleteFunc(p.lastSeen, isOld)
	maps.DeleteFunc(p.departed, isOld)
}

// leave notes a goodbye, also of a page that was never heard before. A second one of the same page changes nothing: another page
// can be on its way since the first.
func (p *openPages) leave(page string) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	p.forgetSilent()
	if _, hasLeft := p.departed[page]; hasLeft {
		return
	}
	delete(p.lastSeen, page)
	p.departed[page] = time.Now()
	if len(p.lastSeen) > 0 {
		return
	}
	p.endQuiet() // The grace starts again with the goodbye of each page.
	var quiet context.Context
	quiet, p.endQuiet = context.WithCancel(context.Background())
	select {
	case <-p.quiets: // Nobody has looked at the one before.
	default:
	}
	p.quiets <- quiet
}

// awaitEnd returns true once the last page was closed, no other one came during the grace and lastWork, and end agrees. It returns
// false when ctx is cancelled.
func (p *openPages) awaitEnd(ctx context.Context, grace time.Duration, lastWork func(context.Context), end func(quiet context.Context) bool) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case quiet := <-p.quiets:
			if endsAfter(ctx, quiet, grace, lastWork, end) {
				return true
			}
		}
	}
}

func endsAfter(ctx, quiet context.Context, grace time.Duration, lastWork func(context.Context), end func(context.Context) bool) bool {
	quiet, stop := context.WithCancel(quiet)
	defer stop()
	defer context.AfterFunc(ctx, stop)()
	select {
	case <-quiet.Done():
		return false
	case <-time.After(grace):
	}
	lastWork(quiet)
	return quiet.Err() == nil && end(quiet)
}

// endUnlessAwaited makes the server refuse every request from now on, unless a page came or a login link still waits for its
// browser. `knoten open` relies on the order: it makes a link, and then asks whether the server still answers.
func (s *Server) endUnlessAwaited(quiet context.Context) bool {
	s.entrance.Lock()
	defer s.entrance.Unlock()
	if quiet.Err() != nil {
		return false
	}
	limited, cancel := context.WithTimeout(quiet, s.limits.stop)
	defer cancel()
	if hasLink, err := s.Access.HasLink(limited, notes.Owner()); hasLink || err != nil {
		s.pages.expect()
		return false
	}
	s.isClosed = true
	return true
}

// whileOpen runs what shows that a page is there or on its way, so that the server cannot end by itself in the middle of it. A server
// that has ended gives no answer, as if it did not listen any more.
func (s *Server) whileOpen(call func()) {
	s.entrance.RLock()
	defer s.entrance.RUnlock()
	if s.isClosed {
		panic(http.ErrAbortHandler)
	}
	call()
}

// openPage shows a page. One of the owner is expected to say that it is there, which can take a moment.
func openPage(q *request) error {
	if q.server.LastWork != nil && q.Method == http.MethodGet && q.Header.Get("Authorization") == "" {
		q.server.whileOpen(func() {
			if visitor, err := q.server.identify(q.Request); err == nil && visitor.isOwner() {
				q.server.pages.expect()
			}
		})
	}
	return showPages(q)
}

type pageRequest struct {
	Page string `json:"page"`
}

// longestPageName leaves room for any random name.
const longestPageName = 64

func (r pageRequest) check() error {
	if r.Page == "" || len(r.Page) > longestPageName {
		return failed(exchange.KindUsage, "`page` must be the name that the page gave itself, with at most %d bytes", longestPageName)
	}
	return nil
}

type presence struct {
	Here bool `json:"here"`
}

func pageIsHere(q *request, body pageRequest) (any, error) {
	if err := body.check(); err != nil {
		return nil, err
	}
	q.server.whileOpen(func() { q.server.pages.arrive(body.Page) })
	return presence{true}, nil
}

func pageIsGone(q *request, body pageRequest) (any, error) {
	if err := body.check(); err != nil {
		return nil, err
	}
	q.server.pages.leave(body.Page)
	return presence{false}, nil
}
