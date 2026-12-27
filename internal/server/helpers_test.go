package server

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/vcoeur/knoten/internal/store"
)

var cheapPassword = access.Cost{Passes: 1, Memory: 64, Threads: 1}

const (
	ownerPassword = "correct horse battery"
	noID          = "00000000-0000-0000-0000-000000000000"
)

// safeBuffer is a log that can be read while the server writes it.
type safeBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *safeBuffer) Write(content []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(content)
}

func (b *safeBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

// running is a server that listens on a free port of this computer.
type running struct {
	*testing.T
	*Server
	key  store.Key
	log  *safeBuffer
	stop func() // Stops the server as Ctrl+C does, and waits for its end.
}

type settings struct {
	options Options
	limits  limits
	routes  []route // Nil for the real ones.
}

func openStore(t *testing.T, path string, key store.Key, open func(context.Context, string, store.Key) (*store.Store, error)) *store.Store {
	t.Helper()
	database, err := open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func newServer(t *testing.T, change ...func(*settings)) *running {
	t.Helper()
	return newServerWith(t, store.GenerateKey(), change...)
}

// newServerWith takes the zero key for a database without encryption.
func newServerWith(t *testing.T, key store.Key, change ...func(*settings)) *running {
	t.Helper()
	return serve(t, key, openStore(t, filepath.Join(t.TempDir(), "notes.db"), key, store.Create), change...)
}

func serve(t *testing.T, key store.Key, database *store.Store, change ...func(*settings)) *running {
	t.Helper()
	notebook, err := notes.New(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	log := &safeBuffer{}
	chosen := settings{limits: usualLimits, options: Options{Store: database, Notes: notebook, Access: access.New(database, cheapPassword),
		Database: "notes.db", Encrypted: true, Listen: "127.0.0.1:0", MaxUpload: UsualMaxUpload, Log: log}}
	for _, apply := range change {
		apply(&chosen)
	}
	started, err := start(t.Context(), chosen.options, chosen.limits)
	if err != nil {
		t.Fatal(err)
	}
	if chosen.routes != nil {
		if started.mux, err = started.newMux(chosen.routes); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- started.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Errorf("the server ended with %v", err)
		}
	})
	t.Cleanup(func() {
		stop()
		requireCleanLog(t, log.String())
	})
	return &running{t, started, key, log, stop}
}

// requireCleanLog holds for every test: nothing that identifies a visitor or lets one in is logged.
func requireCleanLog(t *testing.T, log string) {
	t.Helper()
	for _, forbidden := range []string{"knoten_", "127.0.0.1", "203.0.113.", ownerPassword, "code=", noID} {
		if strings.Contains(log, forbidden) {
			t.Errorf("the log holds %q:\n%s", forbidden, log)
		}
	}
}

func public(s *settings) { s.options.PublicURL = "https://notes.example.org" }

// header is one header of a request, such as "Origin: null". Host is one too.
type header string

func bearer(token string) header { return header("Authorization: Bearer " + token) }

// response is what the server answered.
type response struct {
	*testing.T
	what   string
	status int
	header http.Header
	body   string
}

var client = &http.Client{
	Timeout:       60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (r *running) request(method, path, body string, headers ...header) *http.Request {
	r.Helper()
	request, err := http.NewRequestWithContext(r.Context(), method, "http://"+r.Address()+path, strings.NewReader(body))
	if err != nil {
		r.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for _, header := range headers {
		name, value, _ := strings.Cut(string(header), ": ")
		if name == "Host" {
			request.Host = value
			continue
		}
		request.Header.Set(name, value)
	}
	return request
}

func (r *running) ask(method, path, body string, headers ...header) response {
	r.Helper()
	return r.send(r.request(method, path, body, headers...))
}

func (r *running) send(request *http.Request) response {
	r.Helper()
	received, err := client.Do(request)
	if err != nil {
		r.Fatalf("%s %s: %v", request.Method, request.URL.Path, err)
	}
	defer received.Body.Close()
	content, err := io.ReadAll(received.Body)
	if err != nil {
		r.Fatalf("%s %s: %v", request.Method, request.URL.Path, err)
	}
	return response{r.T, request.Method + " " + request.URL.Path, received.StatusCode, received.Header, string(content)}
}

func (a response) require(status int, parts ...string) response {
	a.Helper()
	if a.status != status {
		a.Errorf("%s: status %d, want %d: %s", a.what, a.status, status, a.body)
	}
	for _, part := range parts {
		if !strings.Contains(a.body, part) {
			a.Errorf("%s: %q is not in %s", a.what, part, a.body)
		}
	}
	return a
}

// text returns a field of the JSON document, by a path such as data.0.id.
func (a response) text(path string) string {
	a.Helper()
	var value any
	decoder := json.NewDecoder(strings.NewReader(a.body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		a.Fatalf("%s: %v in %s", a.what, err, a.body)
	}
	for _, name := range strings.Split(path, ".") {
		switch parent := value.(type) {
		case map[string]any:
			value = parent[name]
		case []any:
			position := 0
			fmt.Sscan(name, &position)
			if position >= len(parent) {
				a.Fatalf("%s: no %s in %s", a.what, path, a.body)
			}
			value = parent[position]
		default:
			a.Fatalf("%s: no %s in %s", a.what, path, a.body)
		}
	}
	return fmt.Sprint(value)
}

// token makes a token for an agent.
func (r *running) token(name string, level notes.Access) header {
	r.Helper()
	_, secret, err := r.Access.CreateToken(r.Context(), notes.Owner(), name, level, time.Time{})
	if err != nil {
		r.Fatal(err)
	}
	return bearer(secret)
}

// pairingSecret makes a pairing code, and returns what a device sends.
func (r *running) pairingSecret() string {
	r.Helper()
	code, _, err := r.Access.ReplacePairingCode(r.Context(), notes.Owner(), r.URL())
	if err != nil {
		r.Fatal(err)
	}
	return code.Secret
}

// device pairs a device, and returns its token.
func (r *running) device(name string) header {
	r.Helper()
	_, secret, err := r.Access.PairDevice(r.Context(), r.pairingSecret(), name)
	if err != nil {
		r.Fatal(err)
	}
	return bearer(secret)
}

func (r *running) devices() []access.Device {
	r.Helper()
	found, err := r.Access.Devices(r.Context(), notes.Owner())
	if err != nil {
		r.Fatal(err)
	}
	return found
}

// logIn starts a session with a new link, and returns its cookie.
func (r *running) logIn() header {
	r.Helper()
	code, _, err := r.Access.ReplaceLink(r.Context(), notes.Owner())
	if err != nil {
		r.Fatal(err)
	}
	return cookieOf(r.ask("GET", "/login?code="+code, "", r.host()).require(http.StatusSeeOther))
}

func cookieOf(answer response) header {
	answer.Helper()
	cookie, _, isSet := strings.Cut(answer.header.Get("Set-Cookie"), ";")
	if !isSet {
		answer.Fatalf("%s: no cookie was set", answer.what)
	}
	return header("Cookie: " + cookie)
}

func (r *running) host() header   { return header("Host: " + strings.SplitN(r.site.origin, "://", 2)[1]) }
func (r *running) origin() header { return header("Origin: " + r.site.origin) }

// asOwner sends a request with a session, as a browser does.
func (r *running) asOwner(method, path, body string, headers ...header) response {
	r.Helper()
	return r.ask(method, path, body, append([]header{r.logIn(), r.origin(), r.host()}, headers...)...)
}

func (r *running) create(title, body string, isHidden bool) notes.Note {
	r.Helper()
	note, err := r.Notes.Create(r.Context(), notes.Owner(), notes.Content{Title: title, Body: body}, isHidden)
	if err != nil {
		r.Fatal(err)
	}
	return note
}

func (r *running) attach(name, mediaType, content string) notes.Attachment {
	r.Helper()
	file, err := r.Notes.AddAttachment(r.Context(), notes.Owner(), name, mediaType, strings.NewReader(content))
	if err != nil {
		r.Fatal(err)
	}
	return file
}

func inJSON(value any) string {
	text, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(text)
}
