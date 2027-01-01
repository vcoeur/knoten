package sync

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func TestOnlyOneRoundAtATime(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Tree", "An oak.")
	started, release := make(chan struct{}), make(chan struct{})
	a.line.set(func(number int, _ *http.Request) (*http.Response, error) {
		if number == 1 {
			close(started)
			<-release
		}
		return nil, nil
	}, nil)
	ended := make(chan error, 1)
	go func() {
		_, err := a.Round(t.Context())
		ended <- err
	}()
	<-started
	if _, err := a.Round(t.Context()); !errors.Is(err, ErrRoundRunning) {
		t.Errorf("a second round of the same device: %v", err)
	}
	// Another program has its own handle of the database, and can name it through a link.
	path := a.path
	if runtime.GOOS != "windows" {
		path = filepath.Join(t.TempDir(), "link.db")
		if err := os.Symlink(a.path, path); err != nil {
			t.Fatal(err)
		}
	}
	other := check(New(Options{Store: a.database, Notes: a.book, Database: path}))(t)
	if _, err := other.Round(t.Context()); !errors.Is(err, ErrRoundRunning) {
		t.Errorf("a round of another program: %v", err)
	}
	if _, err := other.Sync(t.Context()); !errors.Is(err, ErrRoundRunning) {
		t.Errorf("a sync of another program: %v", err)
	}
	if _, err := other.Disconnect(); !errors.Is(err, ErrRoundRunning) {
		t.Errorf("a disconnect during a round: %v", err)
	}
	if status, err := other.Status(t.Context()); err != nil || status.NotesToSend != 2 || status.Connection == nil { // With the schema.
		t.Errorf("the status during a round: %+v, %v", status, err)
	}
	if got := check(s.notes.List(t.Context(), notes.Owner(), notes.Filter{}, notes.Page{}))(t); got.Total != 0 {
		t.Errorf("the server has %d notes before the round goes on", got.Total)
	}
	close(release)
	if err := <-ended; err != nil {
		t.Errorf("the first round: %v", err)
	}
	if result, err := other.Round(t.Context()); err != nil || result.NotesSent != 0 {
		t.Errorf("a round after the first one: %+v, %v", result, err)
	}
	s.requireSame(a)
}

// standStill is a body that gives some bytes and then nothing more, until the request is given up.
type standStill struct {
	ctx    context.Context
	source io.ReadCloser
	left   int
}

func (b *standStill) Read(buffer []byte) (int, error) {
	if b.left <= 0 {
		<-b.ctx.Done()
		return 0, b.ctx.Err()
	}
	length, err := b.source.Read(buffer[:min(len(buffer), b.left)])
	b.left -= length
	return length, err
}

func (b *standStill) Close() error { return b.source.Close() }

// slowly is a body whose start comes in small pieces, with a pause before each.
type slowly struct {
	source io.ReadCloser
	pause  time.Duration
	left   int // How many bytes still come slowly.
}

func (b *slowly) Read(buffer []byte) (int, error) {
	if b.left <= 0 {
		return b.source.Read(buffer)
	}
	time.Sleep(b.pause)
	length, err := b.source.Read(buffer[:min(len(buffer), 64)])
	b.left -= length
	return length, err
}

func (b *slowly) Close() error { return b.source.Close() }

// A server that stops in the middle of an answer cannot hold a round for ever, but a slow answer that still moves is waited for.
func TestAServerThatStandsStill(t *testing.T) {
	s := newScene(t)
	s.prepare()
	a := s.laptop
	a.silence = 300 * time.Millisecond
	for _, path := range []string{"/api/v1/sync", "/api/v2/sync/read", "/api/v2/sync/files/" + s.fetched} {
		a.line.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
			if request.URL.Path == path {
				answer.Body = &standStill{request.Context(), answer.Body, 20}
			}
			return answer, nil
		})
		start := time.Now()
		result, err := a.Round(t.Context())
		if path == "/api/v2/sync/read" || path == "/api/v1/sync" {
			if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "too long") || result.RetryAfter <= 0 {
				t.Errorf("with a still %s: %+v, %v", path, result, err)
			}
		} else if err != nil || len(result.Waiting) != 1 || result.Waiting[0].FileHash != s.fetched || result.RetryAfter != 0 {
			t.Errorf("with a still file: %+v, %v", result, err) // Only this file waits.
		}
		requireNothingPrivate(t, err, s.private...)
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("with a still %s, the round took %v", path, took)
		}
	}
	// The same file takes longer than the silence that is allowed, but it never stands still for so long.
	a.line.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
		answer.Body = &slowly{answer.Body, 10 * time.Millisecond, 3000}
		return answer, nil
	})
	a.goForward(firstPause)
	start := time.Now()
	result, err := a.Round(t.Context())
	if err != nil || time.Since(start) < a.silence {
		t.Errorf("with a slow line: %+v, %v after %v", result, err, time.Since(start))
	}
	a.silence = usualSilence // A slow computer needs more for what must work.
	s.settle()
}

// A file may take longer to send than the silence that is allowed, if it still moves.
func TestAFileThatIsSentSlowly(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "leaf.txt", strings.Repeat("Green ", 1000)))
	a.silence = time.Second // Much longer than one pause, for a slow computer.
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/files" {
			request.Body = &slowly{request.Body, a.silence / 30, 3000} // At least 47 pauses.
		}
		return nil, nil
	}, nil)
	start := time.Now()
	result, err := a.Round(t.Context())
	if err != nil || result.FilesSent != 1 || time.Since(start) < a.silence {
		t.Errorf("with a slow line: %+v, %v after %v", result, err, time.Since(start))
	}
}

// lateClose is the body of an answer that never brings anything. When it is first read, it does to the body of the request what the
// connection does after the last byte is sent, in a goroutine of its own: one more Read, and Close.
type lateClose struct {
	ctx     context.Context
	request io.ReadCloser
}

func (l *lateClose) Read([]byte) (int, error) {
	l.request.Read(make([]byte, 1))
	l.request.Close()
	<-l.ctx.Done()
	return 0, l.ctx.Err()
}

func (l *lateClose) Close() error { return nil }

// The end of a request must not switch off the limit for the answer, if the answer has begun before the connection closes the request.
func TestALateCloseOfTheRequest(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Tree", "An oak.")
	a.silence = 300 * time.Millisecond
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v2/sync/push" {
			return nil, nil
		}
		check(io.CopyN(io.Discard, request.Body, request.ContentLength))(t) // Without the Read that finds the end.
		answer := answerWith(request, http.StatusOK, "")
		answer.Body, answer.ContentLength = &lateClose{request.Context(), request.Body}, -1
		return answer, nil
	}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result, err := a.Round(ctx)
	if !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "too long") || a.line.count(pushPath) != 1 {
		t.Errorf("the round ended with %+v, %v after %v", result, err, a.line.all())
	}
	a.line.calm()
	a.silence = usualSilence
	a.sync()
	s.requireSame(a)
}

// A server that takes a request without reading it, or reads it without answering, does not hold a round either.
func TestAServerThatDoesNotReadOrAnswer(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	content := strings.Repeat("0123456789abcdef", 3<<19) // 24 MB: more than a connection takes without a reader.
	createIn(t, a.book, "Large", "See "+attachIn(t, a.book, "large.bin", content))
	deaf := check(net.Listen("tcp", "127.0.0.1:0"))(t)
	defer deaf.Close()
	held := make(chan net.Conn, 8)
	go func() {
		for {
			connection, err := deaf.Accept()
			if err != nil {
				close(held)
				return
			}
			held <- connection // Kept open, and never read.
		}
	}()
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) { <-request.Context().Done() }))
	defer silent.Close()
	a.silence = 300 * time.Millisecond

	sendTo := func(path, address string) {
		a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
			if request.URL.Path != path {
				return nil, nil
			}
			elsewhere := request.Clone(request.Context())
			elsewhere.URL.Host, elsewhere.Host = address, ""
			return a.line.inner.RoundTrip(elsewhere)
		}, nil)
	}
	sendTo("/api/v2/sync/files", deaf.Addr().String())
	start := time.Now()
	result, err := a.Round(t.Context())
	if err != nil || result.NotesSent != 1 || len(result.Waiting) != 1 || result.Waiting[0].FileHash != hashOf(content) || result.Waiting[0].NeedsOwner ||
		!strings.Contains(result.Waiting[0].Reason, "moved for too long") || result.RetryAfter != 0 {
		t.Errorf("with a server that does not read: %+v, %v", result, err) // The note goes without its file.
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the round took %v", took)
	}

	transport := a.line.inner.(*http.Transport)
	transport.ResponseHeaderTimeout = 2 * time.Second
	sendTo("/api/v1/sync", strings.TrimPrefix(silent.URL, "http://"))
	start = time.Now()
	result, err = a.Round(t.Context())
	if !errors.Is(err, ErrUnreachable) || result.RetryAfter <= 0 || time.Since(start) > 20*time.Second {
		t.Errorf("with a server that does not answer: %+v, %v after %v", result, err, time.Since(start))
	}
	requireNothingPrivate(t, err, a.token())

	deaf.Close()
	for connection := range held {
		connection.Close()
	}
	a.line.calm()
	a.silence, transport.ResponseHeaderTimeout = usualSilence, answerTime // A slow computer needs more for a large file.
	a.goForward(firstPause)
	if result := a.sync(); result.FilesSent != 1 {
		t.Errorf("afterwards: %+v", result)
	}
	if got := contentIn(t, s.notes, hashOf(content)); got != content {
		t.Errorf("the server has %d bytes", len(got))
	}
}

// replace changes an answer of the server that is JSON.
func replace[Answer any](answer *http.Response, change func(*Answer)) *http.Response {
	var document Answer
	text, err := io.ReadAll(answer.Body)
	answer.Body.Close()
	if err == nil {
		err = json.Unmarshal(text, &document)
	}
	if err != nil {
		panic(err)
	}
	change(&document)
	return answerWith(answer.Request, answer.StatusCode, inJSON(document))
}

func TestAnswersThatCannotBeRight(t *testing.T) {
	s := newScene(t)
	s.prepare()
	a := s.laptop
	connection := check(a.Connection())(t)
	greeting := func(protocol int, serverID string) string {
		return inJSON(exchange.SyncServer{Protocol: protocol, ServerID: serverID, Time: exchange.Moment(time.Now()), Device: "laptop"})
	}
	otherNote := `{"data":[{"id":"01a2b5d8-f2b9-7fe2-9bbe-9d1d1f7d9ece","head":null,"revisions":[],"more":false,"newest":"0","error":null,"message":null}]}`
	cases := []struct {
		name, path string
		status     int
		body       string
		want       error
	}{
		{"another protocol", "/api/v1/sync", 200, greeting(1, connection.ServerID), ErrOtherProtocol},
		{"another server", "/api/v1/sync", 200, greeting(2, "5f0c7a3e9b1d48264c8e0f7a2b6d9513"), ErrOtherServer},
		{"a page of a proxy", "/api/v1/sync", 200, "<html>Log in to the network</html>", ErrBadAnswer},
		{"too many bytes", "/api/v1/sync", 200, greeting(2, connection.ServerID) + strings.Repeat(" ", smallAnswer), ErrBadAnswer},
		{"a date that is none", "/api/v1/sync", 200, `{"protocol":2,"server_id":"` + connection.ServerID + `","time":"now","device":"laptop"}`, ErrBadAnswer},
		{"changes without an end", "/api/v2/sync/changes", 200, `{"data":[],"last":"0","newest":"0","more":true}`, ErrBadAnswer},
		{"changes that go back", "/api/v2/sync/changes", 200,
			`{"data":[{"id":"01a2b5d8-f2b9-7fe2-9bbe-9d1d1f7d9ece","revision":"B2RHY5YCLLHRZIKP7SYXJHKVPT","number":1}],"last":"1-af84c2ab269c92ae","newest":"1-af84c2ab269c92ae","more":false}`,
			ErrBadAnswer},
		{"a position that is none", "/api/v2/sync/changes", 200, `{"data":[],"last":"7","newest":"0","more":false}`, ErrBadAnswer},
		{"a server that fails", "/api/v2/sync/changes", 500, "<html>Bad gateway</html>", nil},
		{"a proxy that asks for a login", "/api/v2/sync/changes", 401, "<html>Log in to the network</html>", nil},
		{"too many attempts", "/api/v2/sync/changes", 429, `{"error":"too_many_attempts","message":"wait"}`, nil},
		{"no note in the answer", "/api/v2/sync/read", 200, `{"data":[]}`, ErrBadAnswer},
		{"another note in the answer", "/api/v2/sync/read", 200, otherNote, ErrBadAnswer},
		{"too many values", "/api/v2/sync/read", 200, `{"data":[` + strings.Repeat("[],", mostValues) + `[]]}`, ErrBadAnswer},
		{"a server that is busy", "/api/v2/sync/read", 503, `{"error":"in_use","message":"another program uses the database of Diary"}`, nil},
		// The last one, because the rounds before it have sent what hides a note, and this one gets through to the other notes.
		{"no result for a note", "/api/v2/sync/push", 200, `{"data":[]}`, ErrBadAnswer},
	}
	for _, one := range cases {
		a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
			if request.URL.Path == one.path {
				return answerWith(request, one.status, one.body, "Retry-After", "7200"), nil
			}
			return nil, nil
		}, nil)
		result, err := a.Round(t.Context())
		var refused *ServerError
		switch {
		case one.want != nil && !errors.Is(err, one.want), one.want == nil && (!errors.As(err, &refused) || refused.Status != one.status):
			t.Errorf("%s: %+v, %v", one.name, result, err)
		case one.want == ErrBadAnswer && exchange.KindOf(err).Name != "bad_changes":
			t.Errorf("%s is of the kind %s", one.name, exchange.KindOf(err).Name)
		case one.status == 503 && (exchange.KindOf(err).Name != exchange.KindInUse || refused.Message == ""):
			t.Errorf("%s is of the kind %s: %+v", one.name, exchange.KindOf(err).Name, refused)
		case one.status == 429 && (result.RetryAfter != longestPause || refused.Kind != exchange.KindTooManyAttempts):
			t.Errorf("%s: %+v, %+v", one.name, result, refused)
		}
		if result.RetryAfter <= 0 || result.Again {
			t.Errorf("%s asks for %+v", one.name, result)
		}
		if errors.Is(err, ErrDeviceRemoved) { // Only the server itself can say so, and a loop would stop for good.
			t.Errorf("%s reads as a device that was removed: %v", one.name, err)
		}
		requireNothingPrivate(t, err, s.private...)
	}
	s.settle()
}

// A server whose disk is full takes nothing, but the device still gets what the server has.
func TestAServerWithAFullDisk(t *testing.T) {
	s := newScene(t)
	s.prepare()
	a := s.laptop
	full := `{"error":"disk_full","message":"the disk of the server has too little free space"}`
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/push" || request.URL.Path == "/api/v2/sync/files" {
			return answerWith(request, http.StatusInsufficientStorage, full), nil
		}
		return nil, nil
	}, nil)
	result, err := a.Round(t.Context())
	var refused *ServerError
	if !errors.As(err, &refused) || refused.Kind != exchange.KindDiskFull || exchange.KindOf(err).Name != exchange.KindDiskFull {
		t.Fatalf("the round ended with %+v, %v", result, err)
	}
	if result.NotesSent != 0 || result.FilesSent != 0 || result.NotesReceived != 2 || result.FilesReceived != 1 || result.RetryAfter != firstPause {
		t.Errorf("the round did %+v", result)
	}
	if pushes := a.line.count(pushPath); pushes != 2 { // Each change that hides a note is tried, because a small one can still pass.
		t.Errorf("%d pushes: %v", pushes, a.line.all())
	}
	requireNothingPrivate(t, err, s.private...)

	// Only the files find no room: the notes go without them.
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/files" {
			return answerWith(request, http.StatusInsufficientStorage, full), nil
		}
		return nil, nil
	}, nil)
	result, err = a.Round(t.Context())
	if err != nil || result.NotesSent != 4 || result.FilesSent != 0 || len(result.Waiting) != 2 || result.Waiting[1].Kind != exchange.KindDiskFull ||
		result.RetryAfter != 0 || a.line.count(filePath) != 1 {
		t.Errorf("the round with room for notes only did %+v, %v with %v", result, err, a.line.all())
	}
	s.settle()
}

func TestOneNoteWithAProblemStopsNoOther(t *testing.T) {
	s := newScene(t)
	s.prepare()
	a := s.laptop
	refusal := "the revision of Diary breaks a rule"
	isRoot := func(id string) bool { return id == s.root }
	disturb := func() {
		a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
			if request.URL.Path != "/api/v2/sync/push" {
				return nil, nil
			}
			// The server refuses one note for good: it gets the request without that note, and the answer says why.
			var pushed exchange.SyncPushRequest
			if err := json.Unmarshal(check(io.ReadAll(check(request.GetBody())(t)))(t), &pushed); err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(pushed.Accept, func(accept exchange.SyncAccept) bool { return isRoot(accept.ID) }) {
				return nil, nil
			}
			pushed.Revisions = slices.DeleteFunc(pushed.Revisions, func(revision exchange.SyncRevision) bool { return isRoot(revision.ID) })
			pushed.Accept = slices.DeleteFunc(pushed.Accept, func(accept exchange.SyncAccept) bool { return isRoot(accept.ID) })
			forwarded := request.Clone(request.Context())
			forwarded.Body, forwarded.ContentLength = io.NopCloser(strings.NewReader(inJSON(pushed))), int64(len(inJSON(pushed)))
			answer := check(a.line.inner.RoundTrip(forwarded))(t)
			return replace(answer, func(results *exchange.SyncResults[exchange.SyncPushed]) {
				kind := "bad_revision"
				results.Data = append(results.Data, exchange.SyncPushed{ID: s.root, NoteFailure: exchange.NoteFailure{Error: &kind, Message: &refusal}})
			}), nil
		}, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
			if request.URL.Path != "/api/v2/sync/read" {
				return answer, nil
			}
			return replace(answer, func(parts *exchange.SyncResults[exchange.SyncPart]) { // One note arrives damaged.
				for position, part := range parts.Data {
					if part.ID == s.bark && len(part.Revisions) > 0 {
						parts.Data[position].Revisions[0].Body += " And more."
					}
				}
			}), nil
		})
	}
	disturb()
	result := check(a.Round(t.Context()))(t)
	if result.NotesSent != 3 || result.NotesReceived != 1 || result.FilesSent != 2 || len(result.Waiting) != 2 || result.Again || result.RetryAfter != 0 {
		t.Fatalf("the round did %+v", result)
	}
	received, sent := result.Waiting[0], result.Waiting[1]
	if received.NoteID != s.bark || received.ToServer || received.Kind != "bad_revision" || !received.NeedsOwner || !strings.Contains(received.Reason, "hash") {
		t.Errorf("of the note that came damaged: %+v", received)
	}
	if sent.NoteID != s.root || !sent.ToServer || sent.Kind != "bad_revision" || !sent.NeedsOwner || !strings.Contains(sent.Reason, refusal) {
		t.Errorf("of the note that was refused: %+v", sent)
	}
	status := check(a.Status(t.Context()))(t)
	if status.NotesToSend != 1 || status.NotesToReceive != 1 || len(status.Problems) != 2 || !strings.Contains(inJSON(status.Problems), refusal) {
		t.Errorf("the status is %+v", status)
	}

	// Both notes are left alone, so nothing large is moved again and again. They are still told.
	disturb()
	result = check(a.Round(t.Context()))(t)
	if a.line.count(pushPath)+a.line.count(readPath) != 0 || len(result.Waiting) != 2 || !result.Waiting[0].NeedsOwner || !result.Waiting[1].NeedsOwner {
		t.Errorf("the next round did %+v with %v", result, a.line.all())
	}
	// A day later, or after a change of the note, they are tried again.
	a.line.calm()
	writeIn(t, a.book, s.root, check(a.book.Get(t.Context(), notes.Owner(), s.root))(t).Body+" Deeper.")
	if result = check(a.Round(t.Context()))(t); result.NotesSent != 1 || len(result.Waiting) != 1 {
		t.Errorf("after a change: %+v", result)
	}
	a.now = func() time.Time { return time.Now().Add(refusalLasts + time.Minute) }
	if result = check(a.Round(t.Context()))(t); result.NotesReceived != 1 || len(result.Waiting) != 0 {
		t.Errorf("a day later: %+v", result)
	}
	a.now = time.Now
	s.settle()
}

// refuseEveryNote makes the line answer each push by itself: the server refuses every note for good, and never gets one.
func (d *device) refuseEveryNote(refusal string) { d.refuseEveryNoteAs("bad_revision", refusal) }

func (d *device) refuseEveryNoteAs(kind, refusal string) {
	d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v2/sync/push" {
			return nil, nil
		}
		var pushed exchange.SyncPushRequest
		if err := json.Unmarshal(check(io.ReadAll(check(request.GetBody())(d.T)))(d.T), &pushed); err != nil {
			d.Fatal(err)
		}
		results := exchange.SyncResults[exchange.SyncPushed]{}
		for _, accept := range pushed.Accept {
			results.Data = append(results.Data, exchange.SyncPushed{ID: accept.ID, NoteFailure: exchange.NoteFailure{Error: &kind, Message: &refusal}})
		}
		return answerWith(request, http.StatusOK, inJSON(results)), nil
	}, nil)
}

// What a device remembers of a refusal is about one server as it was. It ends when everything is compared, and with a new pairing.
func TestARefusalDoesNotOutliveTheServer(t *testing.T) {
	first, second := newSite(t), newSite(t)
	a, b := first.device("laptop"), first.device("phone")
	tree := createIn(t, a.book, "Tree", "An oak.")
	refusal := "the revision breaks a rule"
	a.refuseEveryNote(refusal)
	for round := range 2 { // The second round leaves the note alone, and still tells why.
		result := check(a.Round(t.Context()))(t)
		if len(result.Waiting) != 1 || !result.Waiting[0].NeedsOwner || !strings.Contains(result.Waiting[0].Reason, refusal) || a.line.count(pushPath) != 1 {
			t.Fatalf("round %d with the refusal did %+v with %v", round, result, a.line.all())
		}
	}
	// Another program can remove what was recorded of the refusal. The owner still reads a reason.
	if err := a.book.CompareAll(t.Context(), notes.Owner()); err != nil {
		t.Fatal(err)
	}
	for _, waiting := range check(a.Round(t.Context()))(t).Waiting {
		if waiting.NeedsOwner && waiting.Reason == "" {
			t.Errorf("what waits for the owner has no reason: %+v", waiting)
		}
	}

	// The server is restored to a time before the laptop's proof. The laptop compares everything, and sends the note at once.
	backup := first.backUp()
	createIn(t, b.book, "Leaf", "Green.")
	b.sync()
	if result := check(a.Round(t.Context()))(t); result.NotesReceived != 1 || result.NotesSent != 0 || len(result.Waiting) != 1 {
		t.Fatalf("the round before the restore did %+v", result)
	}
	first.restore(backup)
	a.line.calm()
	result, err := a.Sync(t.Context())
	if err != nil || !result.ComparedAll || result.NotesSent != 2 || len(result.Waiting) != 0 {
		t.Errorf("the sync after the restore did %+v, %v", result, err)
	}
	if _, err := first.notes.Get(t.Context(), notes.Owner(), tree.ID); err != nil {
		t.Errorf("the restored server does not have the note: %v", err)
	}

	// The first server refuses another note, and the line breaks once. Then the laptop is paired with a second server.
	root := createIn(t, a.book, "Root", "Deep.")
	a.refuseEveryNote(refusal)
	if result := check(a.Round(t.Context()))(t); result.NotesSent != 0 || len(result.Waiting) != 1 {
		t.Fatalf("the round with the second refusal did %+v", result)
	}
	breakLine := func() {
		a.line.set(func(int, *http.Request) (*http.Response, error) { return nil, errCut }, nil)
	}
	breakLine()
	if result, err := a.Round(t.Context()); !errors.Is(err, ErrUnreachable) || result.RetryAfter != firstPause {
		t.Fatalf("the round with a broken line did %+v, %v", result, err)
	}
	a.line.calm()
	check(a.Disconnect())(t)
	check(a.Connect(t.Context(), second.pairingCode(), "laptop"))(t)
	breakLine()
	if result, err := a.Round(t.Context()); !errors.Is(err, ErrUnreachable) || result.RetryAfter != firstPause {
		t.Errorf("the pause after the new pairing does not start again: %+v, %v", result, err)
	}
	a.line.calm()
	if result := a.sync(); result.NotesSent != 3 {
		t.Errorf("the sync with the second server did %+v", result)
	}
	if _, err := second.notes.Get(t.Context(), notes.Owner(), root.ID); err != nil {
		t.Errorf("the second server does not have the note that the first one refused: %v", err)
	}
	second.requireSame(a)
}

// A program that keeps running notices that another one has paired the database again, with another server or as another device.
func TestAnotherProgramPairsAgain(t *testing.T) {
	first, second := newSite(t), newSite(t)
	a := first.device("laptop")
	other := check(New(Options{Store: a.database, Notes: a.book, Database: a.path}))(t)
	pairAgain := func(name string) {
		t.Helper()
		check(other.Disconnect())(t)
		check(other.Connect(t.Context(), second.pairingCode(), name))(t)
	}
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.refuseEveryNote("the revision breaks a rule")
	if result := check(a.Round(t.Context()))(t); result.NotesSent != 0 || len(result.Waiting) != 1 || !result.Waiting[0].NeedsOwner {
		t.Fatalf("the round with the refusal did %+v", result)
	}
	a.line.calm()
	pairAgain("laptop")
	if result := check(a.Round(t.Context()))(t); result.NotesSent != 1 || len(result.Waiting) != 0 {
		t.Errorf("the first round with the second server did %+v", result)
	}
	if _, err := second.notes.Get(t.Context(), notes.Owner(), tree.ID); err != nil {
		t.Errorf("the second server does not have the note that the first one refused: %v", err)
	}

	// The first comparison with a server is no error, also if the pairing before had one.
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/changes" {
			return answerWith(request, http.StatusConflict, `{"error":"unknown_position","message":"the changes are not known"}`), nil
		}
		return nil, nil
	}, nil)
	for _, name := range []string{"the first pairing", "the second pairing"} {
		if result, err := a.Round(t.Context()); err != nil || !result.ComparedAll || !result.Again {
			t.Errorf("the first comparison after %s did %+v, %v", name, result, err)
		}
		pairAgain("laptop after " + name)
	}
	a.line.calm()
	a.sync()
	second.requireSame(a)
}

// A hostile server can say that more of a note follows, and send what it has sent before. The device stops at the first part that
// brings nothing new, also if the server takes turns with two parts.
func TestAServerThatRepeatsPartsOfANote(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	note := createIn(t, a.book, "Tree", "0")
	for step := range 5 {
		writeIn(t, a.book, note.ID, fmt.Sprintf("step %d", step))
	}
	a.sync()
	devices := []*device{a}
	for _, turns := range []int{1, 2} {
		b := s.device(fmt.Sprintf("phone %d", turns))
		devices = append(devices, b)
		var parts []string // The answers that the server gives in turn, each with a part of the note.
		reads := 0
		ctx, cancel := context.WithCancel(t.Context())
		b.line.set(func(_ int, request *http.Request) (*http.Response, error) {
			if request.URL.Path != "/api/v2/sync/read" {
				return nil, nil
			}
			if reads++; reads > 10 { // A device that does not stop by itself is stopped here.
				cancel()
			}
			if len(parts) == 0 {
				answer := check(b.line.inner.RoundTrip(request))(t)
				var whole exchange.SyncResults[exchange.SyncPart]
				if err := json.Unmarshal(check(io.ReadAll(answer.Body))(t), &whole); err != nil {
					t.Fatal(err)
				}
				answer.Body.Close()
				revisions := whole.Data[0].Revisions
				for turn, size := 0, len(revisions)/turns; turn < turns; turn++ {
					part := whole.Data[0]
					part.Revisions, part.More = revisions[turn*size:(turn+1)*size], true
					parts = append(parts, inJSON(exchange.SyncResults[exchange.SyncPart]{Data: []exchange.SyncPart{part}}))
				}
			}
			return answerWith(request, http.StatusOK, parts[(reads-1)%turns]), nil
		}, nil)
		result, err := b.Round(ctx)
		cancel()
		if !errors.Is(err, ErrBadAnswer) || reads != turns+1 || result.RetryAfter <= 0 || result.NotesReceived != 0 {
			t.Errorf("with %d parts in turn, the round ended after %d requests for revisions with %+v, %v", turns, reads, result, err)
		}
		requireNothingPrivate(t, err, note.ID, "Tree", b.token())
		b.line.calm()
		b.sync()
	}
	s.requireSame(devices...)
}

// A server that asks at each round to compare everything keeps no device busy, and the caller learns why nothing arrives.
func TestAServerThatAlwaysAsksToCompare(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Tree", "An oak.")
	a.sync()
	createIn(t, a.book, "Leaf", "Green.")
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/changes" {
			return answerWith(request, http.StatusConflict, `{"error":"unknown_position","message":"the changes of Diary are not known"}`), nil
		}
		return nil, nil
	}, nil)
	for call := range 3 {
		result, err := a.Sync(t.Context())
		var refused *ServerError
		if !errors.Is(err, notes.ErrUnknownPosition) || !errors.As(err, &refused) || refused.Kind != "unknown_position" {
			t.Errorf("call %d of the sync ended with %v", call, err)
		}
		if !result.ComparedAll || result.Again || result.RetryAfter != firstPause<<call || result.NotesSent != 0 {
			t.Errorf("call %d of the sync did %+v", call, result)
		}
		requireNothingPrivate(t, err, "Diary", a.token())
	}
	a.line.calm()
	if result := a.sync(); result.NotesSent != 1 || result.RetryAfter != 0 {
		t.Errorf("with a server that works again: %+v", result)
	}
	s.requireSame(a)
}

// failing is the body of an answer that breaks at once, with what the network says.
type failing struct{ cause error }

func (f failing) Read([]byte) (int, error) { return 0, f.cause }

func (f failing) Close() error { return nil }

// What the network says of a failure names the server, a proxy or a certificate. The text of the error leaves it out, and the owner
// can still get it.
func TestNoErrorNamesTheServer(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	unknown := &net.DNSError{Err: "no such host", Name: "notes.example.org", Server: "192.0.2.53:53", IsNotFound: true}
	untrusted := &tls.CertificateVerificationError{Err: x509.HostnameError{Certificate: &x509.Certificate{DNSNames: []string{"other.example.org"}},
		Host: "notes.example.org"}}
	reset := &net.OpError{Op: "read", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 7), Port: 443}, Err: errors.New("connection reset by peer")}
	cases := []struct {
		name     string
		cause    error
		inAnswer bool   // The answer breaks, and not the request.
		words    string // What the text still tells.
	}{
		{"a name that nobody knows", unknown, false, "name"},
		{"a certificate for another name", untrusted, false, "certificate"},
		{"a request that is cut", reset, false, ""},
		{"an answer that is cut", reset, true, ""},
	}
	for _, one := range cases {
		if !strings.Contains(one.cause.Error(), "example.org") && !strings.Contains(one.cause.Error(), "192.0.2.") {
			t.Fatalf("%s names no server: %v", one.name, one.cause)
		}
		a.line.set(func(int, *http.Request) (*http.Response, error) {
			if one.inAnswer {
				return nil, nil
			}
			return nil, one.cause
		}, func(_ int, _ *http.Request, answer *http.Response) (*http.Response, error) {
			answer.Body.Close()
			answer.Body = failing{one.cause}
			return answer, nil
		})
		result, err := a.Round(t.Context())
		if !errors.Is(err, ErrUnreachable) || !errors.Is(err, one.cause) || !strings.Contains(err.Error(), one.words) || result.RetryAfter <= 0 {
			t.Errorf("%s: %+v, %v", one.name, result, err)
		}
		requireNothingPrivate(t, err, "example.org", "192.0.2.", a.token())
	}
	// A server that has stopped: the network names its address, as measured.
	a.line.calm()
	s.stop()
	_, err := a.Round(t.Context())
	var unreachable *UnreachableError
	if !errors.As(err, &unreachable) || unreachable.Unwrap() == nil {
		t.Errorf("without a server, the round ended with %v", err)
	}
	requireNothingPrivate(t, err, a.token())
}

// A note that the server purges after it has listed it is wanted no more, because the answer proves that the server is not an older one.
func TestANoteThatIsPurgedOnTheServer(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	tree := createIn(t, b.book, "Tree", "An oak.")
	createIn(t, b.book, "Leaf", "Green.")
	b.sync()
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/read" {
			trashIn(t, s.notes, tree.ID)
			note := check(s.notes.Get(t.Context(), notes.Owner(), tree.ID))(t)
			if err := s.notes.Purge(t.Context(), notes.Owner(), tree.ID, note.RevisionID); err != nil {
				t.Error(err)
			}
		}
		return nil, nil
	}, nil)
	result := check(a.Round(t.Context()))(t)
	if result.NotesReceived != 1 || len(result.Waiting) != 0 || result.Again {
		t.Errorf("the round did %+v", result)
	}
	if status := check(a.Status(t.Context()))(t); status.NotesToReceive != 0 || len(status.Problems) != 0 {
		t.Errorf("the status is %+v", status)
	}
	a.requireQuiet()
}

// A laptop can come back to a network at any time, so it asks more often than after other errors. The long time without a network does
// not count in full for the error after it, such as that of a proxy that starts before the server.
func TestThePauseOfAServerThatIsNotReached(t *testing.T) {
	a := newSite(t).device("laptop")
	for _, one := range []struct {
		name    string
		trouble func(int, *http.Request) (*http.Response, error)
		pauses  []time.Duration
	}{
		{"a broken line", func(int, *http.Request) (*http.Response, error) { return nil, errCut },
			[]time.Duration{firstPause, 2 * firstPause, 4 * firstPause, longestUnreachable, longestUnreachable}},
		{"a server that fails", func(_ int, request *http.Request) (*http.Response, error) {
			return answerWith(request, http.StatusInternalServerError, ""), nil
		}, []time.Duration{8 * firstPause, 16 * firstPause, 32 * firstPause, longestPause, longestPause}},
	} {
		a.line.set(one.trouble, nil)
		for position, want := range one.pauses {
			if result, err := a.Round(t.Context()); err == nil || result.RetryAfter != want {
				t.Errorf("round %d with %s asks for %v after %v, want %v", position+1, one.name, result.RetryAfter, err, want)
			}
		}
	}
}

// A round tries to send what hides a note more than once.
func TestANoteWaitsOnce(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.sync()
	hideIn(t, a.book, tree.ID)
	a.refuseEveryNote("the revision breaks a rule")
	for round := range 2 {
		if result := check(a.Round(t.Context()))(t); len(result.Waiting) != 1 || result.NeedOwner != 1 || a.line.count(pushPath) != 1 {
			t.Errorf("round %d did %+v with %v", round, result, a.line.all())
		}
	}
}
