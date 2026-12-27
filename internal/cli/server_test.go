package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/access"
)

// served is a `knoten serve` that runs in a process of its own.
type served struct {
	*home
	process *exec.Cmd
	start   document // The first document that it printed.
	output  *bufio.Reader
	log     *bytes.Buffer // To be read after the end.
}

func (h *home) serve(arguments ...string) *served {
	h.Helper()
	process := h.process(append([]string{"--json", "serve", "--listen", "127.0.0.1:0"}, arguments...)...)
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

func (s *served) nextDocument() document {
	s.Helper()
	line, err := s.output.ReadString('\n')
	if err != nil {
		s.Fatalf("knoten serve: %v after %q", err, line)
	}
	return answer{s.T, "knoten serve", line, "", 0}.document()
}

func (s *served) stop() {
	s.Helper()
	if runtime.GOOS == "windows" { // It has no signal for that.
		s.process.Process.Kill()
		s.process.Wait()
		return
	}
	if err := s.process.Process.Signal(os.Interrupt); err != nil {
		s.Fatal(err)
	}
	s.nextDocument().require("stopped", "true")
	if err := s.process.Wait(); err != nil {
		s.Errorf("knoten serve ended with %v", err)
	}
}

var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// ask sends a request with a header for the login, and returns the status and the body.
func (s *served) ask(method, path, body, login string) (int, string, error) {
	request, err := http.NewRequest(method, "http://"+s.start.text("listen")+path, strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	if name, value, isGiven := strings.Cut(login, ": "); isGiven {
		request.Header.Set(name, value)
	}
	request.Header.Set("Origin", s.start.text("url"))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := noRedirects.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	return response.StatusCode, string(content) + response.Header.Get("Set-Cookie"), err
}

func (s *served) require(status int, part, method, path, body, login string) string {
	s.Helper()
	got, content, err := s.ask(method, path, body, login)
	if err != nil || got != status || !strings.Contains(content, part) {
		s.Fatalf("%s %s: got %d %s, %v, want %d with %q", method, path, got, content, err, status, part)
	}
	return content
}

func TestServe(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	s := h.serve()
	s.start.require("password_is_set", "false")
	link := strings.TrimPrefix(s.start.text("login_link"), s.start.text("url"))
	cookie, _, _ := strings.Cut(s.require(http.StatusSeeOther, "knoten-", "GET", link, "", ""), ";")
	s.require(http.StatusOK, `"encrypted":true`, "GET", "/api/v1/status", "", "Cookie: "+cookie)
	h.create("Leaf") // Other commands go on working.
	s.require(http.StatusOK, `"total":2`, "GET", "/api/v1/notes", "", "Cookie: "+cookie)
	h.requireFailure("in_use", "serve", "--listen", "127.0.0.1:0")
	h.succeed("password", "remove")
	s.require(http.StatusUnauthorized, "", "GET", "/api/v1/status", "", "Cookie: "+cookie)
	s.stop()
	if log := s.log.String(); !strings.Contains(log, "route=/api/v1/status") || strings.Contains(log, "code=") {
		t.Errorf("the log is\n%s", log)
	}
	h.serve().stop() // It can start again.

	for _, arguments := range [][]string{{"--listen", "0.0.0.0:0"}, {"--listen", "x"}, {"--public-url", "http://notes.example.org"},
		{"--public-url", "https://notes.example.org:0"}, {"--public-url", "https://notes.example.org:65536"}, {"--trusted-proxy", "x"}, {"--max-upload", "0"}} {
		h.requireFailure("usage", append([]string{"serve"}, arguments...)...)
	}
}

func TestServeForPeople(t *testing.T) {
	h := newVault(t)
	public := []string{"--public-url", "https://notes.example.org"}
	for want, arguments := range map[string][]string{"/login?code=": {}, "NOBODY CAN LOG IN YET": public, "a stranger can keep you from logging in": public} {
		process := h.process(append([]string{"serve", "--listen", "127.0.0.1:0"}, arguments...)...)
		output, err := process.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		text := ""
		for reader := bufio.NewReader(output); !strings.Contains(text, "Ctrl+C ends this\n"); {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			text += line
		}
		process.Process.Kill()
		process.Wait()
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in\n%s", want, text)
		}
	}
}

func TestPasswordSet(t *testing.T) {
	h := newVault(t)
	const password = "correct horse battery"
	for input, kind := range map[string]string{"": "invalid", "too short\n": "invalid", strings.Repeat("x", 2000): "invalid", password + "\n" + password + "\n": "usage"} {
		h.runWithInput(input, "--json", "password", "set").requireKind(kind)
	}
	h.requireFailure("usage", "password", "set", password)
	for _, end := range []string{"", "\n", "\r\n"} {
		if got := h.runWithInput(password+end, "password", "set"); got.code != 0 || !strings.Contains(got.output, "is set") {
			t.Fatalf("got %s%s", got.output, got.errors)
		}
	}
	h.runWithInput(password, "--json", "password", "set").document().require("set", "true")
	s := h.serve("--public-url", "https://notes.example.org")
	s.start.require("password_is_set", "true")
	s.start.require("login_link", "<nil>")
	s.require(http.StatusOK, "__Host-knoten=", "POST", "/api/v1/login", `{"password":"`+password+`"}`, "")
	s.stop()
	if strings.Contains(s.log.String(), password) {
		t.Error("the log holds the password")
	}
}

func TestTokenCommands(t *testing.T) {
	h := newVault(t)
	for _, arguments := range [][]string{{}, {"helper"}, {"helper", "--access", "owner"}, {"helper", "--access", "read", "--expires", "tomorrow"}} {
		h.requireFailure("usage", append([]string{"token", "create"}, arguments...)...)
	}
	h.requireFailure("invalid", "token", "create", "helper", "--access", "read", "--expires", "2001-01-31")
	h.requireFailure("invalid", "token", "create", "a\nb", "--access", "read")
	h.requireFailure("not_found", "token", "revoke", "helper")
	day := h.with("TZ=UTC").json("token", "create", "day", "--access", "read", "--expires", "2099-01-31")
	day.require("expires", "2099-02-01T00:00:00.000Z")
	h.json("token", "create", "moment", "--access", "append", "--expires", "2099-01-31T12:00:00+02:00").require("expires", "2099-01-31T10:00:00.000Z")
	h.requireFailure("exists", "token", "create", "day", "--access", "write")
	s := h.serve()
	login := "Authorization: Bearer " + day.text("token")
	s.require(http.StatusOK, `"agent":"day"`, "GET", "/api/v1/me", "", login)
	h.succeed("token", "revoke", "day")
	s.require(http.StatusUnauthorized, "", "GET", "/api/v1/me", "", login)
	s.stop()
	if list := h.succeed("token", "list"); !strings.Contains(list, "REVOKED") || !strings.Contains(list, "last used") || !strings.Contains(list, "never used") {
		t.Errorf("got %s", list)
	}
}

// pair pairs a device without a server, and returns its token.
func (h *home) pair(name string) string {
	h.Helper()
	code, err := access.ReadPairingCode(h.json("device", "add").text("code"))
	if err != nil {
		h.Fatal(err)
	}
	opened := h.openStore()
	defer opened.Close()
	_, token, err := access.New(opened, access.RecommendedCost).PairDevice(h.Context(), code.Secret, name)
	if err != nil {
		h.Fatal(err)
	}
	return token
}

func TestDeviceCommands(t *testing.T) {
	h := newVault(t)
	for _, address := range []string{"http://notes.example.org", "notes.example.org", "", "https://notes.example.org/knoten", "https://nötes.example.org", "https://notes.example.org:0", "https://my_notes.example.org"} {
		h.requireFailure("usage", "device", "add", "--public-url", address)
	}
	h.requireFailure("usage", "device", "add", "laptop")
	if text := h.succeed("device", "add"); !strings.Contains(text, "http://127.0.0.1:7979") || !strings.Contains(text, "the password") || !strings.Contains(text, "Only this computer") {
		t.Errorf("got %s", text)
	}
	if text := h.succeed("device", "add", "--public-url", "https://notes.example.org"); strings.Contains(text, "Only this computer") {
		t.Errorf("got %s", text)
	}
	s := h.serve()
	code, err := access.ReadPairingCode(h.json("device", "add", "--public-url", s.start.text("url")).text("code"))
	if err != nil || code.Address != s.start.text("url") {
		t.Fatalf("the address is %q, %v", code.Address, err)
	}
	var paired struct{ Token string }
	answer := s.require(http.StatusOK, `"name":"laptop"`, "POST", "/api/v1/pair", `{"secret":"`+code.Secret+`","name":"laptop"}`, "")
	if err := json.Unmarshal([]byte(answer), &paired); err != nil {
		t.Fatal(err)
	}
	login := "Authorization: Bearer " + paired.Token
	s.require(http.StatusOK, `"device":"laptop"`, "GET", "/api/v1/sync", "", login)
	h.succeed("device", "remove", "laptop")
	s.require(http.StatusUnauthorized, "", "GET", "/api/v1/sync", "", login)
	s.stop()
	h.requireFailure("not_found", "device", "remove", "laptop")
	h.pair("laptop")
	list := h.succeed("device", "list")
	for _, part := range []string{"REMOVED", "last used", "never used"} {
		if !strings.Contains(list, part) {
			t.Errorf("%q is not in\n%s", part, list)
		}
	}
	for _, text := range []string{list, h.run("device", "list", "--json").output, s.log.String()} {
		if strings.Contains(text, "knoten_") {
			t.Errorf("a secret is shown:\n%s", text)
		}
	}
	h.json("device", "list").require("total", "2")
}

// A name can be the id of another device. The id then decides, so that it always means the same device.
func TestRemovingADeviceByID(t *testing.T) {
	h := newVault(t)
	h.pair("laptop")
	laptop := h.json("device", "list").text("data.0.id")
	h.pair(laptop)
	requireRemoved := func(argument, id, name string) {
		t.Helper()
		removed := h.json("device", "remove", argument)
		removed.require("id", id)
		removed.require("name", name)
	}
	other := h.json("device", "list").text("data.0.id")
	if other == laptop {
		other = h.json("device", "list").text("data.1.id")
	}
	requireRemoved(laptop, laptop, "laptop")
	requireRemoved(laptop, laptop, "laptop")
	requireRemoved(other, other, laptop)
	h.requireFailure("not_found", "device", "remove", "laptop")
}

// The server and commands change the notes at the same time, and nothing is lost.
func TestServerAndCommandsWriteTogether(t *testing.T) {
	h := newVault(t)
	shared := h.create("Shared")
	login := "Authorization: Bearer " + h.json("token", "create", "helper", "--access", "write").text("token")
	s := h.serve()
	const each = 15
	var group sync.WaitGroup
	for writer := range 2 {
		group.Go(func() {
			for number := range each {
				title := fmt.Sprintf("Server %d %d", writer, number)
				for path, body := range map[string]string{"/api/v1/notes": `{"title":"` + title + `"}`, "/api/v1/notes/" + shared + "/append": `{"body":"` + title + `."}`} {
					if status, content, err := s.ask("POST", path, body, login); err != nil || status != http.StatusOK {
						t.Errorf("%s: got %d %s, %v", title, status, content, err)
					}
				}
			}
		})
		group.Go(func() {
			for number := range each {
				title := fmt.Sprintf("Command %d %d", writer, number)
				for _, arguments := range [][]string{{"create", title}, {"append", "Shared", "--body", title + "."}} {
					if got := h.run(arguments...); got.code != 0 {
						t.Errorf("%s: %s", got.command, got.errors)
					}
				}
			}
		})
	}
	group.Wait()
	s.stop()
	body := h.json("read", "Shared").text("body")
	for writer := range 2 {
		for number := range each {
			for _, who := range []string{"Server", "Command"} {
				title := fmt.Sprintf("%s %d %d", who, writer, number)
				if strings.Count(body, title+".") != 1 {
					t.Errorf("%q is %d times in the shared note", title, strings.Count(body, title+"."))
				}
			}
		}
	}
	h.json("status").require("notes", fmt.Sprint(4*each+1))
	h.succeed("check")
}

// What the server has confirmed is still there after it was killed.
func TestKilledServerLosesNothingConfirmed(t *testing.T) {
	h := newVault(t)
	login := "Authorization: Bearer " + h.json("token", "create", "helper", "--access", "write").text("token")
	confirmed := map[string]string{} // Bodies by id.
	for round := range 3 {
		s := h.serve()
		var group sync.WaitGroup
		var mutex sync.Mutex
		for writer := range 4 {
			group.Go(func() {
				for number := 0; ; number++ {
					body := fmt.Sprintf("round %d, writer %d, number %d", round, writer, number)
					status, content, err := s.ask("POST", "/api/v1/notes", `{"title":"`+body+`","body":"`+body+`"}`, login)
					var note struct{ ID string }
					if err != nil || status != http.StatusOK || json.Unmarshal([]byte(content), &note) != nil {
						return
					}
					mutex.Lock()
					confirmed[note.ID] = body
					mutex.Unlock()
				}
			})
		}
		time.Sleep(time.Duration(300+200*round) * time.Millisecond)
		s.process.Process.Kill()
		s.process.Wait()
		group.Wait()
	}
	if len(confirmed) < 3 {
		t.Fatalf("only %d notes were confirmed", len(confirmed))
	}
	t.Logf("%d notes were confirmed", len(confirmed))
	h.succeed("check")
	s := h.serve()
	for id, body := range confirmed {
		s.require(http.StatusOK, `"body":"`+body+`"`, "GET", "/api/v1/notes/"+id, "", login)
	}
	s.stop()
}
