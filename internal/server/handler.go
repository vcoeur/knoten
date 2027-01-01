package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/turns"
)

// contentPolicy lets a page use only files of this server, and nothing written inside the page. pagePolicy is for the web pages.
const contentPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; " +
	"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

func setSecurityHeaders(header http.Header) {
	header.Set("Content-Security-Policy", contentPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "DENY")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("Cross-Origin-Opener-Policy", "same-origin")
	header.Set("Cache-Control", "no-store")
}

// answer is a response that remembers what the log needs.
type answer struct {
	http.ResponseWriter
	route  string
	status int
	kind   string // Of the error, also of one that only a part of the answer tells.
}

func (a *answer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
	a.ResponseWriter.WriteHeader(status)
}

func (a *answer) Write(content []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	return a.ResponseWriter.Write(content)
}

// Unwrap is for http.ResponseController.
func (a *answer) Unwrap() http.ResponseWriter { return a.ResponseWriter }

// ServeHTTP answers one request: it checks what every request must fulfil, then follows the route table.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.enter() {
		panic(http.ErrAbortHandler)
	}
	defer s.running.Done()
	started := time.Now()
	a := &answer{ResponseWriter: w, route: "none"}
	defer func() {
		cause := recover()
		if cause != nil && cause != http.ErrAbortHandler {
			s.logPanic(cause)
			if a.status == 0 {
				s.fail(a, r, visitor{}, errors.New("the server failed at this request"))
				cause = nil
			}
		}
		s.logRequest(a, r, time.Since(started))
		if cause != nil {
			panic(http.ErrAbortHandler) // Cuts the connection, so that half an answer does not look complete.
		}
	}()
	setSecurityHeaders(a.Header())
	if err := s.refuse(r); err != nil {
		s.fail(a, r, visitor{}, err)
		return
	}
	s.mux.ServeHTTP(a, r)
}

// refuse applies the rules that do not depend on the route or the visitor.
func (s *Server) refuse(r *http.Request) error {
	s.warnAboutProxy(r)
	if !s.site.isKnownHost(r.Host) {
		return failed(exchange.KindUsage, "this server has another name. --public-url tells the name that its visitors use")
	}
	if r.URL.Path != "/" && path.Clean(r.URL.Path) != r.URL.Path || r.URL.Path == "" || r.URL.Path[0] != '/' {
		return errNoSuchCall
	}
	query, _ := url.QueryUnescape(r.URL.RawQuery)
	if access.ContainsSecret(r.URL.Path) || access.ContainsSecret(r.URL.RawQuery) || access.ContainsSecret(query) {
		return failed(exchange.KindUsage, "a token or a pairing code must not be in an address, because addresses are kept in many places. Revoke this one, or remove its device, and send tokens in the header Authorization")
	}
	if err := s.crossOrigin.Check(r); err != nil {
		return failed(exchange.KindForbidden, "this change comes from another web site")
	}
	return nil
}

// warnAboutProxy tells the owner of a proxy that the options do not fit. Each warning comes once, because any visitor can send the header.
func (s *Server) warnAboutProxy(r *http.Request) {
	if r.Header.Get("X-Forwarded-For") == "" {
		return
	}
	if !s.trustedProxy.Contains(connectedAddress(r)) {
		s.untrustedProxy.Do(func() {
			s.log.Warn("a request with X-Forwarded-For came from an address that --trusted-proxy does not cover. If your proxy sent it, start the server again with " +
				"--trusted-proxy and the address from which the proxy connects. Until then, all visitors share one count of wrong passwords, so a stranger can keep you from logging in")
		})
	}
	if s.PublicURL == "" {
		s.missingPublicURL.Do(func() {
			s.log.Warn("a request with X-Forwarded-For came, but --public-url is not given. If your proxy sent it, start the server again with --public-url and the address " +
				"that browsers use. Until then, requests are refused if the proxy keeps the header Host. If it does not, as nginx without `proxy_set_header Host $host`, " +
				"logins work, but their cookies are not limited to HTTPS")
		})
	}
}

var errNoSuchCall = failed(exchange.KindNotFound, "there is no such call. https://knoten.vcoeur.com/api/ lists them")

// errOldAddress also reaches the owner of a device with knoten 1, which shows it when it cannot be paired.
var errOldAddress = failed(exchange.KindOldAddress, "the calls of this server are at /api/v2 now. A device with knoten 1 must be updated before it can connect")

// request is a request on its way through one route.
type request struct {
	*http.Request
	server  *Server
	answer  *answer
	visitor visitor
	query   url.Values
	route   *route
	hasTurn bool // It is the one that works on a large note.

	bodyLength int // Of a JSON body, once it is read.
}

// newMux refuses a route that does not say who may use it.
func (s *Server) newMux(routes []route) (*http.ServeMux, error) {
	mux := http.NewServeMux()
	for position := range routes {
		route := &routes[position]
		if route.who <= undecided || route.who > device {
			return nil, fmt.Errorf("the route %s does not say who may use it", route.pattern())
		}
		mux.HandleFunc(route.pattern(), func(w http.ResponseWriter, r *http.Request) {
			a := w.(*answer)
			a.route = route.path
			s.follow(a, r, route)
		})
	}
	mux.HandleFunc("/", s.answerUnknown)
	return mux, nil
}

func (s *Server) follow(a *answer, r *http.Request, route *route) {
	timeLimit := s.limits.work
	if route.isLong {
		timeLimit = s.limits.longWork
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeLimit)
	defer cancel()
	q := &request{Request: r.WithContext(ctx), server: s, answer: a, route: route}
	if err := q.follow(); err != nil {
		s.fail(a, q.Request, q.visitor, err)
	}
}

func (q *request) follow() (err error) {
	if q.route.who != anyone {
		if err = q.admit(); err != nil {
			return err
		}
	}
	if !q.route.isPage {
		if q.query, err = readQuery(q.URL.RawQuery, q.route.query); err != nil {
			return err
		}
	}
	if !q.route.takesBody {
		if q.ContentLength != 0 {
			return failed(exchange.KindUsage, "this call takes no body")
		}
		q.bodyIsRead()
	}
	done, err := q.takePlace()
	if err != nil {
		return err
	}
	defer done()
	return q.route.run(q)
}

// admit finds out who the visitor is, and refuses one who may not use this route.
func (q *request) admit() (err error) {
	if q.visitor, err = q.server.identify(q.Request); err != nil {
		return err
	}
	switch {
	case q.visitor.level.mayUse(q.route.who):
		return nil
	case q.route.who == device:
		return failed(exchange.KindForbidden, "only a paired device can use the calls for sync")
	case q.visitor.level == device:
		return failed(exchange.KindForbidden, "the token of a device only opens the calls for sync")
	default:
		return failed(exchange.KindForbidden, "this token has %s access, which does not allow that", q.visitor.token.Access)
	}
}

// takePlace waits until few enough requests of the same token are at work. The owner does not wait.
func (q *request) takePlace() (done func(), err error) {
	name, limits := q.visitor.turnName(), q.server.limits
	if name == "" {
		return func() {}, nil
	}
	places, patience := q.server.agentCalls, limits.turn
	switch {
	case q.visitor.level == device && q.route.movesFile:
		places, patience = q.server.deviceFiles, limits.fileTurn
	case q.visitor.level == device:
		places = q.server.deviceCalls
	case q.route.isLong:
		places, patience = q.server.agentFiles, limits.fileTurn
	}
	// First without waiting: then the token need not be looked up twice.
	if done, err = places.Of(name).Take(q.Context(), 0); !errors.Is(err, turns.ErrBusy) {
		return done, err
	}
	if done, err = places.Of(name).Take(q.Context(), patience); err != nil {
		return nil, err
	}
	if err = q.admit(); err != nil { // The token can have been revoked meanwhile, or the device removed.
		done()
		return nil, err
	}
	return done, nil
}

// bodyIsRead ends the time limit for the body. Otherwise it would stop the work of a long request.
func (q *request) bodyIsRead() { http.NewResponseController(q.answer).SetReadDeadline(time.Time{}) }

func readQuery(text string, allowed []string) (url.Values, error) {
	query, err := url.ParseQuery(text)
	if err != nil {
		return nil, failed(exchange.KindUsage, "what follows ? in the address cannot be read")
	}
	for name, values := range query {
		if !slices.Contains(allowed, name) {
			return nil, failed(exchange.KindUsage, "this call does not take the parameter %q", notes.Shorten(name))
		}
		if len(values) > 1 && name != repeatedParameter {
			return nil, failed(exchange.KindUsage, "the parameter %q is given twice", notes.Shorten(name))
		}
	}
	return query, nil
}

// send writes a JSON document.
func (s *Server) send(a *answer, status int, document any) {
	text, isEncoded := document.(encoded)
	if !isEncoded {
		made, err := exchange.Encode(document)
		if err != nil {
			panic(err) // Every document is made of our own types.
		}
		text = encoded(made)
	}
	s.sendText(a, status, jsonType, string(text))
}

const jsonType = "application/json"

// encoded is a document that is JSON already.
type encoded string

func setTextHeaders(header http.Header, mediaType string, length int) {
	header.Set("Content-Type", mediaType)
	header.Set("Content-Length", fmt.Sprint(length))
}

func (s *Server) sendText(a *answer, status int, mediaType, text string) {
	setTextHeaders(a.Header(), mediaType, len(text))
	http.NewResponseController(a).SetWriteDeadline(time.Now().Add(s.limits.send))
	a.WriteHeader(status)
	a.Write([]byte(text)) // If the visitor has gone, nobody is left to tell.
}

// brokenMessage is for everyone but the owner.
const brokenMessage = "something is wrong with the server or its database. Its owner can find out more with `knoten check`"

// fail answers with an error, unless a part of the answer is already on its way.
func (s *Server) fail(a *answer, r *http.Request, visitor visitor, err error) {
	kind := exchange.KindOf(err)
	message := err.Error()
	switch {
	case errors.Is(err, turns.ErrBusy):
		message = turns.ErrBusy.Error()
	case r.Context().Err() != nil && (kind.Name == exchange.KindSystem || kind.Name == exchange.KindInUse):
		kind, message = kindNamed(exchange.KindStopped), "the request was stopped, or took too long. A change may have been saved: look before you repeat it"
	case kind.Name == exchange.KindUnauthorized && errors.Is(err, access.ErrDenied):
		message = "not accepted"
	case errors.Is(err, store.ErrLocked): // Said without the words of SQLite.
		message = store.ErrLocked.Error()
	case errors.Is(err, notes.ErrTooSlow), kind.Name == exchange.KindDiskFull: // The same words for everyone.
	case kind.Status >= http.StatusInternalServerError && !visitor.isOwner():
		message = brokenMessage
	}
	a.kind = kind.Name
	if a.status != 0 {
		panic(http.ErrAbortHandler)
	}
	if kind.Status == http.StatusUnauthorized {
		a.Header().Set("WWW-Authenticate", "Bearer")
	}
	var known *failure
	if errors.As(err, &known) && known.retryAfter > 0 {
		a.Header().Set("Retry-After", retryAfterHeader(known.retryAfter))
	}
	s.send(a, kind.Status, exchange.ErrorDocument(err, kind, message))
}

func kindNamed(name string) exchange.ErrorKind { return exchange.KindOf(&failure{kind: name}) }

var knownMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}

// logRequest writes nothing that the visitor chose: a method can be any word.
func (s *Server) logRequest(a *answer, r *http.Request, duration time.Duration) {
	method := r.Method
	if !slices.Contains(knownMethods, method) {
		method = "other"
	}
	fields := []any{"method", method, "route", a.route, "status", a.status, "milliseconds", duration.Milliseconds()}
	if a.kind != "" {
		fields = append(fields, "error", a.kind)
	}
	s.log.Info("request", fields...)
}

// logPanic leaves out what was thrown, unless it comes from Go itself: it could hold a part of a note.
func (s *Server) logPanic(cause any) {
	what := fmt.Sprintf("%T", cause)
	if fault, isFromGo := cause.(runtime.Error); isFromGo {
		what = fault.Error()
	}
	s.log.Error("a request failed inside knoten: please report this", "cause", what, "stack", string(debug.Stack()))
}
