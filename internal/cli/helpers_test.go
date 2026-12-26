package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/store"
)

const actAsKnoten = "KNOTEN_CLI_TEST_RUN"

// The test program starts itself again as knoten, so that the tests see what a shell sees.
func TestMain(m *testing.M) {
	if os.Getenv(actAsKnoten) != "" {
		os.Exit(Main())
	}
	os.Exit(m.Run())
}

// home is a private place in which knoten runs: no test can reach the real notes of the user.
type home struct {
	*testing.T
	folder      string
	environment []string
}

func newHome(t *testing.T) *home {
	t.Helper()
	h := &home{T: t, folder: t.TempDir()}
	for _, name := range []string{"home", "tmp", "work"} {
		if err := os.Mkdir(h.path(name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.environment = []string{actAsKnoten + "=1", "PATH=" + os.Getenv("PATH"), "HOME=" + h.path("home"), "USERPROFILE=" + h.path("home"),
		"APPDATA=" + h.path("config"), "LOCALAPPDATA=" + h.path("data"), "XDG_CONFIG_HOME=" + h.path("config"), "XDG_DATA_HOME=" + h.path("data"),
		"TMPDIR=" + h.path("tmp"), "TMP=" + h.path("tmp"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT"),
		databaseVariable + "=" + h.path("notes.db"), keyFileVariable + "=" + h.path("notes.key")}
	return h
}

// newVault returns a home with an encrypted database.
func newVault(t *testing.T) *home {
	t.Helper()
	h := newHome(t)
	h.succeed("init")
	return h
}

func (h *home) path(name string) string { return filepath.Join(h.folder, name) }

func (h *home) write(name, content string) string {
	h.Helper()
	path := h.path(name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.Fatal(err)
	}
	return path
}

func (h *home) readFile(path string) string {
	h.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		h.Fatal(err)
	}
	return string(content)
}

// with returns the same home with more environment variables.
func (h *home) with(variables ...string) *home {
	other := *h
	other.environment = slices.Concat(h.environment, variables)
	return &other
}

// answer is what one run of knoten printed, and its exit code.
type answer struct {
	*testing.T
	command        string
	output, errors string
	code           int
}

func (h *home) process(arguments ...string) *exec.Cmd {
	process := exec.Command(os.Args[0], arguments...)
	process.Env, process.Dir = h.environment, h.path("work")
	return process
}

func (h *home) run(arguments ...string) answer {
	h.Helper()
	return h.runWithInput("", arguments...)
}

func (h *home) runWithInput(input string, arguments ...string) answer {
	h.Helper()
	process := h.process(arguments...)
	process.Stdin = strings.NewReader(input)
	var output, errorOutput bytes.Buffer
	process.Stdout, process.Stderr = &output, &errorOutput
	err := process.Run()
	return h.answer(process, &output, &errorOutput, err)
}

// answer also checks what must hold for every run: the key is never shown.
func (h *home) answer(process *exec.Cmd, output, errorOutput *bytes.Buffer, err error) answer {
	h.Helper()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		h.Fatal(err)
	}
	got := answer{h.T, "knoten " + strings.Join(process.Args[1:], " "), output.String(), errorOutput.String(), process.ProcessState.ExitCode()}
	for _, name := range []string{"notes.key", "other.key"} {
		if key, err := os.ReadFile(h.path(name)); err == nil && strings.Contains(got.output+got.errors, strings.TrimSpace(string(key))) {
			h.Errorf("%s: the key is shown", got.command)
		}
	}
	return got
}

// succeed runs a command that must work, and returns what it printed.
func (h *home) succeed(arguments ...string) string {
	h.Helper()
	got := h.run(arguments...)
	if got.code != 0 || got.errors != "" {
		h.Fatalf("%s: exit code %d\n%s%s", got.command, got.code, got.output, got.errors)
	}
	return got.output
}

// json runs a command that must work with --json, and returns its document.
func (h *home) json(arguments ...string) document {
	h.Helper()
	got := h.run(append([]string{"--json"}, arguments...)...)
	if got.code != 0 || got.errors != "" {
		h.Fatalf("%s: exit code %d\n%s%s", got.command, got.code, got.output, got.errors)
	}
	return got.document()
}

// revision returns the current revision of a note.
func (h *home) revision(note string) string {
	h.Helper()
	return h.json("read", note).text("revision")
}

// create makes a note and returns its id.
func (h *home) create(arguments ...string) string {
	h.Helper()
	return h.json(append([]string{"create"}, arguments...)...).text("id")
}

// document is a JSON document. Its fields are found by paths such as data.0.title.
type document struct {
	*testing.T
	value any
}

// document requires that the output is one JSON document and nothing else.
func (a answer) document() document {
	a.Helper()
	decoder := json.NewDecoder(strings.NewReader(a.output))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		a.Fatalf("%s: %v in %q", a.command, err, a.output)
	}
	if _, err := decoder.Token(); err != io.EOF {
		a.Fatalf("%s: there is more than one document in %q", a.command, a.output)
	}
	return document{a.T, value}
}

func (d document) get(path string) any {
	d.Helper()
	value := d.value
	for _, name := range strings.Split(path, ".") {
		switch parent := value.(type) {
		case map[string]any:
			child, exists := parent[name]
			if !exists {
				d.Fatalf("no %s in %v", path, d.value)
			}
			value = child
		case []any:
			position, err := strconv.Atoi(name)
			if err != nil || position >= len(parent) {
				d.Fatalf("no %s in %v", path, d.value)
			}
			value = parent[position]
		default:
			d.Fatalf("no %s in %v", path, d.value)
		}
	}
	return value
}

func (d document) text(path string) string {
	d.Helper()
	return fmt.Sprint(d.get(path))
}

func (d document) require(path, want string) {
	d.Helper()
	if got := d.text(path); got != want {
		d.Errorf("%s is %q, want %q", path, got, want)
	}
}

// requireFailure checks the kind and the exit code of an error, in JSON and as text.
func (h *home) requireFailure(kind string, arguments ...string) document {
	h.Helper()
	wantCode := kindOf(&failure{kind: kind}).code
	asText := h.run(arguments...)
	if asText.code != wantCode || asText.output != "" || !strings.HasPrefix(asText.errors, "Error: ") {
		h.Errorf("%s: exit code %d, want %d\noutput: %s\nerrors: %s", asText.command, asText.code, wantCode, asText.output, asText.errors)
	}
	asJSON := h.run(append([]string{"--json"}, arguments...)...)
	if asJSON.code != wantCode || asJSON.errors != "" {
		h.Errorf("%s: exit code %d, want %d\noutput: %s\nerrors: %s", asJSON.command, asJSON.code, wantCode, asJSON.output, asJSON.errors)
	}
	return asJSON.requireKind(kind)
}

func (a answer) requireKind(kind string) document {
	a.Helper()
	found := a.document()
	if found.text("error") != kind || found.text("code") != strconv.Itoa(a.code) || found.text("message") == "" {
		a.Errorf("%s: got %s, want the error %s", a.command, a.output, kind)
	}
	return found
}

// openStore opens the database of a home in this process.
func (h *home) openStore() *store.Store {
	h.Helper()
	key, err := store.ReadKeyFile(h.path("notes.key"))
	if err != nil {
		h.Fatal(err)
	}
	opened, err := store.Open(h.Context(), h.path("notes.db"), key)
	if err != nil {
		h.Fatal(err)
	}
	return opened
}
