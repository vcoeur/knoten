package cli

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func init() {
	commandCases = append(commandCases,
		commandCase{"export", fixed("files"), "not encrypted", map[string]string{"complete": "true", "encrypted": "false", "removed": "0"}},
		commandCase{"import", fixed("files"), "there already", map[string]string{"complete": "true", "notes.added": "0", "notes.different": "0", "notice": "<nil>", "python_index_path": "<nil>"}},
	)
}

const pythonNote = "---\nkind: permanent\nfamily: permanent\ntitle: Oak\ncreated: \"2026-01-01T00:00:00Z\"\nupdated: \"2026-01-02T00:00:00Z\"\n---\n\nA tree.\n"

func (h *home) writeAll(files map[string]string) {
	h.Helper()
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(h.path(name)), 0o700); err != nil {
			h.Fatal(err)
		}
		h.write(name, content)
	}
}

func TestExportAndImport(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body", "See [[Leaf]]")
	h.create("Leaf", "--hidden", "--body", "secret")
	h.json("export", "all", "--include-hidden").require("notes", "2")
	if got := h.succeed("export", "some"); !strings.HasPrefix(got, "Warning: these files are not encrypted") || !strings.Contains(got, "1 hidden notes are left out") {
		t.Error(got)
	}
	if _, err := os.Stat(h.path("work/some/Leaf.md")); !os.IsNotExist(err) {
		t.Errorf("the hidden note is in the export: %v", err)
	}

	other := newVault(t)
	folder := h.path("work/all")
	if got := other.succeed("import", folder, "--dry-run"); !strings.HasPrefix(got, "Nothing was changed") || !strings.Contains(got, "2 found: 2 to add") {
		t.Error(got)
	}
	other.json("list").require("total", "0")
	if got := other.succeed("import", folder); !strings.Contains(got, "2 of the 2 added notes are the same as their files") {
		t.Error(got)
	}
	other.json("read", "Leaf").require("hidden", "true")

	h.write("work/some/Mine.md", "mine")
	got := h.run("export", "some", "--json")
	if got.code != exitUserError {
		t.Errorf("exit code %d for an export with a foreign file", got.code)
	}
	got.document().require("untouched.0.file", "Mine.md")
	got.document().require("complete", "false")
	h.requireFailure("exists", "export", ".")
	h.requireFailure("file", "import", "nowhere")
	h.requireFailure("file", "export", h.write("a-file", ""))
}

func TestMarkdownForAgents(t *testing.T) {
	h := newVault(t)
	h.create("Open")
	h.create("Closed", "--hidden", "--body", "secret")
	agent := h.with(agentVariable+"=helper", accessVariable+"=read")
	got := agent.succeed("export", "files")
	if strings.Contains(got, "hidden") {
		t.Errorf("the agent learns of hidden notes: %s", got)
	}
	agent.json("export", "files").require("hidden_left_out", "0")
	if _, err := os.Stat(h.path("work/files/Closed.md")); !os.IsNotExist(err) {
		t.Errorf("the agent got the hidden note: %v", err)
	}
	h.requireFailure("forbidden", "export", "more", "--include-hidden", "--agent", "helper")
	h.requireFailure("forbidden", "import", "files", "--agent", "helper")
	if _, err := os.Stat(h.path("work/more")); !os.IsNotExist(err) {
		t.Errorf("the refused export made a folder: %v", err)
	}
}

func TestImportReport(t *testing.T) {
	h := newVault(t)
	files := map[string]string{"vault/Bad.md": "caf\xe9", "vault/a\nb.zip": "x"}
	if runtime.GOOS == "windows" {
		delete(files, "vault/a\nb.zip")
	}
	for number := range 15 {
		files["vault/Note "+string(rune('a'+number))+"#.md"] = "![[p.png]]"
	}
	files["vault/p.png"] = "png"
	h.writeAll(files)
	got := h.run("import", h.path("vault"), "--report", "report.txt")
	attention, links := strings.Index(got.output, "Could not be read"), strings.Index(got.output, "Links to files, which lead to attachments now: 15")
	if got.code != exitUserError || !strings.HasPrefix(got.output, "NOT EVERYTHING was imported") || attention < 0 || links < attention ||
		!strings.Contains(got.output, "Other titles: 15") || !strings.Contains(got.output, "and 5 more") || strings.Contains(got.output, "→") {
		t.Errorf("exit code %d\n%s", got.code, got.output)
	}
	complete := h.readFile(h.path("work/report.txt"))
	if strings.Count(complete, "→") != 15 || strings.Contains(complete, "more\n") || !strings.Contains(complete, "Note o#.md") {
		t.Errorf("the file has\n%s", complete)
	}
	h.requireFailure("exists", "import", h.path("vault"), "--report", "report.txt")
	h.requireFailure("usage", "import", h.path("vault"), "--report", h.path("vault/report.txt"))
	h.requireFailure("file", "import", h.path("vault"), "--report", "none/report.txt")
	if h.readFile(h.path("work/report.txt")) != complete {
		t.Error("the report was replaced")
	}
}

func TestImportNamesNotesThatSeemHidden(t *testing.T) {
	h := newVault(t)
	h.writeAll(map[string]string{"vault/Diary.md": "---\nhidden\u00a0: true\n---\nsecret"})
	if got := h.succeed("import", h.path("vault")); !strings.Contains(got, "AGENTS CAN READ these notes") || !strings.Contains(got, "Diary.md: ") {
		t.Error(got)
	}
}

// writePythonVault writes the index that internal/store uses in its tests, and a file for everything in it that has one. It
// returns the id of a note.
func (h *home) writePythonVault(folder, index string) string {
	h.Helper()
	var made struct {
		Database, Log string
		Notes         []struct {
			ID, Path   string
			Restricted int
			TextHash   string `json:"body_sha256"`
		}
		Trash       []struct{ Path string }
		Attachments []struct {
			Key string `json:"storage_key"`
		}
	}
	if err := json.Unmarshal([]byte(h.readFile("../store/testdata/python-index.json")), &made); err != nil {
		h.Fatal(err)
	}
	unpacked := func(text string) string {
		packed, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(text)))
		if err != nil {
			h.Fatal(err)
		}
		content, err := io.ReadAll(packed)
		if err != nil {
			h.Fatal(err)
		}
		return string(content)
	}
	files := map[string]string{index: unpacked(made.Database), index + "-wal": unpacked(made.Log)}
	id := ""
	for _, note := range made.Notes {
		if note.Restricted == 0 {
			head, _, _ := strings.Cut(pythonNote, "A tree")
			for _, text := range []string{"See [[@ Ada Example]].\n", "A slash.\n", "An engineer.\n", "Sent.\n", "Refused.\n", "Late.\n", "\n"} { // Of make_python_index.py.
				if fmt.Sprintf("%x", sha256.Sum256([]byte(text))) == note.TextHash {
					files[folder+"/"+note.Path], id = head+text, note.ID
				}
			}
		}
	}
	for _, note := range made.Trash {
		files[folder+"/"+note.Path] = pythonNote
	}
	for _, attachment := range made.Attachments {
		files[folder+"/.attachments/"+attachment.Key] = "png"
	}
	h.writeAll(files)
	return id
}

func TestImportOfAPythonVaultLooksForItsIndex(t *testing.T) {
	withoutIndex := newVault(t)
	withoutIndex.writeAll(map[string]string{"kasten/note/! Oak.md": pythonNote})
	if got := withoutIndex.succeed("import", withoutIndex.path("kasten"), "--dry-run"); !strings.HasPrefix(got, "THE PYTHON INDEX WAS NOT USED") ||
		!strings.Contains(got, "--python-index") {
		t.Error(got)
	}

	h := newVault(t)
	id := h.writePythonVault("kasten", "elsewhere/index.sqlite")
	h.requireFailure("file", "import", h.path("kasten"), "--python-index", h.path("none"))
	h.requireFailure("file", "import", h.path("kasten"), "--python-index", h.path("notes.key"))
	h.writeAll(map[string]string{"other/Plain.md": "text"})
	h.requireFailure("file", "import", h.path("other"), "--python-index", h.path("elsewhere/index.sqlite"))
	if got := h.run("import", h.path("other"), "--python-index", h.path("elsewhere/index.sqlite")); !strings.Contains(got.errors, "Of the 6 different texts that it knows, 0 are here") {
		t.Error(got.errors)
	}
	h.json("list").require("total", "0")
	h.json("import", h.path("kasten"), "--python-index", h.path("elsewhere/index.sqlite")).require("python_index", "true")
	h.json("read", id)

	h = newVault(t)
	id = h.writePythonVault("kasten", ".dev-state/cache/index.sqlite")
	h.json("import", h.path("kasten")).require("python_index_path", h.path(".dev-state/cache/index.sqlite"))
	h.json("read", id)

	h = newVault(t)
	id = h.writePythonVault("kasten", "cache/index.sqlite")
	h.with("KNOTEN_CACHE_DIR="+h.path("cache")).json("import", h.path("kasten")).require("python_index_path", h.path("cache/index.sqlite"))
	h.json("read", id)

	if runtime.GOOS != "linux" { // The usual place is another one.
		return
	}
	h = newVault(t)
	h.writePythonVault("kasten", "home/.cache/knoten/index.sqlite")
	h.json("import", h.path("kasten")).require("python_index", "true")
	h.writeAll(map[string]string{"other/note/! Else.md": pythonNote})
	if got := h.succeed("import", h.path("other")); !strings.Contains(got, "the index does not fit this folder") {
		t.Error(got)
	}
	h.write("home/.cache/knoten/index.sqlite", "damaged")
	if got := h.succeed("import", h.path("other")); !strings.Contains(got, "index.sqlite cannot be used") {
		t.Error(got)
	}
}

func TestAPropertyThatDiffersIsNotCalledTheSame(t *testing.T) {
	h := newVault(t)
	h.writePythonVault("kasten", "index.sqlite")
	h.writeAll(map[string]string{"kasten/note/! Tree.md": strings.Replace(pythonNote, "title: Oak", "title: Tree\nyear: 1999", 1)})
	got := h.succeed("import", h.path("kasten"), "--python-index", h.path("index.sqlite"))
	if !strings.Contains(got, "are the same as their files, except for what is listed below") || !strings.Contains(got, `the property year: the file has 1999, which is used, and the index "2026"`) {
		t.Error(got)
	}
	h.json("read", "! Tree").require("properties.year", "1999")
}

// Going on without the index would give the notes other ids for good.
func TestAnIndexInUseStopsTheImport(t *testing.T) {
	h := newVault(t)
	h.writePythonVault("kasten", ".dev-state/cache/index.sqlite")
	t.Setenv("KNOTEN_CACHE_DIR", h.path("none"))
	index := h.path(".dev-state/cache/index.sqlite")
	isDone, writerEnded := make(chan struct{}), make(chan struct{})
	go func() { // Another program that writes all the time.
		defer close(writerEnded)
		for step := 0; ; step++ {
			select {
			case <-isDone:
				return
			default:
				date := time.Unix(int64(1_700_000_000+step), 0)
				os.Chtimes(index, date, date)
			}
		}
	}()
	defer func() { close(isDone); <-writerEnded }()
	for range 200 {
		if _, err := findPythonIndex(t.Context(), h.path("kasten"), optional{}); err != nil {
			if kindOf(err).name != kindInUse {
				t.Error(err)
			}
			return
		}
	}
	t.Error("the import never noticed that the index changes")
}

func TestWatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send Ctrl+C to one process")
	}
	h := newVault(t)
	h.create("Tree")
	process := h.process("export", "files", "--watch", "--json")
	output, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	defer process.Process.Kill()
	lines := make(chan map[string]any)
	go func() {
		defer close(lines)
		for scanner := bufio.NewScanner(output); scanner.Scan(); {
			document := map[string]any{}
			if err := json.Unmarshal(scanner.Bytes(), &document); err != nil {
				t.Errorf("%v in %s", err, scanner.Text())
			}
			lines <- document
		}
	}()
	next := func() map[string]any {
		t.Helper()
		select {
		case document := <-lines:
			return document
		case <-time.After(30 * time.Second):
			t.Fatal("nothing was printed")
			return nil
		}
	}
	if first := next(); first["notes"] != 1.0 || first["complete"] != true {
		t.Errorf("%v", first)
	}
	h.requireFailure("in_use", "export", "files")
	h.create("Leaf", "--body", "green")
	if second := next(); second["notes"] != 2.0 || second["written"] != 1.0 {
		t.Errorf("%v", second)
	}
	if err := process.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if last := next(); last["stopped"] != true {
		t.Errorf("%v", last)
	}
	if err := process.Wait(); err != nil {
		t.Errorf("Ctrl+C is not a success: %v", err)
	}
	if got := h.readFile(h.path("work/files/Leaf.md")); !strings.HasSuffix(got, "green") {
		t.Error(got)
	}
	h.succeed("export", "files")
}
