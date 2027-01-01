package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/turns"
)

// form returns the body of an upload, and its media type.
func form(name, fileName, mediaType, content string) (body string, header_ header) {
	var target bytes.Buffer
	writer := multipart.NewWriter(&target)
	head := textproto.MIMEHeader{"Content-Disposition": {mime.FormatMediaType("form-data", map[string]string{"name": name, "filename": fileName})}}
	if mediaType != "" {
		head.Set("Content-Type", mediaType)
	}
	part, _ := writer.CreatePart(head)
	io.WriteString(part, content)
	writer.Close()
	return target.String(), header("Content-Type: " + writer.FormDataContentType())
}

func (r *running) requireNoAttachments() {
	r.Helper()
	var count int
	err := r.Store.Read(r.Context(), func(transaction *sql.Tx) error {
		return transaction.QueryRowContext(r.Context(), `SELECT count(*) FROM attachments`).Scan(&count)
	})
	if err != nil || count != 0 {
		r.Errorf("%d attachments are stored, %v", count, err)
	}
}

func TestAttachments(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.AppendAccess)
	for _, test := range []struct{ name, mediaType, wantType, wantDisposition string }{
		{"a.png", "image/png", "image/png", "inline"},
		{"a.pdf", "application/pdf", "application/pdf", "inline"},
		{"photo.jpg", "", "image/jpeg", "inline"}, // The type is found by the name.
		{"page.html", "text/html", unknownMediaType, "attachment"},
		{"drawing.svg", "image/svg+xml", unknownMediaType, "attachment"},
		{"page.png", "text/html; charset=utf-8", unknownMediaType, "attachment"},
		{"notes.xml", "application/xhtml+xml", unknownMediaType, "attachment"},
		{"what", "", unknownMediaType, "attachment"},
		{`a "quoted"; name.txt`, "text/plain", unknownMediaType, "attachment"},
		{"été \u202e.txt", "text/plain", unknownMediaType, "attachment"},
	} {
		content := "<script>alert(1)</script>" + test.name + test.mediaType
		body, mediaType := form("file", test.name, test.mediaType, content)
		hash := r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK, `"link":`).text("hash")
		got := r.ask("GET", "/api/v2/attachments/"+hash+"/content", "", helper).require(http.StatusOK)
		disposition, parameters, err := mime.ParseMediaType(got.header.Get("Content-Disposition"))
		if err != nil || disposition != test.wantDisposition || parameters["filename"] != test.name || got.header.Get("Content-Type") != test.wantType {
			t.Errorf("%s: type %q, disposition %q", test.name, got.header.Get("Content-Type"), got.header.Get("Content-Disposition"))
		}
		if got.body != content || got.header.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(got.header.Get("Content-Security-Policy"), "sandbox; default-src 'none'") {
			t.Errorf("%s: %q with %v", test.name, got.body, got.header)
		}
		head := r.ask("HEAD", "/api/v2/attachments/"+hash+"/content", "", helper).require(http.StatusOK)
		if head.body != "" || head.header.Get("Content-Length") != fmt.Sprint(len(content)) {
			t.Errorf("%s: HEAD gives %v", test.name, head.header)
		}
		r.ask("GET", "/api/v2/attachments/"+strings.ToUpper(hash), "", helper).require(http.StatusOK, fmt.Sprintf(`"size":%d`, len(content)))
	}
	empty := r.attach("empty.txt", "text/plain", "")
	r.asOwner("GET", "/api/v2/attachments/"+empty.Hash+"/content", "").require(http.StatusOK)
}

func TestBadUploads(t *testing.T) {
	r := newServer(t, func(s *settings) { s.options.MaxUpload = 1 << 20 })
	helper := r.token("helper", notes.AppendAccess)
	try := func(status int, body string, mediaType header) response {
		t.Helper()
		return r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(status)
	}
	for _, name := range []string{"../secret", `..\secret`, "/etc/passwd", "a\nb", ""} {
		body, mediaType := form("file", name, "text/plain", "x")
		got := r.ask("POST", "/api/v2/attachments", body, helper, mediaType)
		if got.status == http.StatusOK { // The library keeps the last part of a path.
			if stored := got.text("name"); strings.ContainsAny(stored, "/\\\n") {
				t.Errorf("%q is stored as %q", name, stored)
			}
			if _, err := r.Notes.RemoveUnusedAttachments(t.Context(), notes.Owner(), time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		} else if got.status != http.StatusBadRequest {
			t.Errorf("%q: status %d", name, got.status)
		}
	}
	const tooLargeFile = "a file can have at most 1048576 bytes here" // The pages know these words.
	body, mediaType := form("other", "a.txt", "", "x")
	try(http.StatusBadRequest, body, mediaType)
	body, mediaType = form("file", "a.txt", "", strings.Repeat("x", 1<<20+1))
	try(http.StatusRequestEntityTooLarge, body, mediaType).require(http.StatusRequestEntityTooLarge, tooLargeFile)
	body, mediaType = form("file", "a.txt", "", strings.Repeat("x", 2<<20))
	try(http.StatusRequestEntityTooLarge, body, mediaType).require(http.StatusRequestEntityTooLarge, tooLargeFile)
	body, mediaType = form("file", "a.txt", "", strings.Repeat("x", 1000))
	try(http.StatusBadRequest, body[:500], mediaType)
	try(http.StatusBadRequest, "x", mediaType)
	try(http.StatusBadRequest, "x", "Content-Type: application/json")
	r.requireNoAttachments()
	body, mediaType = form("file", "a.txt", "", strings.Repeat("x", 1<<20))
	try(http.StatusOK, body, mediaType)
}

// connect opens a connection of its own, for requests that no library would send.
func (r *running) connect(text string) net.Conn {
	r.Helper()
	connection, err := net.Dial("tcp", r.Address())
	if err != nil {
		r.Fatal(err)
	}
	r.Cleanup(func() { connection.Close() })
	connection.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(connection, text); err != nil {
		r.Fatal(err)
	}
	return connection
}

// head is the start of a request, without the empty line.
func (r *running) head(line string, headers ...header) string {
	text := line + " HTTP/1.1\r\n" + string(r.host()) + "\r\n"
	for _, header := range headers {
		text += string(header) + "\r\n"
	}
	return text
}

func (r *running) eventually(what string, isTrue func() bool) {
	r.Helper()
	for deadline := time.Now().Add(20 * time.Second); !isTrue(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.Fatalf("this never happened: %s", what)
		}
	}
}

func TestUploadsThatStop(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.uploadPause = time.Second })
	helper := r.token("helper", notes.AppendAccess)
	body, mediaType := form("file", "a.txt", "", strings.Repeat("x", 600<<10))
	start := r.head("POST /api/v2/attachments", helper, mediaType, header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n" + body[:400<<10]

	r.connect(start).Close()
	r.eventually("the cut upload is in the log", func() bool { return strings.Contains(r.log.String(), "route=/api/v2/attachments") })
	r.requireNoAttachments()

	answer, err := http.ReadResponse(bufio.NewReader(r.connect(start)), nil)
	if err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("an upload that pauses: got %+v, %v", answer, err)
	}
	r.requireNoAttachments()

	// A slow one that goes on is fine, even if it takes longer than the longest pause.
	connection := r.connect(start)
	rest := body[400<<10:]
	for range 6 {
		time.Sleep(r.limits.uploadPause / 5)
		piece := rest[:len(rest)/2]
		rest = rest[len(piece):]
		io.WriteString(connection, piece)
	}
	io.WriteString(connection, rest)
	if answer, err = http.ReadResponse(bufio.NewReader(connection), nil); err != nil || answer.StatusCode != http.StatusOK {
		t.Errorf("a slow upload: got %+v, %v", answer, err)
	}
}

func TestSlowAndLargeRequests(t *testing.T) {
	r := newServer(t, func(s *settings) {
		s.limits.header, s.limits.json, s.limits.jsonSize = 300*time.Millisecond, 300*time.Millisecond, 5000
	})
	helper := r.token("helper", notes.AppendAccess)
	slow := r.connect(r.head("GET /healthz"))
	if content, err := io.ReadAll(slow); err != nil || strings.Contains(string(content), " 200 ") {
		t.Errorf("a header that never ends: got %q, %v", content, err)
	}
	paused := r.connect(r.head("POST /api/v2/notes", helper, "Content-Type: application/json", "Content-Length: 100") + "\r\n{")
	if answer, err := http.ReadResponse(bufio.NewReader(paused), nil); err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("a body that never ends: got %+v, %v", answer, err)
	}
	large := inJSON(map[string]string{"title": "Large", "body": strings.Repeat("x", 5000)})
	r.ask("POST", "/api/v2/notes", large, helper).require(http.StatusRequestEntityTooLarge, `"error":"over_limit"`)
	chunked := r.request("POST", "/api/v2/notes", large, helper)
	chunked.ContentLength, chunked.Body = -1, io.NopCloser(strings.NewReader(large))
	r.send(chunked).require(http.StatusRequestEntityTooLarge, `"error":"over_limit"`)
	r.ask("POST", "/api/v2/login", inJSON(map[string]string{"password": strings.Repeat("x", 20000)})).require(http.StatusRequestEntityTooLarge)
	r.ask("GET", "/healthz", "", header("X-Large: "+strings.Repeat("x", 50<<10))).require(http.StatusRequestHeaderFieldsTooLarge)
	r.ask("GET", "/api/v2/notes", "{}", helper).require(http.StatusBadRequest, "takes no body")
	r.ask("GET", "/healthz", "").require(http.StatusOK)
}

// A visitor that does not read what it asked for must not keep a connection for ever.
func TestSlowReader(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.send = 300 * time.Millisecond })
	helper := r.token("helper", notes.WriteAccess)
	file := r.attach("large.bin", "", strings.Repeat("0123456789abcdef", 2<<20/2))
	r.create("Uses it", "attachment:"+file.Hash, false)
	connection := r.connect(r.head("GET /api/v2/attachments/"+file.Hash+"/content", helper) + "\r\n")
	r.eventually("the request ends", func() bool { return strings.Contains(r.log.String(), "/content") })
	if content, _ := io.ReadAll(connection); int64(len(content)) >= file.Size {
		t.Error("the whole file was sent")
	}
}

func TestADamagedAttachmentIsNeverSentWhole(t *testing.T) {
	r := newServer(t)
	for name, size := range map[string]int{"small": 1000, "large": 600 << 10} {
		file := r.attach(name, "", strings.Repeat(name[:1], size))
		err := r.Store.Write(t.Context(), func(transaction *sql.Tx) error {
			_, err := transaction.ExecContext(t.Context(), `UPDATE attachment_pieces SET bytes = CAST(replace(bytes, ?, 'X') AS BLOB) WHERE position = 0`, name[:1])
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		request := r.request("GET", "/api/v2/attachments/"+file.Hash+"/content", "", r.logIn())
		received, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		content, readErr := io.ReadAll(received.Body)
		received.Body.Close()
		switch {
		case name == "small" && (received.StatusCode != http.StatusInternalServerError || !strings.Contains(string(content), `"error":"damaged"`) || received.Header.Get("Content-Disposition") != ""):
			t.Errorf("small: got %d, %s", received.StatusCode, content)
		case name == "large" && readErr == nil:
			t.Errorf("large: %d bytes arrived without an error", len(content))
		}
	}
}

func TestLargeNotesTakeTurns(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = 200 * time.Millisecond })
	helper := r.token("helper", notes.WriteAccess)
	large := r.create("Large", strings.Repeat("wood ", 300_000), false)
	small := r.create("Small", "x", false)
	at := "/api/v2/notes/" + large.ID
	r.ask("GET", at, "", helper).require(http.StatusOK)
	r.ask("POST", at+"/append", `{"body":"end"}`, helper).require(http.StatusOK)
	// Both the text and the note are large, and the request must not wait for itself.
	r.ask("POST", at+"/append", inJSON(map[string]string{"body": strings.Repeat("wood ", 300_000)}), helper).require(http.StatusOK)
	done, err := r.largeNotes.Take(t.Context(), "other", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.asOwner("GET", at, "").require(http.StatusOK)
	r.asOwner("POST", at+"/append", `{"body":"end"}`).require(http.StatusOK)
	r.ask("GET", at, "", helper).require(http.StatusServiceUnavailable, `"error":"in_use"`)
	r.ask("GET", "/api/v2/revisions/"+large.RevisionID, "", helper).require(http.StatusServiceUnavailable)
	r.ask("DELETE", at, "", helper).require(http.StatusServiceUnavailable)
	largeNote := inJSON(map[string]string{"title": "Another", "body": strings.Repeat("wood ", 300_000)})
	r.ask("POST", "/api/v2/notes", largeNote, helper).require(http.StatusServiceUnavailable, `"error":"in_use"`)
	r.ask("GET", "/api/v2/notes/"+small.ID, "", helper).require(http.StatusOK)
	done()
	r.ask("POST", "/api/v2/notes", largeNote, helper).require(http.StatusOK)
	r.ask("DELETE", at, "", helper).require(http.StatusOK)
	if done, err = r.largeNotes.Take(t.Context(), "", time.Second); err != nil {
		t.Fatal(err)
	}
	defer done()
	r.asOwner("GET", at, "").require(http.StatusServiceUnavailable, `"error":"in_use"`)
	r.ask("GET", at, "", helper).require(http.StatusOK)
}

// No answer repeats a long text of a visitor, whatever the call. A new route is tried too.
func TestLongTextsOfVisitors(t *testing.T) {
	r := newServer(t)
	owner, laptop := r.logIn(), r.device("laptop")
	loginFor := func(who level) []header {
		switch who {
		case anyone:
			return nil
		case device:
			return []header{laptop}
		}
		return []header{owner, r.origin()}
	}
	const longestAnswer = 12_000
	inPath := strings.NewReplacer("{id}", strings.Repeat("%7F", 9000), "{revision}", strings.Repeat("%7F", 9000), "{hash}", strings.Repeat("%7F", 9000),
		"{session}", strings.Repeat("%7F", 9000), "{device}", strings.Repeat("%7F", 9000), "{name...}", strings.Repeat("%7F", 9000), "{$}", "")
	long := strings.Repeat("\x7f", 7000)
	for _, route := range routes {
		path, login := inPath.Replace(route.path), loginFor(route.who)
		// A page is the same whatever its address says, and only its script reads that.
		isWrong := func(got response) bool { return got.status < 400 && !route.isPage || len(got.body) > longestAnswer }
		if route.takesBody && route.path != "/api/v2/attachments" {
			for _, body := range []string{`{"` + long + `":0}`, `{"title":"` + long + `"}`, `{"title":` + strings.Repeat("1", 7000) + `}`, strings.Repeat("[", 100) + strings.Repeat("]", 100)} {
				got := r.ask(route.method, strings.ReplaceAll(path, strings.Repeat("%7F", 9000), "x"), body, login...)
				if got.status != http.StatusRequestEntityTooLarge || !strings.Contains(got.body, `"error":"over_limit"`) || len(got.body) > longestAnswer {
					t.Errorf("%s with %.12s: status %d and %d bytes: %.200s", route.pattern(), body, got.status, len(got.body), got.body)
				}
			}
		}
		if path != route.path && route.path != "/{$}" {
			if got := r.ask(route.method, path, "", login...); isWrong(got) {
				t.Errorf("%s with a long name: status %d and %d bytes", route.pattern(), got.status, len(got.body))
			}
		}
		if got := r.ask(route.method, strings.ReplaceAll(path, strings.Repeat("%7F", 9000), "x")+"?"+strings.Repeat("%7F", 9000)+"=1", "", login...); isWrong(got) {
			t.Errorf("%s with a long parameter: status %d and %d bytes", route.pattern(), got.status, len(got.body))
		}
	}
	if got := r.ask("GET", "/api/v2/notes?title="+strings.Repeat("%7F", 9000), "", owner); got.status < 400 || len(got.body) > longestAnswer {
		t.Errorf("a long title: status %d and %d bytes", got.status, len(got.body))
	}
}

// The body has arrived long ago, and only the turn of large notes is missing.
func TestATokenRevokedBeforeItsTurnSavesNothing(t *testing.T) {
	large := strings.Repeat("wood ", 300_000)
	for name, values := range map[string]string{"a large text": inJSON(map[string]string{"title": "Late", "body": large}),
		"many short values": `{"title":"Late","properties":{"a":[0` + strings.Repeat(",0", 20_000) + `]}}`, "a large note": ""} {
		r := newServer(t)
		helper := r.token("helper", notes.WriteAccess)
		note := r.create("Large", large, false)
		path, body := "/api/v2/notes", values
		if values == "" {
			path, body = path+"/"+note.ID+"/append", `{"body":"late"}`
		}
		done, err := r.largeNotes.Take(t.Context(), "other", time.Second)
		check(t, 0, err)
		answered := make(chan response, 1)
		go func() { answered <- r.ask("POST", path, body, helper) }()
		r.eventually(name+" waits for its turn", func() bool { return len(r.agentCalls.Of("helper")) == 1 })
		time.Sleep(300 * time.Millisecond)
		token, err := r.Access.RevokeToken(t.Context(), notes.Owner(), "helper")
		check(t, token, err)
		done()
		(<-answered).require(http.StatusUnauthorized, `"error":"unauthorized"`)
		if saved := revisionsOf(t, r.Notes); len(saved) != 2 || saved[note.ID] != note.RevisionID {
			t.Errorf("%s: the server has %v", name, saved)
		}
		done, err = r.largeNotes.Take(t.Context(), "other", time.Second)
		check(t, 0, err)
		done()
	}
}

// takeAll takes all places of an agent, and returns what gives them back.
func takeAll(t *testing.T, places *turns.ByAgent, agent string) (done func()) {
	t.Helper()
	var all []func()
	for range agentRequests {
		done, err := places.Of(agent).Take(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, done)
	}
	return func() {
		for _, done := range all {
			done()
		}
	}
}

func TestATokenHasFewRequestsAtWork(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = 50 * time.Millisecond })
	helper, other := r.token("helper", notes.WriteAccess), r.token("other", notes.WriteAccess)
	at := "/api/v2/notes/" + r.create("Tree", "x", false).ID
	body, mediaType := form("file", "a.txt", "", "content")
	done := takeAll(t, r.agentCalls, "helper")
	r.ask("GET", at, "", helper).require(http.StatusServiceUnavailable, `"error":"in_use"`)
	r.ask("GET", at, "", other).require(http.StatusOK)
	r.asOwner("GET", at, "").require(http.StatusOK)
	hash := r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK).text("hash") // Files have their own places.
	// It is refused before the server asks for its body, so waiting requests keep no text in memory.
	waiting := r.connect(r.head("POST "+at+"/append", helper, "Content-Type: application/json", "Content-Length: 100", "Expect: 100-continue") + "\r\n")
	if answer, err := http.ReadResponse(bufio.NewReader(waiting), nil); err != nil || answer.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a request without its body: got %+v, %v", answer, err)
	}
	done()
	r.ask("GET", at, "", helper).require(http.StatusOK)
	defer takeAll(t, r.agentFiles, "helper")()
	r.ask("GET", at, "", helper).require(http.StatusOK)
	r.ask("GET", "/api/v2/attachments/"+hash+"/content", "", other).require(http.StatusOK)
}

// An agent that sends many requests at once gets an answer to each, even if they wait for longer than a body may take.
func TestManyRequestsOfOneTokenWait(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.body = 200 * time.Millisecond })
	helper := r.token("helper", notes.WriteAccess)
	at := "/api/v2/notes/" + r.create("Tree", "x", false).ID
	calls, files := takeAll(t, r.agentCalls, "helper"), takeAll(t, r.agentFiles, "helper")
	body, mediaType := form("file", "a.txt", "", "content")
	var group sync.WaitGroup
	for range 10 {
		group.Go(func() { r.ask("POST", at+"/append", `{"body":"y"}`, helper).require(http.StatusOK) })
		group.Go(func() { r.ask("GET", at, "", helper).require(http.StatusOK) })
		group.Go(func() { r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK) })
	}
	time.Sleep(3 * r.limits.body)
	if strings.Contains(r.log.String(), "route=/api/v2/") {
		t.Error("a request does not wait")
	}
	calls()
	files()
	group.Wait()
}

// askForFiles sends a download and an upload at once, and returns their answers when both have come.
func (r *running) askForFiles(hash string, token header) (answers [2]response) {
	body, mediaType := form("file", "a.txt", "", "content")
	var group sync.WaitGroup
	group.Go(func() { answers[0] = r.ask("GET", "/api/v2/attachments/"+hash+"/content", "", token) })
	group.Go(func() { answers[1] = r.ask("POST", "/api/v2/attachments", body, token, mediaType) })
	group.Wait()
	return answers
}

func TestARevokedTokenGetsNothingAfterWaiting(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.WriteAccess)
	body, mediaType := form("file", "b.txt", "", "earlier content")
	hash := r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK).text("hash")
	done := takeAll(t, r.agentFiles, "helper")
	answered := make(chan [2]response)
	go func() { answered <- r.askForFiles(hash, helper) }()
	time.Sleep(200 * time.Millisecond) // So that both wait already.
	if _, err := r.Access.RevokeToken(t.Context(), notes.Owner(), "helper"); err != nil {
		t.Fatal(err)
	}
	done()
	for _, answer := range <-answered {
		answer.require(http.StatusUnauthorized, `"error":"unauthorized"`)
	}
	if atWork := len(r.agentFiles.Of("helper")); atWork != 0 {
		t.Errorf("%d places are still taken", atWork)
	}
}

func TestFilesDoNotWaitForLong(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.fileTurn, s.limits.turn = 50*time.Millisecond, time.Hour })
	helper := r.token("helper", notes.WriteAccess)
	body, mediaType := form("file", "b.txt", "", "earlier content")
	hash := r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK).text("hash")
	done := takeAll(t, r.agentFiles, "helper")
	for _, answer := range r.askForFiles(hash, helper) {
		answer.require(http.StatusServiceUnavailable, `"error":"in_use"`)
	}
	done()
	for _, answer := range r.askForFiles(hash, helper) {
		answer.require(http.StatusOK)
	}
}

// The time to send starts when the answer does, not when the request came.
func TestHeadOfAFileAfterALongWait(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.send = 200 * time.Millisecond })
	helper := r.token("helper", notes.WriteAccess)
	body, mediaType := form("file", "a.txt", "", "content")
	hash := r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK).text("hash")
	done := takeAll(t, r.agentFiles, "helper")
	time.AfterFunc(3*r.limits.send, done)
	// The client of the other tests would hide a cut connection, because it sends such a request again.
	connection := r.connect(r.head("HEAD /api/v2/attachments/"+hash+"/content", helper) + "\r\n")
	head, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: http.MethodHead})
	if err != nil || head.StatusCode != http.StatusOK || head.ContentLength != int64(len("content")) {
		t.Errorf("got %+v, %v", head, err)
	}
}

func TestStalledUploadsDoNotBlockTheirToken(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.uploadPause, s.limits.turn = time.Second, 50*time.Millisecond })
	helper := r.token("helper", notes.WriteAccess)
	at := "/api/v2/notes/" + r.create("Tree", "x", false).ID
	body, mediaType := form("file", "a.txt", "", "content")
	for range agentRequests {
		r.connect(r.head("POST /api/v2/attachments", helper, mediaType, header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n" + body[:20])
	}
	r.eventually("all uploads have a place", func() bool { return len(r.agentFiles.Of("helper")) == agentRequests })
	r.ask("POST", at+"/append", `{"body":"y"}`, helper).require(http.StatusOK)
	r.ask("POST", "/api/v2/attachments", body, helper, mediaType).require(http.StatusOK) // Once a stalled one has ended.
}

func TestAPanicLeavesNoTurn(t *testing.T) {
	fails := func(*request) (any, error) { panic("broken") }
	r := newServer(t, func(s *settings) {
		s.limits.turn = 50 * time.Millisecond
		s.routes = []route{
			{method: get, path: "/search", who: reader, run: reply(inTurn(fails))},
			{method: get, path: "/large", who: reader, run: func(q *request) error {
				return q.oneAtATime(q.server.limits.largeNote+1, func() error { panic("broken") })
			}},
		}
	})
	helper := r.token("helper", notes.ReadAccess)
	for range 2 * agentRequests {
		r.ask("GET", "/search", "", helper).require(http.StatusInternalServerError)
		r.ask("GET", "/large", "", helper).require(http.StatusInternalServerError)
	}
}

// callsWithoutTurn read one thing, or nothing, so they are quick in every database.
var callsWithoutTurn = []string{"/api/v2/me", "/api/v2/limits", "/api/v2/notes/{id}", "/api/v2/revisions/{revision}",
	"/api/v2/attachments/{hash}", "/api/v2/attachments/{hash}/content"}

// searchesOf returns the addresses of the calls that need a turn: all others with which an agent can read.
func (r *running) searchesOf(note notes.Note) (paths []string) {
	for _, route := range routes {
		if route.method == get && (route.who == reader || route.who == appender || route.who == writer) && !slices.Contains(callsWithoutTurn, route.path) {
			path := strings.ReplaceAll(route.path, "{id}", note.ID)
			if path == "/api/v2/search" {
				path += "?q=tree"
			}
			paths = append(paths, path)
		}
	}
	if len(paths) < 10 {
		r.Errorf("only these calls need a turn: %v", paths)
	}
	return append(paths, "/api/v2/notes?title=Tree")
}

func TestSearchesTakeTurns(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = 20 * time.Millisecond })
	helper := r.token("helper", notes.ReadAccess)
	note := r.create("Tree", "[[Tree]]", false)
	paths := r.searchesOf(note)
	done, err := r.searches.Take(t.Context(), "other", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		r.ask("GET", path, "", helper).require(http.StatusServiceUnavailable, `"error":"in_use"`)
		r.asOwner("GET", path, "").require(http.StatusOK)
	}
	r.ask("GET", "/api/v2/notes/"+note.ID, "", helper).require(http.StatusOK)
	done()
	for _, path := range paths {
		r.ask("GET", path, "", helper).require(http.StatusOK)
	}
	for range ownSearches {
		done, err := r.searches.Take(t.Context(), "", 0)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
	}
	for _, path := range paths {
		r.asOwner("GET", path, "").require(http.StatusServiceUnavailable, `"error":"in_use"`)
		r.ask("GET", path, "", helper).require(http.StatusOK)
	}
}

// The time of an agent is over at once here, so this does not depend on how fast the computer is.
func TestSearchesOfAgentsEndInTime(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.agentSearch = 0 })
	helper := r.token("helper", notes.ReadAccess)
	for _, path := range r.searchesOf(r.create("Tree", "[[Tree]]", false)) {
		got := r.ask("GET", path, "", helper).require(http.StatusServiceUnavailable, `"error":"too_slow"`)
		if got.text("message") != notes.ErrTooSlow.Error() { // Nothing more: it could tell of hidden notes.
			t.Errorf("%s: got %s", path, got.body)
		}
		r.asOwner("GET", path, "").require(http.StatusOK)
	}
}

// Otherwise an agent that asks and leaves again and again would make a long queue.
func TestAWaitingSearchEndsWithItsVisitor(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = time.Hour })
	helper := r.token("helper", notes.ReadAccess)
	note := r.create("Tree", "", false)
	done, err := r.searches.Take(t.Context(), "other", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	connection := r.connect(r.head("GET /api/v2/notes/"+note.ID+"/graph", helper) + "\r\n")
	time.Sleep(100 * time.Millisecond) // So that it waits already.
	connection.Close()
	r.eventually("the request ends", func() bool { return strings.Contains(r.log.String(), "route=/api/v2/notes/{id}/graph status=503") })
}

// The date of the deletion is the same, so only the revision tells that the owner has not seen this text.
func TestPurgeOnlyWhatTheListShowed(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.WriteAccess)
	note := r.create("Tree", "x", false)
	at := "/api/v2/notes/" + note.ID
	r.asOwner("DELETE", at, "").require(http.StatusOK)
	seen := r.asOwner("GET", "/api/v2/trash", "").require(http.StatusOK).text("data.0.revision")
	r.ask("POST", at+"/restore", "{}", helper).require(http.StatusOK)
	r.ask("POST", at+"/append", `{"body":"important"}`, helper).require(http.StatusOK)
	r.ask("DELETE", at, "", helper).require(http.StatusOK)
	r.asOwner("POST", at+"/purge", inJSON(map[string]string{"from": seen})).require(http.StatusConflict, `"error":"conflict"`)
	r.asOwner("GET", at, "").require(http.StatusOK, "important")
	seen = r.asOwner("GET", "/api/v2/trash", "").text("data.0.revision")
	r.asOwner("POST", at+"/purge", inJSON(map[string]string{"from": seen})).require(http.StatusOK)
	r.asOwner("GET", at, "").require(http.StatusNotFound)
}

func TestPages(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.ReadAccess)
	links := ""
	for position := range 5 {
		links += fmt.Sprintf("[[Missing %d]] #tag%d ", position, position)
	}
	note := r.create("Tree", links, false)
	for _, path := range []string{"/api/v2/unresolved", "/api/v2/tags", "/api/v2/notes/" + note.ID + "/links"} {
		r.ask("GET", path+"?limit=2&offset=4", "", helper).require(http.StatusOK, `"total":5`)
		if got := r.ask("GET", path+"?offset=9", "", helper); got.body != `{"data":[],"total":5}`+"\n" {
			t.Errorf("%s after the end: got %s", path, got.body)
		}
	}
	for _, query := range []string{"limit=0", "limit=201", "limit=x", "limit=", "offset=-1", "offset=99999999999999999999", "limit=1&limit=2", "unknown=1", "limit=%zz"} {
		if query == "limit=" { // As if it were not there.
			continue
		}
		r.ask("GET", "/api/v2/notes?"+query, "", helper).require(http.StatusBadRequest, `"error":"usage"`)
	}
	r.ask("GET", "/api/v2/notes/"+note.ID+"/graph?depth=6", "", helper).require(http.StatusBadRequest)
	r.ask("GET", "/api/v2/notes/"+note.ID+"/graph?direction=up", "", helper).require(http.StatusBadRequest)
}

func TestPathTricks(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.ReadAccess)
	for _, path := range []string{"//api/v2/notes", "/api//v2/notes", "/api/v2/../v2/notes", "/api/v2/notes/", "/api/v2/./notes", "/api/v2/notes/%2e%2e/notes", "/api/v2/notes/..%2f..%2fnotes",
		"/api/v2/attachments/..%2F..%2Fetc%2Fpasswd/content", "/api/v2/attachments/%00/content", "/%2e%2e/%2e%2e/etc/passwd", "/API/V1/notes", "/healthz/"} {
		got := r.ask("GET", path, "", helper).require(http.StatusNotFound, `"error":"not_found"`)
		if got.header.Get("Location") != "" {
			t.Errorf("%s sends to %q", path, got.header.Get("Location"))
		}
	}
	for _, line := range []string{"GET http://evil.example/healthz", "OPTIONS *", "CONNECT evil.example:443", "GET /healthz\x00"} {
		connection := r.connect(r.head(line) + "\r\n")
		answer, err := http.ReadResponse(bufio.NewReader(connection), nil)
		if err == nil && answer.StatusCode < 400 {
			t.Errorf("%q: status %d", line, answer.StatusCode)
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	r := newServer(t)
	for _, path := range []string{"/", "/healthz", "/login", "/login?code=x", "/notes/x", "/assets/nothing.js", "/static/nothing.js", "/nothing", "/api/v2/notes", "/api/v2/notes?token=x"} {
		got := r.ask("GET", path, "")
		for name, want := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store",
			"Content-Security-Policy": contentPolicy} {
			if got.header.Get(name) != want {
				t.Errorf("%s: %s is %q", path, name, got.header.Get(name))
			}
		}
	}
	if strings.Contains(contentPolicy, "unsafe") {
		t.Error("the policy allows what is written inside a page")
	}
}

func TestTwoEditorsLoseNothing(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.WriteAccess)
	note := r.create("Tree", "start", false)
	at := "/api/v2/notes/" + note.ID
	r.ask("PATCH", at, `{"body":"x"}`, helper).require(http.StatusBadRequest, "from")
	for round := range 10 {
		from := r.ask("GET", at, "", helper).text("revision")
		answers := make([]response, 4)
		var group sync.WaitGroup
		for position := range answers {
			group.Go(func() {
				answers[position] = r.ask("PATCH", at, inJSON(map[string]string{"from": from, "body": fmt.Sprintf("round %d by %d", round, position)}), helper)
			})
		}
		group.Wait()
		saved := ""
		for position, answer := range answers {
			switch answer.status {
			case http.StatusOK:
				if saved != "" {
					t.Error("two edits from one revision were saved")
				}
				saved = fmt.Sprintf("round %d by %d", round, position)
			default:
				answer.require(http.StatusConflict, `"error":"conflict"`, `"current_revision":`)
			}
		}
		r.ask("GET", at, "", helper).require(http.StatusOK, inJSON(saved))
	}
}

// The page names each new revision, so it can find out whether a request without an answer has arrived, and will not arrive any more.
func TestALateRequestAfterANewRevision(t *testing.T) {
	r := newServer(t)
	note := r.create("Secret", "x", true)
	at := "/api/v2/notes/" + note.ID
	lateID, newID := rand.Text(), rand.Text()
	late := inJSON(map[string]any{"from": note.RevisionID, "hidden": false, "new_revision": lateID})
	r.asOwner("PATCH", at, inJSON(map[string]any{"from": note.RevisionID, "hidden": true})).require(http.StatusOK, `"changed":false`, note.RevisionID)
	now := inJSON(map[string]any{"from": note.RevisionID, "hidden": true, "new_revision": newID})
	r.asOwner("PATCH", at, now).require(http.StatusOK, `"changed":true`, `"revision":"`+newID+`"`)
	r.asOwner("PATCH", at, late).require(http.StatusConflict, `"error":"conflict"`, newID)
	r.asOwner("PATCH", at, now).require(http.StatusOK, `"revision":"`+newID+`"`) // The same request once more.
	r.asOwner("GET", at, "").require(http.StatusOK, `"hidden":true`, newID)
	r.asOwner("GET", "/api/v2/revisions/"+newID, "").require(http.StatusOK)
	r.asOwner("GET", "/api/v2/revisions/"+lateID, "").require(http.StatusNotFound)

	r.asOwner("DELETE", at, "").require(http.StatusOK)
	r.asOwner("PATCH", at, late).require(http.StatusConflict)
	r.asOwner("POST", at+"/purge", "{}").require(http.StatusOK)
	r.asOwner("PATCH", at, late).require(http.StatusNotFound)
	r.asOwner("GET", at, "").require(http.StatusNotFound)

	open := r.create("Tree", "x", false)
	hidden := r.create("Hidden", "x", true)
	again := inJSON(map[string]any{"from": open.RevisionID, "new_revision": rand.Text()})
	for _, access := range []notes.Access{notes.AppendAccess, notes.WriteAccess} {
		agent := r.token("agent "+access.String(), access)
		for _, id := range []string{rand.Text(), hidden.RevisionID, open.RevisionID, "x"} {
			asked := inJSON(map[string]any{"from": open.RevisionID, "new_revision": id})
			r.ask("PATCH", "/api/v2/notes/"+open.ID, asked, agent).require(http.StatusForbidden)
		}
	}
	r.ask("PATCH", "/api/v2/notes/"+hidden.ID, again, r.token("helper", notes.WriteAccess)).require(http.StatusForbidden)
	for _, id := range []any{hidden.RevisionID, open.RevisionID, strings.ToLower(lateID), ""} {
		asked := inJSON(map[string]any{"from": open.RevisionID, "body": "y", "new_revision": id})
		r.asOwner("PATCH", "/api/v2/notes/"+open.ID, asked).require(http.StatusBadRequest, `"error":"invalid"`)
	}
}

// The page names the note that a text for the inbox becomes, so it can send the text again.
func TestALateTextForTheInbox(t *testing.T) {
	r := newServer(t)
	const id = "01a2b0dd-8990-705f-a009-c99be7d7950f"
	total := func(want string) {
		t.Helper()
		r.asOwner("GET", "/api/v2/inbox", "").require(http.StatusOK, `"total":`+want)
	}
	text := inJSON(map[string]string{"text": "Look at the oak", "id": id})
	first := r.asOwner("POST", "/api/v2/inbox", text).require(http.StatusOK, `"id":"`+id+`"`, `"changed":true`)
	r.asOwner("POST", "/api/v2/inbox", text).require(http.StatusOK, `"id":"`+id+`"`, `"changed":false`, first.text("revision"))
	r.asOwner("POST", "/api/v2/inbox", inJSON(map[string]string{"text": "Look at it", "id": id})).require(http.StatusBadRequest, `"error":"invalid"`)
	total("1")
	r.asOwner("DELETE", "/api/v2/notes/"+id, "").require(http.StatusOK)
	r.asOwner("POST", "/api/v2/inbox", text).require(http.StatusOK, `"changed":false`)
	total("0")

	hidden := r.create("Secret", "x", true)
	agent := r.token("helper", notes.WriteAccess)
	for _, taken := range []string{id, hidden.ID, "01a2b0dd-8990-705f-a009-c99be7d79500", "x", ""} {
		r.ask("POST", "/api/v2/inbox", inJSON(map[string]string{"text": "x", "id": taken}), agent).require(http.StatusForbidden)
	}
	r.asOwner("POST", "/api/v2/inbox", inJSON(map[string]string{"text": "x", "id": hidden.ID})).require(http.StatusBadRequest, `"error":"invalid"`)
	r.asOwner("GET", "/api/v2/notes/"+hidden.ID, "").require(http.StatusOK, `"body":"x"`, `"hidden":true`)
}

func TestLockedDatabase(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.WriteAccess)
	r.ask("GET", "/api/v2/me", "", helper).require(http.StatusOK)
	note := r.create("Tree", "x", false)
	other := openStore(t, storePath(t, r), r.key, store.Open)
	isHeld, release := make(chan struct{}), make(chan struct{})
	ended := make(chan error, 1)
	go func() {
		ended <- other.Write(t.Context(), func(*sql.Tx) error {
			close(isHeld)
			<-release
			return nil
		})
	}()
	<-isHeld
	r.ask("POST", "/api/v2/notes/"+note.ID+"/append", `{"body":"y"}`, helper).require(http.StatusServiceUnavailable, `"error":"in_use"`, "another program")
	r.ask("GET", "/api/v2/notes/"+note.ID, "", helper).require(http.StatusOK) // Reading goes on.
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	r.ask("POST", "/api/v2/notes/"+note.ID+"/append", `{"body":"y"}`, helper).require(http.StatusOK)
}

func storePath(t *testing.T, r *running) (path string) {
	t.Helper()
	err := r.Store.Read(t.Context(), func(transaction *sql.Tx) error {
		return transaction.QueryRowContext(t.Context(), `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path)
	})
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAPanicEndsOnlyItsRequest(t *testing.T) {
	r := newServer(t, func(s *settings) {
		s.routes = []route{
			{method: get, path: "/early", who: anyone, run: func(*request) error { panic("a secret text") }},
			{method: get, path: "/late", who: anyone, run: func(q *request) error {
				q.answer.Write(bytes.Repeat([]byte("x"), 10_000))
				panic(errors.New("a secret text"))
			}},
			{method: get, path: "/index", who: anyone, run: func(*request) error {
				empty := []int{}
				return fmt.Errorf("%d", empty[len(empty)])
			}},
			{method: get, path: "/fine", who: anyone, run: reply(func(*request) (any, error) { return 1, nil })},
		}
	})
	r.ask("GET", "/early", "").require(http.StatusInternalServerError, `"error":"system"`)
	r.ask("GET", "/index", "").require(http.StatusInternalServerError)
	if received, err := client.Get("http://" + r.Address() + "/late"); err == nil {
		if _, err = io.ReadAll(received.Body); err == nil {
			t.Error("half an answer looks complete")
		}
		received.Body.Close()
	}
	r.ask("GET", "/fine", "").require(http.StatusOK)
	r.stop()
	log := r.log.String()
	if strings.Contains(log, "secret") || !strings.Contains(log, "index out of range") || strings.Count(log, "please report this") != 3 {
		t.Errorf("the log is\n%s", log)
	}
}

// Stopping waits for running requests, but not for ever, and never closes the database under one.
func TestStopping(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var working atomic.Int32
	change := func(s *settings) {
		s.limits.stop = 300 * time.Millisecond
		wait := func(q *request, until <-chan struct{}) error {
			working.Add(1)
			defer working.Add(-1)
			started <- struct{}{}
			<-until
			_, err := q.notes().List(context.WithoutCancel(q.Context()), notes.Owner(), notes.Filter{}, notes.Page{Limit: 1})
			q.server.send(q.answer, http.StatusOK, err == nil)
			return nil
		}
		s.routes = []route{
			{method: get, path: "/short", who: anyone, run: func(q *request) error { return wait(q, release) }},
			{method: get, path: "/endless", who: anyone, run: func(q *request) error { return wait(q, q.Context().Done()) }},
		}
	}
	r := newServer(t, change)
	answered := make(chan response, 1)
	go func() { answered <- r.ask("GET", "/short", "") }()
	<-started
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()
	r.stop()
	(<-answered).require(http.StatusOK, "true")

	r = newServer(t, change)
	go client.Get("http://" + r.Address() + "/endless")
	<-started
	begun := time.Now()
	r.stop()
	if working.Load() != 0 || time.Since(begun) > 10*time.Second {
		t.Errorf("%d requests still run after %v", working.Load(), time.Since(begun))
	}
	if _, err := net.DialTimeout("tcp", r.Address(), time.Second); err == nil {
		t.Error("the server still listens")
	}
}

// A server can be told to stop before it has begun to answer. The next one may need the port at once.
func TestStoppingRightAfterTheStart(t *testing.T) {
	database := openStore(t, filepath.Join(t.TempDir(), "notes.db"), store.Key{}, store.Create)
	const starts = 50
	taken := 0
	for range starts {
		r := serve(t, store.Key{}, database)
		r.stop()
		listener, err := net.Listen("tcp", r.Address())
		if err != nil {
			taken++
			continue
		}
		listener.Close()
	}
	if taken > 0 {
		t.Errorf("after %d of %d stops, the port was still taken", taken, starts)
	}
}

func TestTheLogTellsNothingPrivate(t *testing.T) {
	r := newServer(t)
	helper := r.token("private-agent", notes.WriteAccess)
	body, mediaType := form("file", "private-file.txt", "", "private-content")
	hash := r.ask("POST", "/api/v2/attachments", body, helper, mediaType).text("hash")
	id := r.ask("POST", "/api/v2/notes", `{"title":"private-title","body":"private-body #private-tag"}`, helper).text("id")
	for _, path := range []string{"/api/v2/notes/" + id, "/api/v2/search?q=private-search", "/api/v2/notes?title=private-missing", "/api/v2/notes?tag=private-tag", "/api/v2/notes?type=private-type&property=private-name=private-value", "/private-path", "/api/v2/notes?private-parameter=1",
		"/api/v2/attachments/" + hash + "/content"} {
		r.ask("GET", path, "", helper, "User-Agent: private-browser", "Referer: https://private.example", "X-Forwarded-For: 203.0.113.7")
	}
	r.ask("POST", "/api/v2/notes", `{"title":"private-title"}`, helper).require(http.StatusConflict)
	r.ask("POST", "/api/v2/notes", `{"private-field":1}`, helper).require(http.StatusBadRequest)
	r.ask("PRIVATE-METHOD", "/healthz", "")
	r.asOwner("PUT", "/api/v2/schema", `{"from":"private-revision","schema":{"today":null,"kinds":[{"kind":"private","types":[{"type":"private-type"}]}],"properties":{}}}`).require(http.StatusConflict)
	r.asOwner("POST", "/api/v2/schema/types/rename", `{"from":"KNOTENSCHEMAFIRSTREVISION2","name":"private-type","new_name":"private"}`).require(http.StatusBadRequest)
	r.asOwner("GET", "/api/v2/status", "")
	r.connect("private-garbage\r\n\r\n").Close()
	r.stop()
	log := r.log.String()
	for _, secret := range []string{"private", id, hash, "203.0.113.7", strings.TrimPrefix(string(helper), "Authorization: Bearer ")} {
		if strings.Contains(strings.ToLower(log), strings.ToLower(secret)) {
			t.Errorf("the log holds %q", secret)
		}
	}
	for _, wanted := range []string{"route=/api/v2/notes/{id}", "route=none", "method=other", "status=409", "error=title_taken", "milliseconds="} {
		if !strings.Contains(log, wanted) {
			t.Errorf("%q is not in the log:\n%s", wanted, log)
		}
	}
}
