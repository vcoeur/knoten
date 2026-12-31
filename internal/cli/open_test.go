package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/vcoeur/knoten/internal/browser"
	"github.com/vcoeur/knoten/internal/web"
)

const (
	browserVariable      = "KNOTEN_CLI_TEST_BROWSER" // The file in which knoten writes what it would show in a browser.
	browserFailsVariable = "KNOTEN_CLI_TEST_BROWSER_FAILS"
	noBrowserVariable    = "KNOTEN_CLI_TEST_NO_BROWSER" // Set if knoten is to find no browser, as over SSH.
	pagesVariable        = "KNOTEN_CLI_TEST_PAGES"      // Set if knoten is to have web pages.
)

// The program of the tests never starts a browser and never has the built pages, also when it runs as knoten.
func init() {
	findBrowser = func() (browser.Program, error) {
		if os.Getenv(noBrowserVariable) != "" {
			return browser.Program{}, browser.ErrNoDisplay
		}
		return browser.Program{HasOwnWindow: true}, nil
	}
	showInBrowser = func(_ browser.Program, address string) error {
		record := os.Getenv(browserVariable)
		if record == "" {
			return errors.New("this test expects no browser")
		}
		file, err := os.OpenFile(record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := file.WriteString(address + "\n"); err != nil {
			return err
		}
		if os.Getenv(browserFailsVariable) != "" {
			return errors.Join(errors.New("exit status 3"), file.Close())
		}
		return file.Close()
	}
	embeddedPages = func() web.Pages {
		if os.Getenv(pagesVariable) == "" {
			return web.In(fstest.MapFS{})
		}
		return web.In(fstest.MapFS{web.StartPage: {Data: []byte("<!doctype html><title>pages of a test</title>")}})
	}
}

// withBrowser returns the home for a knoten that has web pages, and a browser that only writes down what it is to show.
func (h *home) withBrowser() *home {
	return h.with(pagesVariable+"=1", browserVariable+"="+h.path("shown"))
}

// shown returns the addresses that the browser got.
func (h *home) shown() []string {
	h.Helper()
	content, err := os.ReadFile(h.path("shown"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		h.Fatal(err)
	}
	return strings.Fields(string(content))
}

// lastShown returns the address that the browser got last, and the code for the login in it.
func (h *home) lastShown(count int) (link, code string) {
	h.Helper()
	shown := h.shown()
	if len(shown) != count {
		h.Fatalf("the browser got %d addresses, want %d", len(shown), count)
	}
	link = shown[count-1]
	_, code, hasCode := strings.Cut(link, "/login?code=")
	if !hasCode || len(code) < 20 {
		h.Fatalf("the browser got %q, which is no login link", link)
	}
	return link, code
}

// open starts a `knoten open` that finds no server, so that it runs one in its own process.
func (h *home) open(arguments ...string) *served {
	h.Helper()
	process := h.process(append([]string{"--json", "open", "--listen", "127.0.0.1:0"}, arguments...)...)
	output, err := process.StdoutPipe()
	if err != nil {
		h.Fatal(err)
	}
	s := &served{home: h, process: process, output: bufio.NewReader(output), log: &bytes.Buffer{}}
	process.Stderr = s.log
	if err := process.Start(); err != nil {
		h.Fatal(err)
	}
	h.Cleanup(func() { process.Process.Kill() })
	s.start = s.nextDocument()
	return s
}

// get asks for an address as a browser does, with a cookie or none, and returns the status with the body and the new cookie.
func (h *home) get(address, cookie string) (int, string) {
	h.Helper()
	request, err := http.NewRequest("GET", address, nil)
	if err != nil {
		h.Fatal(err)
	}
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	response, err := noRedirects.Do(request)
	if err != nil {
		h.Fatal(err)
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		h.Fatal(err)
	}
	return response.StatusCode, string(content) + response.Header.Get("Set-Cookie")
}

// requireLogin uses a login link, which must work once and no more, and returns the cookie of the session.
func (h *home) requireLogin(link string) string {
	h.Helper()
	status, answer := h.get(link, "")
	cookie, _, _ := strings.Cut(answer, ";")
	if status != http.StatusSeeOther || !strings.HasPrefix(cookie, "knoten-") {
		h.Fatalf("the login link gives %d %s", status, answer)
	}
	if status, _ := h.get(link, ""); status != http.StatusUnauthorized {
		h.Errorf("the login link gives %d when it is used again", status)
	}
	return cookie
}

func (d document) requireFields(names ...string) {
	d.Helper()
	fields, _ := d.value.(map[string]any)
	if got := slices.Sorted(maps.Keys(fields)); !slices.Equal(got, slices.Sorted(slices.Values(names))) {
		d.Errorf("the document has the fields %q, want %q: %v", got, names, d.value)
	}
}

func requireWithout(t *testing.T, secret string, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(text, secret) {
			t.Errorf("the code of the login link is in:\n%s", text)
		}
	}
}

func TestOpenStartsAServer(t *testing.T) {
	h := newVault(t).withBrowser()
	h.create("Tree")
	o := h.open()
	o.start.requireFields("url", "started", "own_window", "process")
	o.start.require("started", "true")
	o.start.require("own_window", "true")
	o.start.require("process", strconv.Itoa(o.process.Process.Pid))
	address := o.start.text("url")
	link, code := h.lastShown(1)
	if !strings.HasPrefix(address, "http://127.0.0.1:") || !strings.HasPrefix(link, address+"/login?code=") {
		t.Fatalf("the server is at %q, and the browser got %q", address, link)
	}
	if record := h.readFile(h.path("notes.db.address")); !strings.Contains(record, `"url":"`+address+`"`) {
		t.Errorf("the record beside the database is %s", record)
	}
	cookie := h.requireLogin(link)
	if status, answer := h.get(address+"/api/v2/status", cookie); status != http.StatusOK || !strings.Contains(answer, `"notes":1`) {
		t.Errorf("the session gives %d %s", status, answer)
	}
	if status, page := h.get(address+"/", ""); status != http.StatusOK || !strings.Contains(page, "pages of a test") {
		t.Errorf("the start page gives %d %s", status, page)
	}
	h.requireFailure("in_use", "serve", "--listen", "127.0.0.1:0")
	o.stop()
	if log := o.log.String(); !strings.Contains(log, "route=/login") {
		t.Errorf("the log is\n%s", log)
	}
	requireWithout(t, code, fmt.Sprint(o.start.value), o.log.String())
	h.open().stop() // It can start again, and the record of the server before it does not disturb.
}

func TestOpenUsesTheRunningServer(t *testing.T) {
	h := newVault(t).withBrowser()
	s := h.serve()
	address, pid := s.start.text("url"), strconv.Itoa(s.process.Process.Pid)
	found := h.json("open") // It ends, so it runs no server of its own.
	found.requireFields("url", "started", "own_window", "process")
	found.require("url", address)
	found.require("started", "false")
	found.require("process", pid)
	link, code := h.lastShown(1)
	if !strings.HasPrefix(link, address+"/login?code=") || link == s.start.text("login_link") {
		t.Fatalf("the server is at %q, and the browser got %q", address, link)
	}
	if status, _ := h.get(s.start.text("login_link"), ""); status != http.StatusUnauthorized {
		t.Errorf("the link of the server gives %d after a new one was made", status)
	}
	h.requireLogin(link)

	text := h.succeed("open", "--listen", "127.0.0.1:0") // The address is only for a server that it starts.
	laterLink, laterCode := h.lastShown(2)
	if !strings.Contains(text, "already runs at "+address+", as process "+pid) || laterCode == code {
		t.Errorf("got %s", text)
	}
	h.requireLogin(laterLink)
	requireWithout(t, code, fmt.Sprint(found.value))
	requireWithout(t, laterCode, text)
	s.stop()
	requireWithout(t, code, s.log.String())
	requireWithout(t, laterCode, s.log.String())

	o := h.open() // One that `knoten open` started is found in the same way.
	h.json("open").require("process", strconv.Itoa(o.process.Process.Pid))
	_, lastCode := h.lastShown(4)
	o.stop()
	requireWithout(t, lastCode, o.log.String())
}

// The record of a server that was killed names an address at which the server of another database listens now.
func TestOpenAfterTheServerWasKilled(t *testing.T) {
	h := newVault(t).withBrowser()
	killed := h.serve()
	killed.process.Process.Kill()
	killed.process.Wait()
	if record := h.readFile(h.path("notes.db.address")); !strings.Contains(record, killed.start.text("url")) {
		t.Fatalf("the record of the killed server is %s", record)
	}
	other := newVault(t).serve("--listen", killed.start.text("listen"))
	other.start.require("url", killed.start.text("url"))

	o := h.open()
	o.start.require("started", "true")
	link, _ := h.lastShown(1)
	if address := o.start.text("url"); address == other.start.text("url") || !strings.HasPrefix(link, address+"/login?code=") {
		t.Errorf("the server is at %q, and the browser got %q", address, link)
	}
	h.requireLogin(link)
	if record := h.readFile(h.path("notes.db.address")); !strings.Contains(record, o.start.text("url")) {
		t.Errorf("the record is still %s", record)
	}
	o.stop()
	other.stop()
	if log := other.log.String(); log != "" {
		t.Errorf("the server of the other database was asked something:\n%s", log)
	}
}

func TestOpenWhenAnotherDatabaseHasTheAddress(t *testing.T) {
	other := newVault(t).serve()
	h := newVault(t).withBrowser()
	failure := h.requireFailure("system", "open", "--listen", other.start.text("listen"))
	if message := failure.text("message"); !strings.Contains(message, "--listen") {
		t.Errorf("got %s", message)
	}
	other.stop()
	if shown, log := h.shown(), other.log.String(); len(shown) > 0 || log != "" {
		t.Errorf("the browser got %q, and the other server was asked:\n%s", shown, log)
	}
	h.open().stop() // Nothing is left of the attempts.
}

func TestOpenWithoutWebPages(t *testing.T) {
	h := newVault(t)
	withoutPages := h.with(browserVariable + "=" + h.path("shown"))
	if message := withoutPages.requireFailure("system", "open", "--listen", "127.0.0.1:0").text("message"); !strings.Contains(message, "without its web pages") {
		t.Errorf("got %s", message)
	}
	if _, err := os.Stat(h.path("notes.db.address")); !errors.Is(err, os.ErrNotExist) || len(h.shown()) > 0 {
		t.Errorf("a server was started: %v, and the browser got %q", err, h.shown())
	}
}

func TestOpenWhenNoBrowserStarts(t *testing.T) {
	h := newVault(t).withBrowser()
	failing := h.with(browserFailsVariable + "=1")
	for count, format := range [][]string{{}, {"--json"}} {
		got := failing.run(append(format, "open", "--listen", "127.0.0.1:0")...)
		_, code := h.lastShown(count + 1)
		if got.code != exitSystemError || !strings.Contains(got.output+got.errors, "knoten serve") {
			t.Errorf("%s: exit code %d\n%s%s", got.command, got.code, got.output, got.errors)
		}
		requireWithout(t, code, got.output, got.errors)
	}
	s := h.serve() // The server of the attempts has ended.
	failure := failing.requireFailure("system", "open")
	link, code := h.lastShown(4)
	requireWithout(t, code, fmt.Sprint(failure.value))
	if status, _ := h.get(link, ""); status != http.StatusUnauthorized {
		t.Errorf("the link that no browser got gives %d", status)
	}
	s.stop()
}

// An `open` that finds no browser changes nothing: it starts no server, and the login link of a running one still works.
func TestOpenWhenNoBrowserIsFound(t *testing.T) {
	h := newVault(t).withBrowser()
	withoutBrowser := h.with(noBrowserVariable + "=1")
	message := withoutBrowser.requireFailure("system", "open", "--listen", "127.0.0.1:0").text("message")
	if !strings.Contains(message, "no display") || !strings.Contains(message, "knoten serve") {
		t.Errorf("got %s", message)
	}
	for _, left := range []string{"notes.db.serving", "notes.db.address"} {
		if _, err := os.Stat(h.path(left)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a server was started, %s is there: %v", left, err)
		}
	}

	s := h.serve()
	record := h.readFile(h.path("notes.db.address"))
	withoutBrowser.requireFailure("system", "open")
	h.requireLogin(s.start.text("login_link"))
	if after := h.readFile(h.path("notes.db.address")); after != record {
		t.Errorf("the record of the running server changed from %s to %s", record, after)
	}
	s.stop()
	if shown := h.shown(); len(shown) > 0 {
		t.Errorf("the browser got %q", shown)
	}
}

// The record of a server that has ended is removed before the next server starts, also if that start then fails.
func TestOpenRecordIsRemovedBeforeAServerStarts(t *testing.T) {
	h := newVault(t)
	h.write("notes.db.address", `{"url":"http://127.0.0.1:1","only_this_computer":true,"process":1}`)
	h.requireFailure("usage", "serve", "--listen", "192.0.2.1:7979") // An address of another computer, refused after the removal.
	if _, err := os.Stat(h.path("notes.db.address")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the record of a server that has ended is still there: %v", err)
	}
}

func TestOpenIsOnlyForThisComputer(t *testing.T) {
	h := newVault(t).withBrowser()
	for _, listen := range []string{"0.0.0.0:7979", "192.0.2.1:7979", "[::]:7979", "localhost:7979", "127.0.0.1", "x", ""} {
		h.requireFailure("usage", "open", "--listen", listen)
	}
	h.requireFailure("usage", "open", "--public-url", "https://notes.example.org")
	h.requireFailure("usage", "open", "Tree")

	s := h.serve("--public-url", "https://notes.example.org")
	if message := h.requireFailure("usage", "open").text("message"); !strings.Contains(message, "https://notes.example.org") || !strings.Contains(message, "password") {
		t.Errorf("got %s", message)
	}
	s.stop()

	s = h.serve()
	for _, address := range []string{"http://192.0.2.1:7979", "https://127.0.0.1:7979", "http://127.0.0.1.example.org:7979", "http://owner@127.0.0.1:7979",
		"http://127.0.0.1:7979/elsewhere", "//127.0.0.1:7979"} {
		h.write("notes.db.address", `{"url":"`+address+`","only_this_computer":true,"process":1}`)
		h.requireFailure("usage", "open")
	}
	h.write("notes.db.address", `{"url":"`+s.start.text("url")+`","only_this_computer":false,"process":1}`)
	h.requireFailure("usage", "open")
	s.stop()
	if shown := h.shown(); len(shown) > 0 {
		t.Errorf("the browser got %q", shown)
	}
}

func TestOpenNeedsTheOwnerAndTheKey(t *testing.T) {
	h := newVault(t).withBrowser()
	h.with(keyFileVariable+"="+h.path("missing.key")).requireFailure("key", "open", "--listen", "127.0.0.1:0")
	h.with(agentVariable+"=helper").requireFailure("forbidden", "open", "--listen", "127.0.0.1:0")
	newHome(t).withBrowser().requireFailure("no_database", "open", "--listen", "127.0.0.1:0")
	if _, err := os.Stat(h.path("notes.db.address")); !errors.Is(err, os.ErrNotExist) || len(h.shown()) > 0 {
		t.Errorf("a server was started: %v, and the browser got %q", err, h.shown())
	}
}

// A server that does not say where it listens, as one that is just starting, is waited for and then reported.
func TestOpenWhenTheServerIsNotFound(t *testing.T) {
	h := newVault(t).withBrowser()
	s := h.serve()
	if err := os.Remove(h.path("notes.db.address")); err != nil {
		t.Fatal(err)
	}
	if message := h.run("--json", "open").requireKind("in_use").text("message"); !strings.Contains(message, "did not write where it listens") {
		t.Errorf("got %s", message)
	}
	h.write("notes.db.address", `{"url":"http://127.0.0.1:1","only_this_computer":true,"process":1}`) // Nothing listens there.
	if message := h.run("--json", "open").requireKind("in_use").text("message"); !strings.Contains(message, "does not answer") {
		t.Errorf("got %s", message)
	}
	s.stop()
	if shown := h.shown(); len(shown) > 0 {
		t.Errorf("the browser got %q", shown)
	}
}

func TestOpenForPeople(t *testing.T) {
	h := newVault(t).withBrowser()
	process := h.process("open", "--listen", "127.0.0.1:0")
	output, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	text := ""
	for reader := bufio.NewReader(output); !strings.Contains(text, "ends this, and so does Ctrl+C"); {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		text += line
	}
	process.Process.Kill()
	process.Wait()
	_, code := h.lastShown(1)
	if !strings.Contains(text, "knoten listens on 127.0.0.1:") || !strings.Contains(text, "a window of their own") {
		t.Errorf("got %s", text)
	}
	requireWithout(t, code, text)
}
