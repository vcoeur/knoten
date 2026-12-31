package server

import (
	"errors"
	"net/http"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

type loginRequest struct {
	Password string `json:"password"`
}

func logInByPassword(q *request, body loginRequest) (any, error) {
	s := q.server
	sender := s.senderOf(q.Request)
	// The attempt is counted before the check, so that many at once cannot pass the limit.
	if wait := s.passwords.use(sender); wait > 0 {
		return nil, tooManyAttempts(wait)
	}
	done, err := s.checkingPassword.Take(q.Context(), s.limits.turn)
	if err != nil {
		return nil, err
	}
	defer done()
	var session access.Session
	var secret string
	s.whileOpen(func() {
		if session, secret, err = s.Access.LogIn(q.Context(), body.Password); err == nil {
			s.pages.expect()
		}
	})
	if errors.Is(err, access.ErrDenied) {
		return nil, failed(exchange.KindUnauthorized, "the password is wrong, or none is set")
	}
	if err != nil {
		return nil, err
	}
	s.passwords.succeeded(sender)
	http.SetCookie(q.answer, s.sessionCookie(secret, session.Expires))
	return exchange.NewSession(session, session.ID), nil
}

// logInByLink only works with GET: a program that looks at the address with HEAD must not use up the code.
func logInByLink(q *request) error {
	if !q.query.Has("code") {
		return showPages(q)
	}
	if q.Method != http.MethodGet {
		return failed(exchange.KindUsage, "a login link must be opened with GET")
	}
	var session access.Session
	var secret string
	var err error
	q.server.whileOpen(func() { // Between the end of the link and the first word of its page, nothing else shows that one comes.
		if session, secret, err = q.server.Access.UseLink(q.Context(), q.query.Get("code")); err == nil {
			q.server.pages.expect()
		}
	})
	if errors.Is(err, access.ErrDenied) {
		refusal := q.server.countWrongSecret(q.Request, nil)
		if refusal != nil {
			return refusal
		}
		q.answer.kind = exchange.KindUnauthorized
		if isBuilt, err := q.showStartPage(http.StatusUnauthorized); isBuilt {
			return err // The page says it in the language of the browser.
		}
		q.showPage(http.StatusUnauthorized, "This link does not work", "It was used already, or it is too old. Start <code>knoten serve</code> again to get another one, or <a href=\"/login\">use the password</a>.")
		return nil
	}
	if err != nil {
		return err
	}
	http.SetCookie(q.answer, q.server.sessionCookie(secret, session.Expires))
	q.answer.Header().Set("Location", "/")
	q.answer.WriteHeader(http.StatusSeeOther)
	return nil
}

// showPage must only get texts from this package.
func (q *request) showPage(status int, title, text string) {
	q.server.sendText(q.answer, status, "text/html; charset=utf-8",
		"<!doctype html>\n<html lang=\"en\">\n<meta charset=\"utf-8\">\n<title>"+title+"</title>\n<h1>"+title+"</h1>\n<p>"+text+"</p>\n</html>\n")
}

func listSessions(q *request) (any, error) {
	sessions, err := q.server.Access.Sessions(q.Context(), q.visitor.viewer)
	return pageOf(q, sessions, err, func(session access.Session) exchange.Session {
		return exchange.NewSession(session, q.visitor.session.ID)
	})
}

type ended struct {
	Ended bool `json:"ended"`
}

func endSession(q *request) (any, error) {
	id := q.PathValue("session")
	if err := q.server.Access.EndSession(q.Context(), q.visitor.viewer, id); err != nil {
		return nil, err
	}
	if id == q.visitor.session.ID {
		q.server.endCookie(q.answer)
	}
	return ended{true}, nil
}

func endSessions(q *request) (any, error) {
	if err := q.server.Access.EndSessions(q.Context(), q.visitor.viewer); err != nil {
		return nil, err
	}
	q.server.endCookie(q.answer)
	return ended{true}, nil
}

func listTokens(q *request) (any, error) {
	tokens, err := q.server.Access.Tokens(q.Context(), q.visitor.viewer)
	return pageOf(q, tokens, err, exchange.NewToken)
}

type tokenRequest struct {
	Name    string     `json:"name"`
	Access  string     `json:"access"`
	Expires *time.Time `json:"expires"`
}

func createToken(q *request, body tokenRequest) (any, error) {
	level, _ := notes.AccessNamed(body.Access) // CreateToken refuses an unknown one.
	var expires time.Time
	if body.Expires != nil {
		expires = *body.Expires
	}
	token, secret, err := q.server.Access.CreateToken(q.Context(), q.visitor.viewer, body.Name, level, expires)
	return exchange.CreatedToken{Token: exchange.NewToken(token), Secret: secret}, err
}

type revokeRequest struct {
	Name string `json:"name"`
}

func revokeToken(q *request, body revokeRequest) (any, error) {
	token, err := q.server.Access.RevokeToken(q.Context(), q.visitor.viewer, body.Name)
	return exchange.NewToken(token), err
}
