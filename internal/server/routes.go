package server

import (
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/vcoeur/knoten/internal/exchange"
)

// route is one call: its address, who may use it, and what it does.
type route struct {
	method, path string
	who          level
	query        []string // The parameters that it takes.
	takesBody    bool
	isLong       bool // It may work for much longer than others.
	isPage       bool // A browser opens it. What follows ? in its address is for the script of the page.
	run          func(*request) error
}

func (r route) pattern() string { return r.method + " " + r.path }

const (
	get    = http.MethodGet
	post   = http.MethodPost
	patch  = http.MethodPatch
	remove = http.MethodDelete
)

var pageParameters = []string{"limit", "offset"}

// routes is everything that the server answers. next/api.md describes it, and a test compares the two.
var routes = []route{
	page("/{$}"),
	page("/notes/{id}"),
	page("/notes/{id}/history"),
	page("/notes/{id}/graph"),
	page("/inbox"),
	page("/trash"),
	page("/settings"),
	{method: get, path: "/assets/{name...}", who: anyone, run: sendAsset},
	{method: get, path: "/static/{name...}", who: anyone, run: sendStatic},
	{method: get, path: "/healthz", who: anyone, run: reply(func(*request) (any, error) { return map[string]bool{"ok": true}, nil })},
	{method: get, path: "/login", who: anyone, query: []string{"code"}, run: logInByLink},
	withBody(post, "/api/v1/login", anyone, small, logInByPassword),

	{method: get, path: "/api/v1/me", who: reader, run: reply(tellCaller)},
	{method: get, path: "/api/v1/limits", who: reader, run: reply(tellLimits)},

	{method: get, path: "/api/v1/notes", who: reader, query: append([]string{"title", "kind", "tag"}, pageParameters...), run: reply(listNotes)},
	withBody(post, "/api/v1/notes", appender, large, createNote),
	{method: get, path: "/api/v1/resolve", who: reader, query: []string{"title"}, run: reply(resolveTitle)},
	{method: get, path: "/api/v1/notes/{id}", who: reader, run: reply(readNote)},
	withBody(patch, "/api/v1/notes/{id}", writer, large, editNote),
	{method: remove, path: "/api/v1/notes/{id}", who: writer, query: []string{"from"}, run: reply(deleteNote)},
	withBody(post, "/api/v1/notes/{id}/append", appender, large, appendToNote),
	withBody(post, "/api/v1/notes/{id}/restore", writer, small, restoreNote),
	withBody(post, "/api/v1/notes/{id}/revert", writer, small, revertNote),
	withBody(post, "/api/v1/notes/{id}/hide", owner, small, hideNote(true)),
	withBody(post, "/api/v1/notes/{id}/unhide", owner, small, hideNote(false)),
	withBody(post, "/api/v1/notes/{id}/purge", owner, small, purgeNote),
	{method: get, path: "/api/v1/notes/{id}/links", who: reader, query: pageParameters, run: reply(inTurn(listLinks))},
	{method: get, path: "/api/v1/notes/{id}/backlinks", who: reader, query: pageParameters, run: reply(inTurn(listBacklinks))},
	{method: get, path: "/api/v1/notes/{id}/graph", who: reader, query: []string{"depth", "direction"}, run: reply(inTurn(showGraph))},
	{method: get, path: "/api/v1/notes/{id}/revisions", who: reader, query: pageParameters, run: reply(listRevisions)},
	{method: get, path: "/api/v1/revisions/{revision}", who: reader, run: reply(readRevision)},

	{method: get, path: "/api/v1/search", who: reader, query: append([]string{"q", "kind", "tag"}, pageParameters...), run: reply(inTurn(search))},
	{method: get, path: "/api/v1/tags", who: reader, query: pageParameters, run: reply(inTurn(listTags))},
	{method: get, path: "/api/v1/kinds", who: reader, query: pageParameters, run: reply(listKinds)},
	{method: get, path: "/api/v1/unresolved", who: reader, query: pageParameters, run: reply(inTurn(listUnresolved))},
	{method: get, path: "/api/v1/duplicates", who: reader, query: pageParameters, run: reply(inTurn(listDuplicates))},
	{method: get, path: "/api/v1/trash", who: reader, query: pageParameters, run: reply(listTrash)},

	{method: get, path: "/api/v1/inbox", who: reader, query: pageParameters, run: reply(listInbox)},
	withBody(post, "/api/v1/inbox", appender, large, addToInbox),

	{method: post, path: "/api/v1/attachments", who: appender, takesBody: true, isLong: true, run: reply(upload)},
	{method: get, path: "/api/v1/attachments/{hash}", who: reader, run: reply(describeAttachment)},
	{method: get, path: "/api/v1/attachments/{hash}/content", who: reader, isLong: true, run: sendAttachment},
	withBody(post, "/api/v1/attachments/clean", owner, small, cleanAttachments),

	{method: get, path: "/api/v1/sessions", who: owner, query: pageParameters, run: reply(listSessions)},
	{method: remove, path: "/api/v1/sessions", who: owner, run: reply(endSessions)},
	{method: remove, path: "/api/v1/sessions/{session}", who: owner, run: reply(endSession)},
	{method: get, path: "/api/v1/tokens", who: owner, query: pageParameters, run: reply(listTokens)},
	withBody(post, "/api/v1/tokens", owner, small, createToken),
	withBody(post, "/api/v1/tokens/revoke", owner, small, revokeToken),
	{method: get, path: "/api/v1/status", who: owner, run: reply(showStatus)},
	{method: get, path: "/api/v1/check", who: owner, isLong: true, run: reply(checkNotes)},
}

// page returns the route of a page. The page itself holds nothing secret: its script asks for the notes, and for the login.
func page(path string) route {
	return route{method: get, path: path, who: anyone, isPage: true, run: showPages}
}

// reply sends what a call returns as JSON.
func reply(call func(*request) (any, error)) func(*request) error {
	return func(q *request) error {
		document, err := call(q)
		if err != nil {
			return err
		}
		q.server.send(q.answer, http.StatusOK, document)
		return nil
	}
}

type bodySize bool

const (
	small bodySize = false
	large bodySize = true // It can hold a note.
)

// withBody returns a route that takes a JSON object. An empty body is an empty object.
func withBody[Body any](method, path string, who level, size bodySize, call func(*request, Body) (any, error)) route {
	return route{method: method, path: path, who: who, takesBody: true, run: reply(func(q *request) (any, error) {
		limit := q.server.limits.smallJSONSize
		if size == large {
			limit = q.server.limits.jsonSize
		}
		text, err := q.readBody(limit)
		if err != nil {
			return nil, err
		}
		var document any
		// Reading and saving a large note takes several times its size in memory.
		err = q.oneAtATime(int64(len(text)), func() error {
			body, err := exchange.Parse[Body](text)
			if err != nil {
				return failed(exchange.KindInvalid, "the body cannot be read: %w", err)
			}
			document, err = call(q, body)
			return err
		})
		return document, err
	})}
}

func (q *request) readBody(limit int64) ([]byte, error) {
	if q.ContentLength == 0 {
		q.bodyIsRead()
		return []byte("{}"), nil
	}
	// A page of another site can send other types without asking first.
	if mediaType, _, err := mime.ParseMediaType(q.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		return nil, failed(exchange.KindUsage, "the body must be JSON, with Content-Type: application/json")
	}
	if q.ContentLength > limit {
		return nil, tooLarge(limit)
	}
	q.limitReading(q.server.limits.json)
	text, err := io.ReadAll(http.MaxBytesReader(q.answer, q.Body, limit))
	if err != nil {
		return nil, bodyFailure(err)
	}
	q.bodyIsRead()
	if strings.TrimSpace(string(text)) == "" {
		return []byte("{}"), nil
	}
	return text, nil
}

func tooLarge(limit int64) error {
	return failed(exchange.KindOverLimit, "the body of this call can have at most %d bytes", limit)
}
