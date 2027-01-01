// Package notes holds every rule about notes: what a note is, who may see and change it, how titles, links and tags
// work, search, history, trash and attachments. The command line, the HTTP API and sync call it and add no rules.
//
// It keeps everything in an internal/store database. Each call is one transaction, except for the content of
// attachments, which is moved in pieces. Every change to a note adds a revision that holds the note in full.
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/turns"
)

var (
	// ErrNotFound means that there is no such note, revision or attachment, or that the viewer may not know of it.
	// The two cases look the same.
	ErrNotFound = errors.New("not found")
	// ErrConflict means that the note has changed since the revision that an edit started from.
	// The error is a *ConflictError, which holds the current note.
	ErrConflict = errors.New("the note has changed since the revision that this edit started from")
	// ErrTitleTaken means that another live note has the title. The error is a *TitleTakenError, which names that note.
	ErrTitleTaken = errors.New("another note has this title")
	// ErrInTrash means that the note must be restored before it can be changed.
	ErrInTrash = errors.New("the note is in the trash")
	// ErrNotInTrash means that only a note in the trash can be restored or purged.
	ErrNotInTrash = errors.New("the note is not in the trash")
	// ErrTooSlow means that finding the answer was given up. It says nothing about why: that could tell an agent of hidden notes.
	ErrTooSlow = errors.New("finding this takes too long, so it was given up")
	// ErrBadID means that an id that the caller has made is taken, or has another form than the ids of this package.
	ErrBadID = errors.New("this id cannot be used")
	// ErrBadImport means that the id or the dates of an imported note cannot be used.
	ErrBadImport = errors.New("not a valid note to import")
)

// ConflictError refuses an edit that started from an older revision. It matches ErrConflict.
type ConflictError struct {
	// Current is the note as it is now, with the revision to start from again.
	Current Note
}

func (e *ConflictError) Error() string {
	message := ErrConflict.Error()
	if e.Current.ID == SchemaID {
		message = "the schema has changed since the revision that this change started from"
	}
	return fmt.Sprintf("%s (the current revision is %s)", message, e.Current.RevisionID)
}

// Unwrap makes errors.Is(err, ErrConflict) true.
func (e *ConflictError) Unwrap() error { return ErrConflict }

// TitleTakenError refuses a title that another live note has. It matches ErrTitleTaken.
type TitleTakenError struct {
	Title string
	// HolderID is the note that has the title. The viewer may see it: see Notebook.Create.
	HolderID string
}

func (e *TitleTakenError) Error() string {
	return fmt.Sprintf("%v: %q is the title of note %s", ErrTitleTaken, Shorten(e.Title), e.HolderID)
}

// Unwrap makes errors.Is(err, ErrTitleTaken) true.
func (e *TitleTakenError) Unwrap() error { return ErrTitleTaken }

// Content is what the user writes in a note.
type Content struct {
	// Title should be unique among live notes, ignoring case: see EqualTitles. The spaces around it are removed.
	Title string
	// Kind is one of the kinds above, or another word in an old note. Empty means KindInbox.
	Kind string
	// Body is Markdown, kept byte for byte.
	Body string
	// Aliases are other titles that links can use. A rename adds the old title.
	Aliases []string
	// Properties are typed values about the note.
	Properties Properties
}

func (c Content) equal(other Content) bool {
	return c.Title == other.Title && c.Kind == other.Kind && c.Body == other.Body &&
		slices.Equal(c.Aliases, other.Aliases) && c.Properties == other.Properties
}

// Summary identifies a note in a list.
type Summary struct {
	ID    string
	Title string
	Kind  string
	// Hidden notes are never shown to agents.
	Hidden  bool
	Created time.Time
	Updated time.Time
	// Deleted is the zero time unless the note is in the trash.
	Deleted time.Time
}

// Note is a note in full.
type Note struct {
	Summary
	// RevisionID names the current revision. An edit must give it back.
	RevisionID string
	Body       string
	Aliases    []string
	Properties Properties
}

// InTrash tells whether the note is deleted.
func (n Note) InTrash() bool { return !n.Deleted.IsZero() }

func (n Note) content() Content {
	return Content{Title: n.Title, Kind: n.Kind, Body: n.Body, Aliases: n.Aliases, Properties: n.Properties}
}

func (n Note) state() state {
	return state{Content: n.content(), hidden: n.Hidden, deleted: n.InTrash()}
}

// Notebook gives access to the notes in a database. It is safe for concurrent use.
type Notebook struct {
	store *store.Store
	now   func() time.Time
	// derivedVersion is the version of the rules of this program for derived data.
	derivedVersion string
	// agentChanges keeps the changes of agents from filling the queue at the database, where the owner waits too. Then no more than
	// one of them is ever before a change of the owner.
	agentChanges *turns.Queue
}

// New returns the notes of an open database. The caller still closes the database.
//
// If another version of knoten computed search, links and tags in another way, they are first computed again, which can
// take a while. Other programs can work meanwhile. Notes that are too damaged for this are left to Check.
func New(ctx context.Context, database *store.Store) (*Notebook, error) {
	return openVersion(ctx, database, derivedVersion)
}

func openVersion(ctx context.Context, database *store.Store, version string) (*Notebook, error) {
	notebook := &Notebook{store: database, now: time.Now, derivedVersion: version, agentChanges: turns.NewQueue(1)}
	if _, err := notebook.deriveOutdated(ctx); err != nil {
		return nil, fmt.Errorf("update search, links and tags: %w", err)
	}
	return notebook, nil
}

// session is one transaction on behalf of one viewer. It lives as long as one call of a Notebook method.
type session struct {
	ctx         context.Context
	transaction *sql.Tx
	viewer      Viewer
	now         int64
	version     string   // Of the rules for derived data.
	reading     *reading // Of the last content that was read.
	prepared    map[string]*sql.Stmt
}

func (n *Notebook) read(ctx context.Context, viewer Viewer, use func(*session) error) error {
	if err := viewer.require(agentReading); err != nil {
		return err
	}
	return n.store.Read(ctx, func(transaction *sql.Tx) error {
		return use(n.session(ctx, transaction, viewer, nil))
	})
}

// longestSearch is how long readBriefly works. Only tests change it.
var longestSearch = time.Minute

// readBriefly is read for what follows links, or reads many notes. No count of notes, links or aliases tells how long that
// takes, and anyone who can write notes can make it slow. It returns ErrTooSlow rather than a part of the answer.
//
// A caller that keeps others waiting can set an earlier end, with context.WithTimeoutCause and ErrTooSlow.
func (n *Notebook) readBriefly(ctx context.Context, viewer Viewer, use func(*session) error) error {
	limited, cancel := context.WithTimeoutCause(ctx, longestSearch, ErrTooSlow)
	defer cancel()
	err := n.read(limited, viewer, use)
	if err != nil && context.Cause(limited) == ErrTooSlow {
		return ErrTooSlow
	}
	return err
}

// agentPatience is how long a change of an agent waits for those of other agents. Only tests change it.
var agentPatience = 30 * time.Second

func (n *Notebook) write(ctx context.Context, viewer Viewer, needed role, change func(*session) error) error {
	return n.writeReading(ctx, viewer, needed, nil, change)
}

// writeReading is write for a change that will probably save the content of this reading.
func (n *Notebook) writeReading(ctx context.Context, viewer Viewer, needed role, ready *reading, change func(*session) error) error {
	if err := viewer.require(needed); err != nil {
		return err
	}
	if !viewer.isOwner() {
		done, err := n.agentChanges.Take(ctx, viewer.name, agentPatience)
		if err != nil {
			return err
		}
		defer done()
	}
	return n.store.Write(ctx, func(transaction *sql.Tx) error {
		return change(n.session(ctx, transaction, viewer, ready))
	})
}

func (n *Notebook) session(ctx context.Context, transaction *sql.Tx, viewer Viewer, ready *reading) *session {
	return &session{ctx, transaction, viewer, n.now().UnixMilli(), n.derivedVersion, ready, map[string]*sql.Stmt{}}
}

// mostPrepared is how many statements a session keeps. Each one needs memory of the connection.
const mostPrepared = 64

// prepare keeps the statement until the transaction ends, because one that changes many notes needs the same ones for each. It returns
// nil for what cannot be kept. A statement has one result at a time, so eachRow, whose callers can ask anything meanwhile, does not use it.
func (s *session) prepare(statement string) *sql.Stmt {
	kept := s.prepared[statement]
	if kept != nil || len(s.prepared) == mostPrepared {
		return kept
	}
	kept, err := s.transaction.PrepareContext(s.ctx, statement)
	if err != nil {
		return nil // Running it returns the error.
	}
	s.prepared[statement] = kept
	return kept
}

func (s *session) execute(statement string, arguments ...any) (err error) {
	if prepared := s.prepare(statement); prepared != nil {
		_, err = prepared.ExecContext(s.ctx, arguments...)
	} else {
		_, err = s.transaction.ExecContext(s.ctx, statement, arguments...)
	}
	return err
}

// executeEach runs one statement count times.
func (s *session) executeEach(count int, statement string, arguments func(position int) []any) error {
	for position := range count {
		if err := s.execute(statement, arguments(position)...); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) queryRow(query string, arguments ...any) *sql.Row {
	if prepared := s.prepare(query); prepared != nil {
		return prepared.QueryRowContext(s.ctx, arguments...)
	}
	return s.transaction.QueryRowContext(s.ctx, query, arguments...)
}

// scanner is one row of a result.
type scanner interface {
	Scan(...any) error
}

// queryAll returns what read makes of each row. The result is never nil, so that it becomes an empty JSON list. read must not run the same
// statement again: a statement that is kept has one result at a time.
func queryAll[T any](s *session, read func(scanner) (T, error), query string, arguments ...any) ([]T, error) {
	var rows *sql.Rows
	var err error
	if prepared := s.prepare(query); prepared != nil {
		rows, err = prepared.QueryContext(s.ctx, arguments...)
	} else {
		rows, err = s.transaction.QueryContext(s.ctx, query, arguments...)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := []T{}
	for rows.Next() {
		value, err := read(rows)
		if err != nil {
			return nil, err
		}
		found = append(found, value)
	}
	return found, rows.Err()
}

// eachRow gives the rows to use one at a time, until it returns false.
func (s *session) eachRow(use func(scanner) (goOn bool, err error), query string, arguments ...any) error {
	rows, err := s.transaction.QueryContext(s.ctx, query, arguments...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if goOn, err := use(rows); err != nil || !goOn {
			return err
		}
	}
	return rows.Err()
}

// jsonList is for json_each. An empty list must not become null, which has one row there.
func jsonList[T any](values []T) (string, error) {
	if len(values) == 0 {
		return "[]", nil
	}
	list, err := json.Marshal(values)
	return string(list), err
}

func scanText(row scanner) (text string, err error) {
	err = row.Scan(&text)
	return text, err
}

// summaryColumns are what scanSummary reads, from notes under the alias n.
const summaryColumns = `n.id, n.title, n.kind, n.hidden, n.created_at, n.updated_at, n.deleted_at`

func scanSummary(row scanner, more ...any) (Summary, error) {
	var summary Summary
	var created, updated int64
	var deleted sql.NullInt64
	err := row.Scan(append([]any{&summary.ID, &summary.Title, &summary.Kind, &summary.Hidden, &created, &updated, &deleted}, more...)...)
	summary.Created, summary.Updated = timeFrom(created), timeFrom(updated)
	if deleted.Valid {
		summary.Deleted = timeFrom(deleted.Int64)
	}
	return summary, err
}

func timeFrom(milliseconds int64) time.Time { return time.UnixMilli(milliseconds).UTC() }

const noteColumns = summaryColumns + `, n.revision_id, n.body, n.aliases, n.properties, n.number`

// scanNote also returns the number of the note in this database.
func scanNote(row scanner) (note Note, number int64, err error) {
	var aliases, properties string
	note.Summary, err = scanSummary(row, &note.RevisionID, &note.Body, &aliases, &properties, &number)
	if err != nil {
		return Note{}, 0, err
	}
	note.Properties = storedProperties(properties)
	if note.Aliases, err = readAliases(aliases, "note "+note.ID); err != nil {
		return Note{}, 0, err
	}
	return note, number, nil
}

// load returns a note that the viewer may see, in the trash or not.
func (s *session) load(id string) (note Note, number int64, err error) {
	return s.loadIf(id, s.viewer.sees("n"))
}

// loadAny also returns a hidden note and the one with the schema. It is for what keeps the database in order, not for an answer.
func (s *session) loadAny(id string) (note Note, number int64, err error) {
	return s.loadIf(id, "true")
}

func (s *session) loadIf(id, condition string) (note Note, number int64, err error) {
	note, number, err = scanNote(s.queryRow(`SELECT `+noteColumns+` FROM notes n WHERE n.id = ? AND `+condition, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, 0, fmt.Errorf("note %s: %w", Shorten(id), ErrNotFound)
	}
	return note, number, err
}

// findByTitle returns the note that a link with this title leads to.
func (s *session) findByTitle(title string) (Note, error) {
	note, _, err := scanNote(s.queryRow(`SELECT `+noteColumns+` FROM notes n WHERE n.number = `+s.viewer.resolved("?1"), titleKey(title)))
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, fmt.Errorf("a note named %q: %w", Shorten(title), ErrNotFound)
	}
	return note, err
}

// locate returns the number of a note that the viewer may see, without reading its content.
func (s *session) locate(id string) (number int64, err error) {
	err = s.queryRow(`SELECT n.number FROM notes n WHERE n.id = ? AND `+s.viewer.sees("n"), id).Scan(&number)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("note %s: %w", Shorten(id), ErrNotFound)
	}
	return number, err
}
