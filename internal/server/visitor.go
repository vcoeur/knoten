package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// level is what a route needs, and what a visitor has. Each one may do everything that the ones before it may do, except for device.
type level int

const (
	undecided level = iota // A route that forgot to say who may use it. The server does not start with one.
	anyone
	reader
	appender
	writer
	owner
	device // Only for sync. It includes nothing, and nothing includes it.
)

func (has level) mayUse(needed level) bool {
	if has == device || needed == device {
		return has == needed
	}
	return has >= needed
}

func levelOf(access notes.Access) level {
	switch access {
	case notes.ReadAccess:
		return reader
	case notes.AppendAccess:
		return appender
	case notes.WriteAccess:
		return writer
	}
	return undecided
}

// visitor is who sent a request. The zero visitor is nobody.
type visitor struct {
	level   level
	viewer  notes.Viewer
	session access.Session // Of the owner.
	token   access.Token   // Of an agent.
	device  access.Device
}

func (v visitor) isOwner() bool { return v.level == owner }

// turnName is for internal/turns: the name of an agent, something that no agent can be called for a device, and empty for the owner.
func (v visitor) turnName() string {
	if v.level == device {
		return "\x00" + v.device.ID
	}
	return v.token.Name
}

// failure is an error of the server itself.
type failure struct {
	kind    string
	cause   error
	details map[string]any
	// retryAfter is for too many attempts.
	retryAfter time.Duration
}

func (f *failure) Error() string                  { return f.cause.Error() }
func (f *failure) Unwrap() error                  { return f.cause }
func (f *failure) FailureKind() string            { return f.kind }
func (f *failure) FailureDetails() map[string]any { return f.details }

func failed(kind, format string, arguments ...any) *failure {
	return &failure{kind: kind, cause: fmt.Errorf(format, arguments...)}
}

func tooManyAttempts(wait time.Duration) *failure {
	refusal := failed(exchange.KindTooManyAttempts, "too many wrong attempts: try again in %d seconds", seconds(wait))
	refusal.retryAfter = wait
	return refusal
}

func seconds(wait time.Duration) int { return int((wait + time.Second - 1) / time.Second) }

// mostSessionCookies is how many cookies of one request are looked up in the database. A browser sends one, and a second one only if
// another program on the same computer has set it.
const mostSessionCookies = 10

// identify finds out who sent a request. A token comes before a cookie: a request with a wrong token is never the owner's.
func (s *Server) identify(r *http.Request) (visitor, error) {
	if given := r.Header.Values("Authorization"); len(given) > 0 {
		return s.identifyToken(r, given)
	}
	cookies := r.CookiesNamed(s.site.cookieName)
	for _, cookie := range cookies[:min(len(cookies), mostSessionCookies)] {
		session, err := s.Access.FindSession(r.Context(), cookie.Value)
		if errors.Is(err, access.ErrDenied) {
			continue
		}
		if err != nil {
			return visitor{}, err
		}
		if isChange(r) && r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") == "" {
			return visitor{}, failed(exchange.KindForbidden, "a change with a session needs the header Origin: %s, which browsers send", s.site.origin)
		}
		return visitor{level: owner, viewer: notes.Owner(), session: session}, nil
	}
	return visitor{}, failed(exchange.KindUnauthorized, "a login or a token is needed")
}

func (s *Server) identifyToken(r *http.Request, given []string) (visitor, error) {
	scheme, secret, _ := strings.Cut(given[0], " ")
	if len(given) > 1 || !strings.EqualFold(scheme, "Bearer") {
		return visitor{}, failed(exchange.KindUnauthorized, "the header must be `Authorization: Bearer TOKEN`, once")
	}
	secret = strings.TrimSpace(secret)
	find := s.findAgent
	if access.IsDeviceToken(secret) {
		find = s.findDevice
	}
	found, err := find(r.Context(), secret)
	if errors.Is(err, access.ErrDenied) {
		return visitor{}, s.countWrongSecret(r, failed(exchange.KindUnauthorized, "this token is not accepted: it is wrong, revoked or has expired, or its device was removed"))
	}
	return found, err
}

func (s *Server) findAgent(ctx context.Context, secret string) (visitor, error) {
	token, err := s.Access.FindToken(ctx, secret)
	if err != nil {
		return visitor{}, err
	}
	if s.Access.NeedsUseRecorded(token.LastUsed) {
		s.recordUse(ctx, &s.usesOfTokens, token.Name, s.Access.RecordUse)
	}
	return visitor{level: levelOf(token.Access), viewer: token.Viewer(), token: token}, nil
}

// findDevice returns a visitor without a viewer, so that only the calls for sync give a device notes: see viewerForSync.
func (s *Server) findDevice(ctx context.Context, secret string) (visitor, error) {
	found, err := s.Access.FindDevice(ctx, secret)
	if err != nil {
		return visitor{}, err
	}
	if s.Access.NeedsUseRecorded(found.LastUsed) {
		s.recordUse(ctx, &s.usesOfDevices, found.ID, s.Access.RecordDeviceUse)
	}
	return visitor{level: device, device: found}, nil
}

// countWrongSecret returns the refusal, or that there were too many. The right token always works: nobody can guess one, so it would only
// lock out the agents that share an address with someone who tries.
func (s *Server) countWrongSecret(r *http.Request, refusal error) error {
	if wait := s.secrets.use(s.senderOf(r)); wait > 0 {
		return tooManyAttempts(wait)
	}
	return refusal
}

func isChange(r *http.Request) bool {
	return r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
}

// senderOf returns the address of the visitor, for counting attempts only. With IPv6 it is the network, since one visitor has
// many addresses.
func (s *Server) senderOf(r *http.Request) netip.Prefix {
	address := connectedAddress(r)
	forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	// Each proxy adds the address that it saw at the end. What comes before the last trusted one can be invented.
	for position := len(forwarded) - 1; position >= 0 && s.trustedProxy.Contains(address); position-- {
		previous, err := netip.ParseAddr(strings.TrimSpace(forwarded[position]))
		if err != nil {
			break
		}
		address = previous.Unmap().WithZone("")
	}
	const networkOfVisitor = 64
	network, _ := address.Prefix(min(address.BitLen(), networkOfVisitor))
	return network
}

// connectedAddress returns the address at the other end of the connection: that of the visitor, or of the last proxy.
func connectedAddress(r *http.Request) netip.Addr {
	connection, _ := netip.ParseAddrPort(r.RemoteAddr)
	return connection.Addr().Unmap().WithZone("")
}

func (s *Server) sessionCookie(secret string, expires time.Time) *http.Cookie {
	return &http.Cookie{Name: s.site.cookieName, Value: secret, Path: "/", Expires: expires,
		HttpOnly: true, Secure: s.site.isSecure, SameSite: http.SameSiteStrictMode}
}

func (s *Server) endCookie(w http.ResponseWriter) {
	cookie := s.sessionCookie("", time.Time{})
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
}

func retryAfterHeader(wait time.Duration) string { return strconv.Itoa(seconds(wait)) }
