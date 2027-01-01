package server

import (
	"bytes"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// route is one call: its address, who may use it, and what it does.
type route struct {
	method, path string
	who          level
	query        []string // The parameters that it takes.
	takesBody    bool
	isLong       bool // It may work for much longer than others.
	isPage       bool // A browser opens it. What follows ? in its address is for the script of the page.
	movesFile    bool // It moves the content of a file for a device.
	run          func(*request) error
}

func (r route) pattern() string { return r.method + " " + r.path }

func (r route) with(query ...string) route { r.query = query; return r }

func (r route) long() route { r.isLong = true; return r }

const (
	get    = http.MethodGet
	post   = http.MethodPost
	put    = http.MethodPut
	patch  = http.MethodPatch
	remove = http.MethodDelete
)

var pageParameters = []string{"limit", "offset"}

// repeatedParameter is the only one that can be given more than once.
const repeatedParameter = "property"

// routes is everything that the server answers. docs/api.md describes it, and a test compares the two.
var routes = []route{
	page("/{$}"),
	page("/notes"),
	page("/notes/{id}"),
	page("/notes/{id}/history"),
	page("/notes/{id}/graph"),
	page("/inbox"),
	page("/trash"),
	page("/conflicts"),
	page("/conflicts/{id}"),
	page("/settings"),
	page("/schema"),
	page("/schema/history"),
	page("/problems"),
	{method: get, path: "/assets/{name...}", who: anyone, run: sendAsset},
	{method: get, path: "/static/{name...}", who: anyone, run: sendStatic},
	{method: get, path: "/healthz", who: anyone, run: reply(func(*request) (any, error) { return map[string]bool{"ok": true}, nil })},
	{method: get, path: "/login", who: anyone, query: []string{"code"}, run: logInByLink},
	withBody(post, "/api/v2/login", anyone, small, logInByPassword),

	withBody(post, "/api/v2/pair", anyone, small, pairDevice),

	{method: get, path: "/api/v2/me", who: reader, run: reply(tellCaller)},
	{method: get, path: "/api/v2/limits", who: reader, run: reply(tellLimits)},

	{method: get, path: "/api/v2/notes", who: reader, query: append([]string{"title", "kind", "type", "tag", repeatedParameter, "order"}, pageParameters...), run: reply(inTurn(listNotes))},
	withBody(post, "/api/v2/notes", appender, large, createNote),
	{method: get, path: "/api/v2/resolve", who: reader, query: []string{"title"}, run: reply(inTurn(resolveTitle))},
	{method: get, path: "/api/v2/notes/{id}", who: reader, run: reply(readNote)},
	withBody(patch, "/api/v2/notes/{id}", writer, large, editNote),
	{method: remove, path: "/api/v2/notes/{id}", who: writer, query: []string{"from"}, run: reply(deleteNote)},
	withBody(post, "/api/v2/notes/{id}/append", appender, large, appendToNote),
	withBody(post, "/api/v2/notes/{id}/restore", writer, small, restoreNote),
	withBody(post, "/api/v2/notes/{id}/revert", writer, small, revertNote),
	withBody(post, "/api/v2/notes/{id}/hide", owner, small, hideNote(true)),
	withBody(post, "/api/v2/notes/{id}/unhide", owner, small, hideNote(false)),
	withBody(post, "/api/v2/notes/{id}/purge", owner, small, purgeNote),
	withBody(post, "/api/v2/notes/{id}/consulted", owner, small, consultNote),
	{method: get, path: "/api/v2/consulted", who: owner, query: pageParameters, run: reply(inTurn(listConsulted))},
	{method: get, path: "/api/v2/notes/{id}/links", who: reader, query: pageParameters, run: reply(inTurn(listLinks))},
	{method: get, path: "/api/v2/notes/{id}/backlinks", who: reader, query: pageParameters, run: reply(inTurn(listBacklinks))},
	{method: get, path: "/api/v2/notes/{id}/graph", who: reader, query: []string{"depth", "direction"}, run: reply(inTurn(showGraph))},
	{method: get, path: "/api/v2/notes/{id}/revisions", who: reader, query: pageParameters, run: reply(inTurn(listRevisions))},
	{method: get, path: "/api/v2/revisions/{revision}", who: reader, run: reply(readRevision)},

	{method: get, path: "/api/v2/search", who: reader, query: append([]string{"q", "kind", "type", "tag", repeatedParameter}, pageParameters...), run: reply(inTurn(search))},
	{method: get, path: "/api/v2/tags", who: reader, query: pageParameters, run: reply(inTurn(listTags))},
	{method: get, path: "/api/v2/kinds", who: reader, query: pageParameters, run: reply(inTurn(listKinds))},
	{method: get, path: "/api/v2/unresolved", who: reader, query: pageParameters, run: reply(inTurn(listUnresolved))},
	{method: get, path: "/api/v2/duplicates", who: reader, query: pageParameters, run: reply(inTurn(listDuplicates))},
	{method: get, path: "/api/v2/trash", who: reader, query: pageParameters, run: reply(inTurn(listTrash))},
	{method: get, path: "/api/v2/conflicts", who: owner, query: append([]string{"note"}, pageParameters...), run: reply(inTurn(listConflicts))},

	{method: get, path: "/api/v2/schema", who: reader, run: reply(inTurn(readSchema))},
	withBody(put, "/api/v2/schema", owner, medium, saveSchema),
	withBody(post, "/api/v2/schema/check", reader, medium, checkSchema).with(pageParameters...),
	withBody(post, "/api/v2/schema/types/rename", owner, small, renameInSchema((*notes.Notebook).RenameType)).long(),
	withBody(post, "/api/v2/schema/properties/rename", owner, small, renameInSchema((*notes.Notebook).RenameProperty)).long(),
	{method: get, path: "/api/v2/schema/revisions", who: owner, query: pageParameters, run: reply(inTurn(listSchemaRevisions))},
	{method: get, path: "/api/v2/schema/revisions/{revision}", who: owner, run: reply(readSchemaRevision)},
	{method: get, path: "/api/v2/problems", who: reader, query: pageParameters, run: reply(inTurn(listProblems))},
	withBody(post, "/api/v2/today", appender, small, openToday),

	{method: get, path: "/api/v2/inbox", who: reader, query: pageParameters, run: reply(inTurn(listInbox))},
	withBody(post, "/api/v2/inbox", appender, large, addToInbox),

	{method: post, path: "/api/v2/attachments", who: appender, takesBody: true, isLong: true, run: reply(upload)},
	{method: get, path: "/api/v2/attachments/{hash}", who: reader, run: reply(describeAttachment)},
	{method: get, path: "/api/v2/attachments/{hash}/content", who: reader, isLong: true, run: sendAttachment},
	withBody(post, "/api/v2/attachments/clean", owner, small, cleanAttachments),

	{method: get, path: "/api/v2/sessions", who: owner, query: pageParameters, run: reply(listSessions)},
	{method: remove, path: "/api/v2/sessions", who: owner, run: reply(endSessions)},
	{method: remove, path: "/api/v2/sessions/{session}", who: owner, run: reply(endSession)},
	{method: get, path: "/api/v2/tokens", who: owner, query: pageParameters, run: reply(listTokens)},
	withBody(post, "/api/v2/tokens", owner, small, createToken),
	withBody(post, "/api/v2/tokens/revoke", owner, small, revokeToken),
	{method: get, path: "/api/v2/devices", who: owner, query: pageParameters, run: reply(listDevices)},
	withBody(post, "/api/v2/devices/code", owner, small, makePairingCode),
	{method: remove, path: "/api/v2/devices/{device}", who: owner, run: reply(removeDevice)},
	{method: get, path: "/api/v2/status", who: owner, run: reply(showStatus)},
	{method: get, path: "/api/v2/connection", who: owner, run: reply(inTurn(showConnection))},
	withBody(post, "/api/v2/connection/sync", owner, small, syncNow),
	withBody(post, "/api/v2/pages/here", owner, small, pageIsHere),
	withBody(post, "/api/v2/pages/gone", owner, small, pageIsGone),
	{method: get, path: "/api/v2/check", who: owner, isLong: true, run: reply(checkNotes)},

	// The only call that stays at /api/v1: devices of every version ask here first, and learn whether they fit the server.
	{method: get, path: "/api/v1/sync", who: device, run: reply(describeSync)},
	{method: get, path: "/api/v2/sync/changes", who: device, query: []string{"after", "proof", "limit"}, run: reply(listChanges)},
	withRevisions("/api/v2/sync/read", medium, readRevisions),
	withRevisions("/api/v2/sync/push", huge, pushNotes),
	withBody(post, "/api/v2/sync/files/missing", device, medium, listMissingFiles),
	{method: post, path: "/api/v2/sync/files", who: device, takesBody: true, isLong: true, movesFile: true, run: reply(receiveFile)},
	{method: get, path: "/api/v2/sync/files/{hash}", who: device, isLong: true, movesFile: true, run: sendFile},
}

// page returns the route of a page. The page itself holds nothing secret: its script asks for the notes, and for the login.
func page(path string) route {
	return route{method: get, path: path, who: anyone, isPage: true, run: openPage}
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

type bodySize int

const (
	small  bodySize = iota
	medium          // It can name many notes.
	large           // It can hold a note.
	huge            // It can hold every note, however its text is escaped.
)

func (l limits) of(size bodySize) int64 {
	return [...]int64{small: l.smallJSONSize, medium: l.mediumJSONSize, large: l.jsonSize, huge: l.hugeJSONSize}[size]
}

// withBody returns a route that takes a JSON object. An empty body is an empty object.
func withBody[Body any](method, path string, who level, size bodySize, call func(*request, Body) (any, error)) route {
	return route{method: method, path: path, who: who, takesBody: true, run: reply(func(q *request) (any, error) {
		weight, parse, err := receiveObject[Body](q, size)
		if err != nil {
			return nil, err
		}
		if q.route.who != anyone && q.ContentLength != 0 { // The session, the token or the device can have ended while the body came.
			if err := q.admit(); err != nil {
				return nil, err
			}
		}
		var document any
		// Reading and saving a large note takes several times its size in memory.
		err = q.oneAtATime(weight, func() error {
			body, err := parse()
			if err != nil {
				return err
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
	source := http.MaxBytesReader(q.answer, q.Body, limit)
	if q.route.isLong {
		source = &uploadReader{request: q, end: time.Now().Add(q.server.limits.transfer), source: source}
	} else {
		q.limitReading(q.server.limits.json)
	}
	var text []byte
	var err error
	if q.ContentLength > 0 { // Without the copies that a growing buffer leaves behind.
		text = make([]byte, q.ContentLength)
		_, err = io.ReadFull(source, text)
	} else {
		text, err = io.ReadAll(source)
	}
	if err != nil {
		return nil, bodyFailure(err)
	}
	q.bodyIsRead()
	q.bodyLength = len(text)
	if len(bytes.TrimSpace(text)) == 0 {
		return []byte("{}"), nil
	}
	return text, nil
}

func tooLarge(limit int64) error {
	return failed(exchange.KindOverLimit, "the body of this call can have at most %d bytes", limit)
}
