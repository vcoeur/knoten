package cli

import (
	"bufio"
	"encoding/json"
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
		commandCase{"import", fixed("files"), "there already", map[string]string{"complete": "true", "notes.added": "0", "notes.different": "0"}},
	)
}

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

func TestImportOfTheTrash(t *testing.T) {
	h := newVault(t)
	h.writeAll(map[string]string{"vault/Oak.md": "A tree.", "vault/.trash/Elm.md": "A dead tree."})
	if got := h.succeed("import", h.path("vault"), "--skip-trash"); !strings.Contains(got, "1 deleted notes are left out") {
		t.Error(got)
	}
	h.json("trash").require("total", "0")
	if got := h.succeed("import", h.path("vault")); !strings.Contains(got, "1 of the notes found were deleted") {
		t.Error(got)
	}
	h.json("trash").require("data.0.title", "Elm")
	h.json("list").require("total", "1")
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
