package sync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
	"github.com/vcoeur/knoten/internal/store"
)

var cheapPassword = access.Cost{Passes: 1, Memory: 64, Threads: 1}

// check is for a call that must not fail: check(call())(t) returns its value.
func check[T any](value T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

func inJSON(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(text)
}

func openStore(t *testing.T, path string, open func(context.Context, string, store.Key) (*store.Store, error)) *store.Store {
	t.Helper()
	database := check(open(t.Context(), path, store.Key{}))(t)
	t.Cleanup(func() { database.Close() })
	return database
}

// site is a real server that listens on a free port of this computer.
type site struct {
	*testing.T
	path     string
	database *store.Store
	notes    *notes.Notebook
	access   *access.Access
	server   *server.Server
	stop     func() // Stops the server and waits for its end.
}

func newSite(t *testing.T, change ...func(*server.Options)) *site {
	t.Helper()
	s := &site{T: t, path: filepath.Join(t.TempDir(), "server.db")}
	s.serve(openStore(t, s.path, store.Create), "127.0.0.1:0", change...)
	return s
}

func (s *site) serve(database *store.Store, listen string, change ...func(*server.Options)) {
	s.Helper()
	s.database, s.notes, s.access = database, check(notes.New(s.Context(), database))(s.T), access.New(database, cheapPassword)
	options := server.Options{Store: database, Notes: s.notes, Access: s.access, Database: "server.db", Listen: listen,
		MaxUpload: server.UsualMaxUpload, Log: io.Discard}
	for _, apply := range change {
		apply(&options)
	}
	started, err := server.Start(s.Context(), options)
	if err != nil {
		s.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- started.Run(ctx) }()
	s.server = started
	s.stop = sync.OnceFunc(func() {
		cancel()
		if err := <-ended; err != nil {
			s.Errorf("the server ended with %v", err)
		}
	})
	s.Cleanup(s.stop)
}

// backUp copies the database of the server as it is now.
func (s *site) backUp() (backup string) {
	s.Helper()
	backup = filepath.Join(s.TempDir(), "backup.db")
	if err := s.database.Backup(s.Context(), backup); err != nil {
		s.Fatal(err)
	}
	return backup
}

// restore puts the server back to a backup, at the same address.
func (s *site) restore(backup string) {
	s.Helper()
	address := s.server.Address()
	s.stop()
	s.database.Close()
	s.serve(openStore(s.T, backup, store.Open), address)
}

func (s *site) pairingCode() access.PairingCode {
	s.Helper()
	code, _, err := s.access.ReplacePairingCode(s.Context(), notes.Owner(), s.server.URL())
	return check(code, err)(s.T)
}

// line is the way from a device to the server, which a test can watch and disturb.
type line struct {
	inner http.RoundTripper
	mutex sync.Mutex
	asked []string // Such as "POST /api/v2/sync/push".
	// before is called for each request, with its number from 1. It can answer by itself or fail. Otherwise the server is asked.
	before func(number int, request *http.Request) (*http.Response, error)
	// after gets the answer of the server, and returns it, another one or an error.
	after func(number int, request *http.Request, answer *http.Response) (*http.Response, error)
}

func (l *line) RoundTrip(request *http.Request) (*http.Response, error) {
	l.mutex.Lock()
	l.asked = append(l.asked, request.Method+" "+request.URL.Path)
	number, before, after := len(l.asked), l.before, l.after
	l.mutex.Unlock()
	if before != nil {
		if answer, err := before(number, request); answer != nil || err != nil {
			if request.Body != nil {
				request.Body.Close()
			}
			return answer, err
		}
	}
	answer, err := l.inner.RoundTrip(request)
	if err != nil || after == nil {
		return answer, err
	}
	return after(number, request, answer)
}

// calm ends every disturbance, and forgets what was asked.
func (l *line) calm() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.before, l.after, l.asked = nil, nil, nil
}

func (l *line) set(before func(int, *http.Request) (*http.Response, error), after func(int, *http.Request, *http.Response) (*http.Response, error)) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.before, l.after, l.asked = before, after, nil
}

// count returns how many requests started with this text, such as "POST /api/v2/sync/files".
func (l *line) count(start string) (count int) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	for _, asked := range l.asked {
		if asked == start {
			count++
		}
	}
	return count
}

func (l *line) all() []string {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return append([]string{}, l.asked...)
}

// answerWith is an answer that the server never gave.
func answerWith(request *http.Request, status int, body string, headers ...string) *http.Response {
	answer := &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)), Request: request}
	for position := 0; position+1 < len(headers); position += 2 {
		answer.Header.Set(headers[position], headers[position+1])
	}
	return answer
}

// device is a database of its own that syncs with a site.
type device struct {
	*testing.T
	*Device
	name     string
	path     string
	database *store.Store
	book     *notes.Notebook
	line     *line
}

// newDatabase makes a device that is not connected yet.
func newDatabase(t *testing.T, name string) *device {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".db")
	return deviceOf(t, name, path, openStore(t, path, store.Create))
}

func deviceOf(t *testing.T, name, path string, database *store.Store) *device {
	t.Helper()
	book := check(notes.New(t.Context(), database))(t)
	made := check(New(Options{Store: database, Notes: book, Database: path}))(t)
	watched := &line{inner: made.client.Transport}
	made.client.Transport = watched
	t.Cleanup(made.client.CloseIdleConnections)
	return &device{T: t, Device: made, name: name, path: path, database: database, book: book, line: watched}
}

// device makes a database and pairs it with the server.
func (s *site) device(name string) *device {
	s.Helper()
	d := newDatabase(s.T, name)
	check(d.Connect(s.Context(), s.pairingCode(), name))(s.T)
	d.line.calm()
	return d
}

// goForward puts the clock of a device forward, such as to the end of the pause of a file.
func (d *device) goForward(by time.Duration) {
	before := d.now
	d.now = func() time.Time { return before().Add(by) }
}

// sync runs rounds until nothing is left to do, and requires that nothing went wrong.
func (d *device) sync() Result {
	d.Helper()
	result, err := d.Sync(d.Context())
	if err != nil {
		d.Fatalf("sync of %s: %v", d.name, err)
	}
	if result.Again || len(result.Waiting) > 0 {
		d.Fatalf("sync of %s leaves %+v", d.name, result)
	}
	return result
}

func (d *device) token() string {
	d.Helper()
	return string(check(d.Connection())(d.T).token)
}

func createIn(t *testing.T, book *notes.Notebook, title, body string) notes.Note {
	t.Helper()
	return check(book.Create(t.Context(), notes.Owner(), notes.Content{Title: title, Body: body}, false))(t)
}

func changeIn(t *testing.T, book *notes.Notebook, id string, change notes.Change) notes.Note {
	t.Helper()
	note := check(book.Get(t.Context(), notes.Owner(), id))(t)
	return check(book.Edit(t.Context(), notes.Owner(), id, note.RevisionID, change))(t)
}

func writeIn(t *testing.T, book *notes.Notebook, id, body string) notes.Note {
	t.Helper()
	return changeIn(t, book, id, notes.Change{Body: &body})
}

func hideIn(t *testing.T, book *notes.Notebook, id string) notes.Note {
	t.Helper()
	hidden := true
	return changeIn(t, book, id, notes.Change{Hidden: &hidden})
}

func trashIn(t *testing.T, book *notes.Notebook, id string) {
	t.Helper()
	note := check(book.Get(t.Context(), notes.Owner(), id))(t)
	check(book.Delete(t.Context(), notes.Owner(), id, note.RevisionID))(t)
}

func hashOf(content string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(content))) }

// attachIn stores a file, and returns the text that makes a note refer to it.
func attachIn(t *testing.T, book *notes.Notebook, name, content string) (link string) {
	t.Helper()
	file := check(book.AddAttachment(t.Context(), notes.Owner(), name, "text/plain", strings.NewReader(content)))(t)
	return fmt.Sprintf("[%s](attachment:%s)", name, file.Hash)
}

// contentIn returns the content of a file, or the error text if it is not there.
func contentIn(t *testing.T, book *notes.Notebook, contentHash string) string {
	t.Helper()
	var content bytes.Buffer
	if _, err := book.ReadAttachment(t.Context(), notes.Owner(), contentHash, &content); err != nil {
		return "error: " + err.Error()
	}
	return content.String()
}

// revisionsOf returns the current revision of every note, whose hash covers all of the note.
func revisionsOf(t *testing.T, book *notes.Notebook) map[string]string {
	t.Helper()
	found := map[string]string{}
	for after := (notes.Position{}); ; {
		list := check(book.Changes(t.Context(), notes.Owner(), after, notes.Position{}, notes.MaxPageSize))(t)
		for _, changed := range list.Notes {
			found[changed.NoteID] = changed.RevisionID
		}
		if after = list.Last; !list.More {
			return found
		}
	}
}

// requireSame requires that every device has the notes of the server, each in the same version, that nobody lacks a file that
// somebody else has, and that the check finds nothing on any side.
func (s *site) requireSame(devices ...*device) {
	s.Helper()
	books := s.requireSameNotes(devices...)
	lacking := map[string][]string{}
	for name, book := range books {
		lacking[name] = check(book.WantedFiles(s.Context(), notes.Owner(), "", notes.MaxPageSize))(s.T)
	}
	for name, hashes := range lacking {
		for _, contentHash := range hashes {
			for other, book := range books {
				if _, err := book.Attachment(s.Context(), notes.Owner(), contentHash); !errors.Is(err, notes.ErrNotFound) {
					s.Errorf("%s lacks the file %s, which %s has (%v)", name, contentHash, other, err)
				}
			}
		}
	}
}

// requireSameNotes is requireSame without the files.
func (s *site) requireSameNotes(devices ...*device) (books map[string]*notes.Notebook) {
	s.Helper()
	want := inJSON(revisionsOf(s.T, s.notes))
	books = map[string]*notes.Notebook{"the server": s.notes}
	for _, d := range devices {
		books[d.name] = d.book
		if got := inJSON(revisionsOf(s.T, d.book)); got != want {
			s.Errorf("%s has %s, and the server %s", d.name, got, want)
		}
		if status := check(d.Status(s.Context()))(s.T); status.NotesToSend+status.NotesToReceive > 0 || len(status.Problems) > 0 {
			s.Errorf("%s still waits: %+v", d.name, status)
		}
	}
	for name, book := range books {
		if problems, err := book.Check(s.Context(), notes.Owner()); err != nil || len(problems) > 0 {
			s.Errorf("the check of %s finds %v, %v", name, problems, err)
		}
	}
	return books
}

// requireNothingPrivate requires that an error can be logged: it holds no token, no id or title of a note, no name of a device and
// no address or host of a server. Most servers of these tests listen on 127.0.0.1. For another address, private must have it.
func requireNothingPrivate(t *testing.T, err error, private ...string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, forbidden := range append(private, "knoten_device_", "knoten_pair_", "127.0.0.1") {
		if forbidden != "" && strings.Contains(err.Error(), forbidden) {
			t.Errorf("the error holds %q: %v", forbidden, err)
		}
	}
}
