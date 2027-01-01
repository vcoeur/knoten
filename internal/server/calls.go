package server

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

const maxPageSize = 200

// oneAtATime does the work alone if it is about a large note, because each one needs much memory. Whoever had to wait is admitted again.
func (q *request) oneAtATime(size int64, work func() error) error {
	if size <= q.server.limits.largeNote || q.hasTurn {
		return work()
	}
	done, err := q.server.largeNotes.Take(q.Context(), q.visitor.turnName(), q.server.limits.turn)
	if err != nil {
		return err
	}
	defer done()
	if q.route.who != anyone {
		if err := q.admit(); err != nil { // The token can have been revoked while the request waited, or the device removed.
			return err
		}
	}
	q.hasTurn = true
	defer func() { q.hasTurn = false }()
	return work()
}

const (
	// mostValues is for a JSON body that holds a note. Properties of 1 MB can have 700,000.
	mostValues = 750_000
	// mostSyncValues is lower, because the largest values are revisions. 4 MB of them have fewer than 300,000, see SharedRevision.size.
	mostSyncValues = 400_000
	// sizeOfValue is about how many bytes of memory a value in a JSON body needs, however short it is.
	sizeOfValue = 100
)

// receiveObject reads the JSON body of a request. All such bodies come this way, and none is read before its shape is checked. weight is
// about how much memory the body needs. parse needs several times that, so it belongs in oneAtATime. It works once.
//
// The most memory that a body of B bytes needs at one moment: B for itself, 3 B for the copy that the JSON reader makes and enlarges, B for
// all texts that come out, and 600 bytes for each value, which is a whole revision at worst. With 68 MB and 400,000 values that is about
// 600 MB, and what Go has not cleared away yet comes on top. After parse, only what came out is left. What an answer or a message
// repeats is short, because CheckShape refuses every other long text.
func receiveObject[Body any](q *request, limit bodySize) (weight int64, parse func() (Body, error), err error) {
	text, err := q.readBody(q.server.limits.of(limit))
	if err != nil {
		return 0, nil, err
	}
	most := mostValues
	if q.route.who == device {
		most = mostSyncValues
	}
	count, err := exchange.CheckShape[Body](text, most)
	if err != nil {
		return 0, nil, err
	}
	return int64(max(len(text), count*sizeOfValue)), func() (Body, error) {
		body, err := exchange.Parse[Body](text)
		text = nil // The work that follows needs the memory.
		if err != nil {
			err = failed(exchange.KindInvalid, "the body cannot be read: %w", err)
		}
		return body, err
	}, nil
}

// inTurn is for calls that read more than one note or revision. The turn ends before the answer is sent, however slowly it is read.
func inTurn(call func(*request) (any, error)) func(*request) (any, error) {
	return func(q *request) (any, error) {
		done, err := q.server.searches.Take(q.Context(), q.visitor.turnName(), q.server.limits.turn)
		if err != nil {
			return nil, err
		}
		defer done()
		if q.visitor.isOwner() {
			return call(q)
		}
		ctx, cancel := context.WithTimeoutCause(q.Context(), q.server.limits.agentSearch, notes.ErrTooSlow)
		defer cancel()
		limited := *q
		limited.Request = q.WithContext(ctx)
		document, err := call(&limited)
		if err != nil && context.Cause(ctx) == notes.ErrTooSlow {
			err = notes.ErrTooSlow
		}
		return document, err
	}
}

// id is lowercase in the database.
func (q *request) id() string { return strings.ToLower(q.PathValue("id")) }

func (q *request) notes() *notes.Notebook { return q.server.Notes }

func (q *request) number(name string, usual, least, most int) (int, error) {
	text := q.query.Get(name)
	if text == "" {
		return usual, nil
	}
	number, err := strconv.Atoi(text)
	if err != nil || number < least || number > most {
		return 0, failed(exchange.KindUsage, "%s must be a whole number from %d to %d", name, least, most)
	}
	return number, nil
}

func (q *request) page() (page notes.Page, err error) {
	if page.Limit, err = q.number("limit", notes.UsualPageSize, 1, maxPageSize); err != nil {
		return page, err
	}
	const highest = 1_000_000_000
	page.Offset, err = q.number("offset", 0, 0, highest)
	return page, err
}

// pageOf describes a part of a complete list. It is only for lists that cannot fill the memory.
func pageOf[From, To any](q *request, items []From, err error, describe func(From) To) (any, error) {
	if err != nil {
		return nil, err
	}
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	start := min(page.Offset, len(items))
	list := exchange.ListOf(items[start:min(start+page.Limit, len(items))], describe)
	list.Total = len(items)
	return list, nil
}

func (q *request) filter() (notes.Filter, error) {
	filter := notes.Filter{Kind: q.query.Get("kind"), Type: q.query.Get("type"), Tag: q.query.Get("tag")}
	for _, given := range q.query[repeatedParameter] {
		property, err := exchange.PropertyFilter(given)
		if err != nil {
			return filter, failed(exchange.KindUsage, "%s: %w", repeatedParameter, err)
		}
		filter.Properties = append(filter.Properties, property)
	}
	return filter, nil
}

// revision is uppercase in the database.
func (q *request) revision() string { return strings.ToUpper(q.PathValue("revision")) }

type caller struct {
	Agent   *string          `json:"agent"` // Nil for the owner.
	Access  string           `json:"access"`
	Expires *exchange.Moment `json:"expires"` // When the session or the token ends. Nil if it does not.
}

func tellCaller(q *request) (any, error) {
	document := caller{Access: "owner"}
	expires := q.visitor.session.Expires
	if !q.visitor.isOwner() {
		document.Agent, document.Access, expires = &q.visitor.token.Name, q.visitor.token.Access.String(), q.visitor.token.Expires
	}
	if !expires.IsZero() {
		moment := exchange.Moment(expires)
		document.Expires = &moment
	}
	return document, nil
}

func tellLimits(q *request) (any, error) {
	limits := exchange.Limits()
	limits["page_results"], limits["json_bytes"], limits["upload_bytes"] = maxPageSize, int(q.server.limits.jsonSize), int(q.server.MaxUpload)
	return limits, nil
}

func listNotes(q *request) (any, error) {
	if q.query.Has("title") {
		if len(q.query) > 1 {
			return nil, failed(exchange.KindUsage, "title finds one note, so it cannot be used with other parameters")
		}
		return findByTitle(q)
	}
	page, pageErr := q.page()
	filter, filterErr := q.filter()
	if err := errors.Join(pageErr, filterErr); err != nil {
		return nil, err
	}
	list := q.notes().List
	switch q.query.Get("order") {
	case "", "updated":
	case "created":
		list = q.notes().ListByCreation
	default:
		return nil, failed(exchange.KindUsage, "order must be updated or created")
	}
	found, err := list(q.Context(), q.visitor.viewer, filter, page)
	return exchange.NewPage(found.Notes, found.Total), err
}

// resolveTitle tells where a link leads. Unlike a list with a title, it is no error if that is nowhere.
func resolveTitle(q *request) (any, error) {
	found, err := q.notes().Resolve(q.Context(), q.visitor.viewer, q.query.Get("title"))
	if errors.Is(err, notes.ErrNotFound) || errors.Is(err, notes.ErrBadTitle) || errors.Is(err, notes.ErrTooLong) {
		return exchange.Resolved{}, nil
	}
	if err != nil {
		return nil, err
	}
	summary := exchange.NewSummary(found)
	return exchange.Resolved{Note: &summary}, nil
}

func findByTitle(q *request) (any, error) {
	title := q.query.Get("title")
	found, err := q.notes().Resolve(q.Context(), q.visitor.viewer, title)
	if err == nil {
		return exchange.NewPage([]notes.Summary{found}, 1), nil
	}
	if !errors.Is(err, notes.ErrNotFound) {
		return nil, err
	}
	inTrash, trashErr := q.notes().ResolveTrashed(q.Context(), q.visitor.viewer, title)
	similar, similarErr := q.notes().CloseTitles(q.Context(), q.visitor.viewer, title)
	if err := errors.Join(trashErr, similarErr); err != nil {
		return nil, err
	}
	hints := map[string]any{"close_titles": exchange.ListOf(similar, exchange.NewCandidate).Data}
	if len(inTrash) > 0 {
		hints["in_trash"] = exchange.ListOf(inTrash, exchange.NewCandidate).Data
	}
	return nil, &failure{cause: err, details: hints}
}

func createNote(q *request, body exchange.NewNoteRequest) (any, error) {
	return saved(q.notes().Create(q.Context(), q.visitor.viewer, body.Content(), body.Hidden))("")
}

// saved takes the result of a change, then the revision before it.
func saved(note notes.Note, err error) func(before string) (any, error) {
	return func(before string) (any, error) {
		if err != nil {
			return nil, err
		}
		return exchange.NewSaved(note, before), nil
	}
}

func readNote(q *request) (document any, err error) {
	size, err := q.notes().Size(q.Context(), q.visitor.viewer, q.id())
	if err != nil {
		return nil, err
	}
	err = q.oneAtATime(size, func() error {
		note, err := q.notes().Get(q.Context(), q.visitor.viewer, q.id())
		if err != nil {
			return err
		}
		document, err = encode(exchange.NewNote(note))
		return err
	})
	return document, err
}

// encode turns a large document into JSON while it still has its turn.
func encode(document any) (encoded, error) {
	text, err := exchange.Encode(document)
	return encoded(text), err
}

// change reads the note of the request and changes it. Without from, the change starts from the note as it is now.
func (q *request) change(from string, change func(note notes.Note, from string) (notes.Note, error)) (document any, err error) {
	size, err := q.notes().Size(q.Context(), q.visitor.viewer, q.id())
	if err != nil {
		return nil, err
	}
	err = q.oneAtATime(size, func() error {
		note, err := q.notes().Get(q.Context(), q.visitor.viewer, q.id())
		if err != nil {
			return err
		}
		document, err = saved(change(note, cmp.Or(from, note.RevisionID)))(note.RevisionID)
		return err
	})
	return document, err
}

// editRequest is what the server takes. The command line waits for its answers, so it needs no NewRevision.
type editRequest struct {
	exchange.ChangeRequest
	NewRevision *string `json:"new_revision"`
}

func editNote(q *request, body editRequest) (any, error) {
	if body.NewRevision != nil && !q.visitor.isOwner() { // Before anything is looked up: the note can be hidden by now.
		return nil, failed(exchange.KindForbidden, `only the owner can send "new_revision"`)
	}
	if body.From == "" {
		return nil, failed(exchange.KindUsage, `"from" is needed: the revision of the note that you read. Otherwise the change of someone else could be lost`)
	}
	return q.change(body.From, func(note notes.Note, from string) (notes.Note, error) {
		// If the note has changed since, these are the wrong properties to start from, but then nothing is saved.
		change, err := body.Change(note.Properties)
		if err != nil {
			return notes.Note{}, err
		}
		change.RevisionID = body.NewRevision
		return q.notes().Edit(q.Context(), q.visitor.viewer, note.ID, from, change)
	})
}

type appendRequest struct {
	Body *string `json:"body"`
}

func (appendRequest) LongFields() exchange.LongFields {
	return exchange.LongFields{Level: 1, Most: map[string]int{"body": notes.MaxBodySize}}
}

func appendToNote(q *request, body appendRequest) (any, error) {
	if body.Body == nil {
		return nil, failed(exchange.KindUsage, `"body" is needed: the text to add`)
	}
	return q.change("", func(note notes.Note, _ string) (notes.Note, error) {
		return q.notes().Append(q.Context(), q.visitor.viewer, note.ID, *body.Body)
	})
}

func deleteNote(q *request) (any, error) {
	return q.change(q.query.Get("from"), func(note notes.Note, from string) (notes.Note, error) {
		return q.notes().Delete(q.Context(), q.visitor.viewer, note.ID, from)
	})
}

type restoreRequest struct {
	From  string `json:"from"`
	Title string `json:"title"`
}

func restoreNote(q *request, body restoreRequest) (any, error) {
	return q.change(body.From, func(note notes.Note, from string) (notes.Note, error) {
		return q.notes().Restore(q.Context(), q.visitor.viewer, note.ID, from, body.Title)
	})
}

type revertRequest struct {
	From     string `json:"from"`
	Revision string `json:"revision"`
}

func revertNote(q *request, body revertRequest) (any, error) {
	if body.Revision == "" {
		return nil, failed(exchange.KindUsage, `"revision" is needed: the one to bring back`)
	}
	revision := strings.ToUpper(body.Revision)
	size, err := q.notes().RevisionSize(q.Context(), q.visitor.viewer, revision)
	if err != nil {
		return nil, err
	}
	var document any
	err = q.oneAtATime(size, func() error {
		document, err = q.change(body.From, func(note notes.Note, from string) (notes.Note, error) {
			return q.notes().Revert(q.Context(), q.visitor.viewer, note.ID, from, revision)
		})
		return err
	})
	return document, err
}

type fromRequest struct {
	From string `json:"from"`
}

func hideNote(isHidden bool) func(*request, fromRequest) (any, error) {
	return func(q *request, body fromRequest) (any, error) {
		return q.change(body.From, func(note notes.Note, from string) (notes.Note, error) {
			return q.notes().Edit(q.Context(), q.visitor.viewer, note.ID, from, notes.Change{Hidden: &isHidden})
		})
	}
}

func purgeNote(q *request, body fromRequest) (any, error) {
	_, err := q.change(body.From, func(note notes.Note, from string) (notes.Note, error) {
		return notes.Note{}, q.notes().Purge(q.Context(), q.visitor.viewer, note.ID, from)
	})
	if err != nil {
		return nil, err
	}
	return exchange.Purged{ID: q.id()}, nil
}

func consultNote(q *request, _ emptyRequest) (any, error) {
	return exchange.Consulted{Consulted: true}, q.notes().Consult(q.Context(), q.visitor.viewer, q.id())
}

func listConsulted(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().Consulted(q.Context(), q.visitor.viewer, page)
	return exchange.NewPage(found.Items, found.Total), err
}

func listLinks(q *request) (any, error) {
	links, err := q.notes().Links(q.Context(), q.visitor.viewer, q.id())
	return pageOf(q, links, err, exchange.NewLink)
}

func listBacklinks(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	sources, err := q.notes().Backlinks(q.Context(), q.visitor.viewer, q.id(), page)
	return exchange.NewPage(sources.Notes, sources.Total), err
}

func showGraph(q *request) (any, error) {
	depth, err := q.number("depth", 1, 0, notes.MaxGraphDepth)
	if err != nil {
		return nil, err
	}
	direction := notes.BothDirections
	if q.query.Has("direction") {
		direction = notes.Direction(q.query.Get("direction"))
	}
	if !slices.Contains([]notes.Direction{notes.BothDirections, notes.OutOfNotes, notes.IntoNotes}, direction) {
		return nil, failed(exchange.KindUsage, "direction must be both, out or in")
	}
	graph, err := q.notes().Graph(q.Context(), q.visitor.viewer, q.id(), depth, direction)
	return exchange.NewGraph(graph), err
}

func listRevisions(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().Revisions(q.Context(), q.visitor.viewer, q.id(), page)
	return exchange.NewHistory(found), err
}

func readRevision(q *request) (document any, err error) {
	id := q.revision()
	size, err := q.notes().RevisionSize(q.Context(), q.visitor.viewer, id)
	if err != nil {
		return nil, err
	}
	err = q.oneAtATime(size, func() error {
		revision, err := q.notes().Revision(q.Context(), q.visitor.viewer, id)
		if err != nil {
			return err
		}
		document, err = encode(exchange.NewRevision(revision))
		return err
	})
	return document, err
}

func search(q *request) (any, error) {
	page, pageErr := q.page()
	filter, filterErr := q.filter()
	if err := errors.Join(pageErr, filterErr); err != nil {
		return nil, err
	}
	found, err := q.notes().Search(q.Context(), q.visitor.viewer, q.query.Get("q"), filter, page)
	return exchange.NewSearchResults(found), err
}

func listTags(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	tags, err := q.notes().Tags(q.Context(), q.visitor.viewer, page)
	return exchange.PageOf(tags, exchange.NewTagCount), err
}

func listKinds(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	kinds, err := q.notes().Kinds(q.Context(), q.visitor.viewer, page)
	return exchange.PageOf(kinds, exchange.NewKindCount), err
}

func listUnresolved(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	links, err := q.notes().UnresolvedLinks(q.Context(), q.visitor.viewer, page)
	return exchange.PageOf(links, exchange.NewUnresolvedLink), err
}

func listDuplicates(q *request) (any, error) {
	groups, err := q.notes().EqualTitles(q.Context(), q.visitor.viewer)
	return pageOf(q, groups, err, exchange.NewDuplicate)
}

func listTrash(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().Trash(q.Context(), q.visitor.viewer, page)
	return exchange.NewTrash(found), err
}

func listConflicts(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().OpenConflicts(q.Context(), q.visitor.viewer, strings.ToLower(q.query.Get("note")), page)
	return exchange.PageOf(found, exchange.NewOpenConflict), err
}

func listInbox(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().List(q.Context(), q.visitor.viewer, notes.Inbox, page)
	return exchange.NewPage(found.Notes, found.Total), err
}

type inboxRequest struct {
	Text string  `json:"text"`
	ID   *string `json:"id"`
}

func (inboxRequest) LongFields() exchange.LongFields {
	return exchange.LongFields{Level: 1, Most: map[string]int{"text": notes.MaxBodySize}}
}

func addToInbox(q *request, body inboxRequest) (any, error) {
	subject, isAddress := notes.WebAddressSubject(body.Text)
	if !isAddress {
		subject = body.Text
	}
	if body.ID == nil {
		return saved(q.notes().Capture(q.Context(), q.visitor.viewer, subject, body.Text))("")
	}
	note, isNew, err := q.notes().CaptureAs(q.Context(), q.visitor.viewer, *body.ID, subject, body.Text)
	before := ""
	if !isNew {
		before = note.RevisionID
	}
	return saved(note, err)(before)
}

func showStatus(q *request) (any, error) {
	document := exchange.Status{Database: q.server.Database, Encrypted: q.server.Encrypted, Access: "owner"}
	err := document.Count(q.Context(), q.notes(), q.visitor.viewer)
	return document, err
}

// showConnection is about this database as a device of another server. The calls under /api/v2/sync are for the devices of this one.
func showConnection(q *request) (any, error) {
	if q.server.SyncState == nil {
		return exchange.NotConnected(), nil
	}
	return q.server.SyncState(q.Context())
}

// syncNow answers with the state right after it asked for a sync.
func syncNow(q *request, _ emptyRequest) (any, error) {
	if q.server.SyncNow != nil {
		q.server.SyncNow()
	}
	return inTurn(showConnection)(q)
}

func checkNotes(q *request) (any, error) {
	done, err := q.server.checkingNotes.Take(q.Context(), 0)
	if err != nil {
		return nil, err
	}
	defer done()
	problems, err := q.notes().Check(q.Context(), q.visitor.viewer)
	return exchange.NewHealth(problems), err
}

type emptyRequest struct{}

func cleanAttachments(q *request, _ emptyRequest) (any, error) {
	removed, err := q.notes().RemoveUnusedAttachments(q.Context(), q.visitor.viewer, time.Now().Add(-notes.UsualUnusedAge))
	return exchange.Removed{Removed: removed}, err
}
