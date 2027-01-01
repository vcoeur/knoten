package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
	"github.com/vcoeur/knoten/internal/sync"
)

// The program of the tests notices a change at once. Nothing here waits for the usual minute.
func init() { syncPace = sync.Pace{Look: 50 * time.Millisecond, Rest: time.Minute, Longest: time.Hour} }

const computerVariable = "KNOTEN_CLI_TEST_COMPUTER" // The name of the computer, unless it is empty.

func init() {
	computerName = func() (string, error) {
		if name := os.Getenv(computerVariable); name != "" {
			return name, nil
		}
		return os.Hostname()
	}
}

func (s *served) pairingCode() string {
	s.Helper()
	return s.json("device", "add", "--public-url", s.start.text("url")).text("code")
}

func (h *home) connectTo(s *served, name string) {
	h.Helper()
	h.json("connect", s.pairingCode(), "--yes", "--name", name).require("name", name)
}

// connectByHand writes the connection as `knoten connect` does, to a server that can be anything.
func (h *home) connectByHand(address string) {
	h.Helper()
	h.write("notes.db.connection", `{"address":"`+address+`","server_id":"SERVER","device_id":"DEVICE","name":"laptop","token":"knoten_device_0123456789"}`)
}

// eventually waits for what a server does by itself.
func (h *home) eventually(what string, isSo func() bool) {
	h.Helper()
	for end := time.Now().Add(30 * time.Second); !isSo(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			h.Fatalf("%s: this did not happen", what)
		}
	}
}

func (h *home) hasText(note, text string) bool {
	h.Helper()
	got := h.run("read", note)
	return got.code == 0 && strings.Contains(got.output, text)
}

func TestTwoDatabasesSync(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t)
	tree := laptop.create("Tree", "--body", "An oak.")
	diary := s.create("Diary", "--hidden", "--body", "A secret.")
	laptop.requireFailure("not_connected", "sync")
	laptop.json("sync", "status").require("connection", "<nil>")

	code := s.pairingCode()
	connected := laptop.runWithInput(code+"\n", "connect", "--yes", "--name", "laptop")
	if connected.code != 0 || !strings.Contains(connected.output, s.start.text("url")) || !strings.Contains(connected.output, "knoten sync") {
		t.Fatalf("%s: exit code %d\n%s%s", connected.command, connected.code, connected.output, connected.errors)
	}
	laptop.requireFailure("already_connected", "connect", s.pairingCode(), "--yes")
	status := laptop.json("sync", "status")
	status.require("has_synced", "false")
	status.require("notes_to_send", "1")
	status.require("connection.address", s.start.text("url"))
	done := laptop.json("sync")
	done.require("notes_sent", "1")
	done.require("notes_received", "1")
	if !s.hasText(tree, "An oak.") || !laptop.hasText(diary, "A secret.") {
		t.Error("the notes did not come across")
	}

	// `knoten serve` goes on by itself: what waits, a change while it runs, and the end of the connection.
	laptop.succeed("append", tree, "--body", "It is old.")
	s.succeed("append", diary, "--body", "And another.")
	laptop.json("sync", "status").require("notes_to_send", "1")
	own := laptop.serve()
	laptop.eventually("the first round of serve", func() bool { return s.hasText(tree, "It is old.") && laptop.hasText(diary, "And another.") })
	leaf := laptop.create("Leaf", "--body", "Green.")
	laptop.eventually("a round after a change", func() bool { return s.hasText(leaf, "Green.") })
	device := laptop.json("sync", "status").text("connection.device_id")
	var disconnected answer
	laptop.eventually("the end of the connection", func() bool {
		disconnected = laptop.run("disconnect") // A round can run at this moment.
		return disconnected.code == 0
	})
	if !strings.Contains(disconnected.output, "knoten device remove "+device) {
		t.Errorf("got %s", disconnected.output)
	}
	laptop.create("Root")
	time.Sleep(10 * syncPace.Look)
	own.stop()
	if s.run("read", "Root").code == 0 {
		t.Error("a note was sent after the end of the connection")
	}
	log := own.log.String()
	if strings.Count(log, "sync works") != 1 || strings.Count(log, "not connected any more") != 1 {
		t.Errorf("the log is\n%s", log)
	}
	for _, private := range []string{"Tree", "Leaf", "Diary", tree, leaf, diary, device, "laptop", s.start.text("listen"), "knoten_"} {
		for source, text := range map[string]string{"the log of the laptop": log, "the log of the server": s.log.String()} {
			if strings.Contains(text, private) {
				t.Errorf("%s has %q:\n%s", source, private, text)
			}
		}
	}
	if !strings.Contains(connected.output, device) || strings.Contains(connected.output+connected.errors, "knoten_") {
		t.Errorf("connect shows\n%s%s", connected.output, connected.errors)
	}
	s.succeed("device", "remove", device)
	s.stop()
	laptop.succeed("check")
	s.succeed("check")
}

// `knoten open` goes on like `knoten serve`, so it syncs too.
func TestOpenSyncs(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t).withBrowser()
	laptop.connectTo(s, "laptop")
	tree := laptop.create("Tree", "--body", "An oak.")
	own := laptop.open()
	laptop.eventually("a round of open", func() bool { return s.hasText(tree, "An oak.") })
	own.stop()
	s.stop()
}

func TestConnectAsksFirst(t *testing.T) {
	s, laptop, phone := newVault(t).serve(), newVault(t), newVault(t)
	code := s.pairingCode()
	question := laptop.requireFailure("confirmation_needed", "connect", code)
	for _, part := range []string{s.start.text("url"), "files and earlier versions", "hidden ones", "--yes"} {
		if !strings.Contains(question.text("message"), part) {
			t.Errorf("%q is not in %s", part, question.text("message"))
		}
	}
	if strings.Contains(question.text("message"), "knoten_pair_") {
		t.Errorf("the code is shown: %s", question.text("message"))
	}
	for _, bad := range []string{"", "x", code[:len(code)-1], code + "A"} {
		if message := laptop.requireFailure("invalid", "connect", bad, "--yes").text("message"); bad != "" && len(bad) > 1 && strings.Contains(message, bad) {
			t.Errorf("the code is shown: %s", message)
		}
		laptop.runWithInput(bad+"\n", "connect", "--yes", "--json").requireKind("invalid")
	}
	for _, arguments := range [][]string{{"connect", code, code}, {"connect", "laptop", code}, {"sync", code}, {"sync", "status", code}, {"disconnect", code}} {
		if message := laptop.requireFailure("usage", arguments...).text("message"); strings.Contains(message, "knoten_pair_") {
			t.Errorf("the code is shown: %s", message)
		}
	}
	if message := laptop.requireFailure("invalid", "connect", code, "--yes", "--name", "two\nlines").text("message"); !strings.Contains(message, "--name") {
		t.Errorf("got %s", message)
	}
	laptop.json("connect", code, "--yes", "--name", "laptop")
	if message := phone.requireFailure("unauthorized", "connect", code, "--yes", "--name", "phone").text("message"); !strings.Contains(message, "knoten device add") {
		t.Errorf("got %s", message)
	}
	code = s.pairingCode()
	if message := phone.requireFailure("exists", "connect", code, "--yes", "--name", "laptop").text("message"); !strings.Contains(message, "--name") {
		t.Errorf("got %s", message)
	}
	named := phone.with(computerVariable+"="+strings.Repeat("phone-", 20)+".local").runWithInput(code, "connect", "-", "--yes", "--json").document()
	named.requireFields("address", "name", "device_id")
	named.require("name", strings.Repeat("phone-", 10)) // The name of a computer can be longer than that of a device.
	s.stop()
	if asked := strings.Count(s.log.String(), "route=/api/v2/pair"); asked != 8 { // Two of each kind of failure, and two that worked.
		t.Errorf("the server was asked %d times:\n%s", asked, s.log.String())
	}
}

// What is left on the server after some errors must be said, because nothing here can remove it.
func TestConnectTellsOfADeviceThatStays(t *testing.T) {
	s, copied := newVault(t).serve(), newHome(t)
	s.succeed("backup", copied.path("notes.db"))
	copied.write("notes.key", s.readFile(s.path("notes.key")))
	const isThere = `THE DEVICE "copy" NOW EXISTS ON THE SERVER`
	got := copied.run("connect", s.pairingCode(), "--yes", "--name", "copy", "--json")
	if message := got.requireKind("wrong_server").text("message"); !strings.Contains(message, isThere) || !strings.Contains(message, "knoten device remove") ||
		!strings.Contains(message, "knoten init") || strings.Count(message, "Remove") != 1 {
		t.Errorf("got %s", message)
	}
	s.json("device", "list").require("data.0.name", "copy")
	copied.json("sync", "status").require("connection", "<nil>")

	laptop := newVault(t)
	blocking := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if err := os.MkdirAll(laptop.path("notes.db.connection/x"), 0o700); err != nil { // Now the connection cannot be written.
			t.Error(err)
		}
		io.WriteString(writer, `{"id":"DEVICE","name":"copy","token":"knoten_device_0123456789","server_id":"SERVER","created":"2026-01-01T00:00:00.000Z","last_used":null,"removed":null}`)
	}))
	defer blocking.Close()
	code := access.PairingCode{Address: blocking.URL, Secret: "knoten_pair_" + strings.Repeat("A", 52)}.String()
	got = laptop.run("connect", code, "--yes", "--name", "copy", "--json")
	if message := got.requireKind("file").text("message"); !strings.Contains(message, isThere) || strings.Contains(message, "knoten_device_") {
		t.Errorf("got %s", message)
	}

	// An answer that got lost leaves it open, and a server that was never reached does not.
	cutting := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	code = access.PairingCode{Address: cutting.URL, Secret: code[:len("knoten_pair_")+52]}.String()
	const mayBeThere = `may have made the device "phone"`
	phone := newVault(t)
	if message := phone.requireFailure("unreachable", "connect", code, "--yes", "--name", "phone").text("message"); !strings.Contains(message, mayBeThere) {
		t.Errorf("got %s", message)
	}
	cutting.Close()
	if message := phone.requireFailure("unreachable", "connect", code, "--yes", "--name", "phone").text("message"); strings.Contains(message, mayBeThere) {
		t.Errorf("got %s", message)
	}
	// A proxy can give up while the server goes on. An address without a knoten server made no device.
	for status, isPossible := range map[int]bool{http.StatusGatewayTimeout: true, http.StatusInternalServerError: true, http.StatusNotFound: false} {
		failing := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(status) }))
		code = access.PairingCode{Address: failing.URL, Secret: "knoten_pair_" + strings.Repeat("A", 52)}.String()
		if message := phone.requireFailure("server_failed", "connect", code, "--yes", "--name", "phone").text("message"); strings.Contains(message, mayBeThere) != isPossible {
			t.Errorf("after the status %d: %s", status, message)
		}
		failing.Close()
	}
	s.stop()
}

// The stand-ins answer and ask as knoten 1.1.1 does.
func TestConnectWithAnotherVersion(t *testing.T) {
	older := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/v1/sync" {
			io.WriteString(writer, `{"protocol":1,"server_id":"SERVER","device":"laptop","time":"2026-01-01T00:00:00.000Z"}`)
			return
		}
		writer.WriteHeader(http.StatusNotFound)
		io.WriteString(writer, `{"error":"not_found","message":"there is no such call. https://knoten.vcoeur.com/api/ lists them"}`)
	}))
	defer older.Close()
	laptop := newVault(t)
	code := access.PairingCode{Address: older.URL, Secret: "knoten_pair_" + strings.Repeat("A", 52)}.String()
	message := laptop.requireFailure("wrong_server", "connect", code, "--yes", "--name", "laptop").text("message")
	if want := "the server has another version of sync than this program: it does not know this call, so it is older, or no knoten server is at this address. Update the server, and then connect with a new code. " +
		"After the update, start `knoten serve` or `knoten open` again if it runs"; message != want {
		t.Errorf("got %s", message)
	}
	laptop.json("sync", "status").require("connection", "<nil>")
	laptop.connectByHand(older.URL)
	laptop.create("Tree")
	message = laptop.requireFailure("wrong_server", "sync").text("message")
	if want := "the server has another version of sync than this program: it has 1, and this program 2. Update the server. " +
		"After the update, start `knoten serve` or `knoten open` again if it runs"; message != want {
		t.Errorf("got %s", message)
	}
	laptop.json("sync", "status").require("notes_to_send", "1")
	laptop.json("disconnect").require("connection.address", older.URL)

	s := newVault(t).serve()
	address, err := url.Parse(s.start.text("url"))
	if err != nil {
		t.Fatal(err)
	}
	asVersion1 := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(request *httputil.ProxyRequest) {
		request.SetURL(address)
		request.Out.URL.Path = strings.Replace(request.In.URL.Path, "/api/v2/", "/api/v1/", 1)
	}})
	defer asVersion1.Close()
	read, err := access.ReadPairingCode(s.pairingCode())
	if err != nil {
		t.Fatal(err)
	}
	read.Address = asVersion1.URL
	message = laptop.requireFailure("server_failed", "connect", read.String(), "--yes", "--name", "laptop").text("message")
	if want := "the server answers with the status 410 and the error old_address. The server says: " +
		`"the calls of this server are at /api/v2 now. A device with knoten 1 must be updated before it can connect"`; message != want {
		t.Errorf("got %s", message)
	}
	laptop.json("sync", "status").require("connection", "<nil>")
	s.json("device", "list").require("total", "0")
	s.stop()
}

// makeSyncErrors makes every kind of error that a sync can end with. fails runs a command, and returns its error.
func makeSyncErrors(h *home, fails func(kind string, arguments ...string) document) {
	h.Helper()
	fails("not_connected", "sync")
	fails("not_connected", "disconnect")
	greeting := func(protocol, serverID string) string {
		return `{"protocol":` + protocol + `,"server_id":"` + serverID + `","device":"laptop","time":"2026-01-01T00:00:00.000Z"}`
	}
	for _, test := range []struct {
		status       int
		body, header string
		kind         string
		parts        []string // Of the message: what happened, and what to do next.
	}{
		{http.StatusUnauthorized, `{"error":"unauthorized","message":"no"}`, "", "unauthorized", []string{"knoten disconnect"}},
		{http.StatusUnauthorized, `a proxy`, "", "server_failed", []string{"401"}},
		{http.StatusTooManyRequests, `{"error":"too_many_attempts","message":"wait"}`, "77", "too_many_attempts", []string{"77 seconds"}},
		{http.StatusInsufficientStorage, `{"error":"disk_full","message":"too little space"}`, "", "disk_full", []string{"too little space"}},
		{http.StatusServiceUnavailable, `{"error":"in_use","message":"others are at work"}`, "", "server_failed", []string{"others are at work"}},
		{http.StatusNotFound, `<html>`, "", "server_failed", []string{"404", "no knoten server"}},
		{http.StatusBadGateway, ``, "", "server_failed", []string{"502", "no knoten server"}},
		{http.StatusConflict, `{"error":"outdated","message":"no"}`, "", "server_failed", []string{"409"}}, // No server that works says this here.
		{http.StatusConflict, `{"error":"no_such_error"}`, "", "server_failed", []string{"409"}},
		{http.StatusFound, ``, "", "wrong_server", []string{"redirects", "knoten device add --public-url", "knoten disconnect"}},
		{http.StatusOK, greeting("2", "ANOTHER"), "", "wrong_server", []string{"not the one", "knoten disconnect", "knoten connect"}},
		{http.StatusOK, greeting("1", "SERVER"), "", "wrong_server", []string{"it has 1, and this program 2. Update the server", "start `knoten serve`"}},
		{http.StatusOK, greeting("3", "SERVER"), "", "wrong_server", []string{"it has 3, and this program 2. Update this program", "start `knoten serve`"}},
		{http.StatusOK, `<html>`, "", "bad_changes", []string{"Error: the answer of the server cannot be used", "in a browser"}},
	} {
		fake := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			if test.header != "" {
				writer.Header().Set("Retry-After", test.header)
			}
			writer.WriteHeader(test.status)
			io.WriteString(writer, test.body)
		}))
		h.connectByHand(fake.URL)
		message := "Error: " + fails(test.kind, "sync").text("message")
		for _, part := range test.parts {
			if !strings.Contains(message, part) || strings.Contains(message, "knoten_device_") {
				h.Errorf("after the status %d with %s: %q is not in %s", test.status, test.body, part, message)
			}
		}
		fake.Close()
		if test.status == http.StatusOK {
			fails("unreachable", "sync")
		}
	}
	fails("already_connected", "connect", access.PairingCode{Address: "http://127.0.0.1:1", Secret: "knoten_pair_" + strings.Repeat("A", 52)}.String(), "--yes")

	// A connection that cannot be read is only good for being removed.
	h.write("notes.db.connection", `{"token":"knoten_device_0123456789"`)
	for _, arguments := range [][]string{{"sync"}, {"sync", "status"}} {
		if message := fails("file", arguments...).text("message"); !strings.Contains(message, "knoten disconnect") || strings.Contains(message, "knoten_device_") {
			h.Errorf("got %s", message)
		}
	}
	h.json("disconnect").require("connection", "<nil>")
	if _, err := os.Stat(h.path("notes.db.connection")); !os.IsNotExist(err) {
		h.Errorf("the damaged connection is still there: %v", err)
	}
}

// What needs the owner is shown and gives the exit code 1, and what passes by itself does not.
func TestSyncShowsWhatWaits(t *testing.T) {
	s, laptop := newVault(t).serve("--max-upload", "1"), newVault(t)
	laptop.connectTo(s, "laptop")
	hash := laptop.json("upload", laptop.write("large.bin", strings.Repeat("x", 3<<19))).text("hash")
	tree := laptop.create("Tree", "--body", "attachment:"+hash)
	for _, format := range []string{"--json=true", "--json=false"} {
		got := laptop.run("sync", format)
		if got.code != exitUserError || got.errors != "" || !strings.Contains(got.output, hash) {
			t.Errorf("%s: exit code %d\n%s%s", got.command, got.code, got.output, got.errors)
		}
		if format == "--json=true" {
			found := got.document()
			found.require("notes_sent", "1")
			found.require("waiting.0.file", hash)
			found.require("waiting.0.id", "<nil>")
			found.require("waiting.0.to_server", "true")
			found.require("waiting.0.needs_owner", "true")
		} else if !strings.Contains(got.output, "NEED YOU") {
			t.Errorf("got %s", got.output)
		}
	}
	if !s.hasText(tree, hash) {
		t.Error("the note did not come across without its file")
	}
	s.stop()

	// However many things wait, only what needs the owner counts, also if the list leaves it out.
	passes := []sync.Waiting{{NoteID: "A", Kind: "changed_meanwhile", Reason: "it changed"}}
	later := syncResult(sync.Result{Waiting: passes, MoreWaiting: 2})
	if later.code != 0 || !strings.Contains(later.text, "note A, from the server: it changed") || !strings.Contains(later.text, "2 more wait") ||
		strings.Contains(later.text, "NEED YOU") {
		t.Errorf("exit code %d with %s", later.code, later.text)
	}
	needs := append(passes, sync.Waiting{NoteID: "B", NeedsOwner: true})
	if more := syncResult(sync.Result{Waiting: needs, MoreWaiting: 3, NeedOwner: 3}); more.code != exitUserError || !strings.Contains(more.text, "3 more wait, which are not listed. 2 of these need you") {
		t.Errorf("exit code %d with %s", more.code, more.text)
	}
	if again := syncResult(sync.Result{Again: true}); again.code != 0 || !strings.Contains(again.text, "Run `knoten sync` again") {
		t.Errorf("exit code %d with %s", again.code, again.text)
	}
	if document, err := json.Marshal(syncResult(sync.Result{}).data); err != nil || !strings.Contains(string(document), `"waiting":[]`) {
		t.Errorf("got %s, %v", document, err)
	}
	status := describeSyncStatus(sync.Status{Connection: &sync.Connection{Name: "laptop"}, NotesToSend: 3, NotesToHide: 2,
		Problems: []sync.Waiting{{NoteID: "A", ToServer: true, Reason: "it breaks a rule"}}, MoreProblems: 4})
	for _, part := range []string{"3 notes", "2 NOTES ARE HIDDEN HERE", "note A, to the server: it breaks a rule", "4 more", "only known during a sync"} {
		if !strings.Contains(status, part) {
			t.Errorf("%q is not in\n%s", part, status)
		}
	}
}

// A first sync with the wrong server can take hours, so waiting for its end is no way out.
func TestDisconnectDuringASync(t *testing.T) {
	h := newVault(t)
	asked := make(chan struct{}, 1)
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		asked <- struct{}{}
		<-request.Context().Done()
	}))
	defer silent.Close()
	h.connectByHand(silent.URL)
	running := h.process("sync")
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	defer running.Process.Kill()
	<-asked
	message := h.requireFailure("in_use", "disconnect").text("message")
	for _, part := range []string{"`knoten serve`", "`knoten open`", "`knoten sync`", "Ctrl+C", "`knoten disconnect` again"} {
		if !strings.Contains(message, part) {
			t.Errorf("%q is not in %s", part, message)
		}
	}
	if runtime.GOOS == "windows" { // It has no signal for that.
		running.Process.Kill()
	} else if err := running.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	running.Wait()
	if code := running.ProcessState.ExitCode(); runtime.GOOS != "windows" && code != exitSystemError {
		t.Errorf("after Ctrl+C, the sync ended with the exit code %d", code)
	}
	h.succeed("disconnect")
}

// After the end of the connection, nothing here can hide a note on the server any more.
func TestDisconnectAsksIfNotesMayBeReadable(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t)
	laptop.connectTo(s, "laptop")
	for _, title := range []string{"Tree", "Leaf"} {
		laptop.create(title)
	}
	laptop.succeed("sync")
	laptop.succeed("hide", "Tree")
	laptop.succeed("hide", "Leaf")
	message := laptop.requireFailure("confirmation_needed", "disconnect").text("message")
	for _, part := range []string{"on the server: 2.", "`knoten sync` first", "--yes"} {
		if !strings.Contains(message, part) {
			t.Errorf("%q is not in %s", part, message)
		}
	}
	laptop.json("sync", "status").require("connection.name", "laptop")

	connection := laptop.readFile(laptop.path("notes.db.connection"))
	laptop.json("disconnect", "--yes").require("connection.name", "laptop")
	laptop.requireFailure("not_connected", "disconnect") // The notes still count, but no server is left to disconnect.
	laptop.write("notes.db.connection", "damaged")
	laptop.json("disconnect").require("connection", "<nil>")

	laptop.write("notes.db.connection", connection)
	laptop.succeed("sync")
	laptop.json("disconnect").require("connection.name", "laptop") // The server hides them now.
	s.stop()
}

func TestDisconnectWithoutTheCount(t *testing.T) {
	h := newVault(t)
	h.connectByHand("http://127.0.0.1:1")
	opened := h.openStore()
	err := opened.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(t.Context(), `DROP TABLE sync_wanted`)
		return err
	})
	if err := errors.Join(err, opened.Close()); err != nil {
		t.Fatal(err)
	}
	if message := h.requireFailure("confirmation_needed", "disconnect").text("message"); !strings.Contains(message, "not known") {
		t.Errorf("got %s", message)
	}
	h.json("disconnect", "--yes").require("connection.name", "laptop")
}

// What went across before an error is said, because it stays.
func TestSyncTellsWhatCameBeforeAnError(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t)
	target, err := url.Parse(s.start.text("url"))
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(target)
	failing := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// The question for changes comes after what hides a note, and before everything else.
		if request.URL.Path == "/api/v2/sync/changes" {
			writer.WriteHeader(http.StatusBadGateway)
			return
		}
		request.Host = target.Host // The server answers to its own name only.
		forward.ServeHTTP(writer, request)
	}))
	defer failing.Close()
	code, err := access.ReadPairingCode(s.pairingCode())
	if err != nil {
		t.Fatal(err)
	}
	laptop.json("connect", access.PairingCode{Address: failing.URL, Secret: code.Secret}.String(), "--yes", "--name", "laptop")
	const before = "Before that: "
	laptop.create("Diary", "--hidden")
	if message := laptop.run("sync", "--json").requireKind("server_failed").text("message"); !strings.Contains(message, before+"1 notes and 0 files sent") {
		t.Errorf("got %s", message)
	}
	if message := laptop.run("sync", "--json").requireKind("server_failed").text("message"); strings.Contains(message, before) {
		t.Errorf("nothing went across, and the message is %s", message)
	}
	s.stop()
}

// The kinds that only a server has mean the exit code 0, with which a script would go on.
func TestNoSyncErrorEndsWithSuccess(t *testing.T) {
	for _, kind := range exchange.ErrorKinds {
		cause := &failure{kind: kind.Name, cause: io.ErrUnexpectedEOF}
		if got := kindOf(&failure{kind: kindOfDatabase(cause)}); got.code == 0 || kind.Code != 0 && got.name != kind.Name {
			t.Errorf("a database that fails with %s gives %+v", kind.Name, got)
		}
	}
	for _, err := range []error{notes.ErrUnknownPosition, notes.ErrMissingParent} {
		if got := kindOf(syncFailure(err)); got.code == 0 {
			t.Errorf("%v gives %+v", err, got)
		}
	}
}

// blockedLog is a log whose first line takes until release is closed.
type blockedLog struct {
	begun, release chan struct{}
	text           bytes.Buffer
}

func (b *blockedLog) Write(line []byte) (int, error) {
	if b.text.Len() == 0 {
		close(b.begun)
		<-b.release
	}
	return b.text.Write(line)
}

// The database is closed after runServer, so nothing of the sync may still run then.
func TestTheServerWaitsForTheEndOfTheSync(t *testing.T) {
	h := newVault(t)
	h.write("notes.db.connection", "damaged") // So that the sync has something to log at once.
	opened := h.openStore()
	defer opened.Close()
	notebook, err := notes.New(t.Context(), opened)
	if err != nil {
		t.Fatal(err)
	}
	log := &blockedLog{begun: make(chan struct{}), release: make(chan struct{})}
	v := &vault{program: newProgram(nil, io.Discard, log), store: opened, notes: notebook, path: h.path("notes.db")}
	running, err := server.Start(t.Context(), server.Options{Store: opened, Notes: notebook, Access: access.New(opened, access.RecommendedCost),
		Database: v.path, Listen: "127.0.0.1:0", MaxUpload: server.UsualMaxUpload, Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- v.runServer(ctx, running, false) }()
	<-log.begun
	cancel()
	select {
	case err := <-ended:
		close(log.release)
		t.Fatalf("the server ended with %v while the sync was at work", err)
	case <-time.After(time.Second):
	}
	close(log.release)
	if err := <-ended; err != nil {
		t.Error(err)
	}
}
