package cli

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func TestBodiesAreKeptByteForByte(t *testing.T) {
	h := newVault(t)
	for name, body := range map[string]string{
		"empty": "", "no last line end": "a", "Windows line ends": "a\r\nb\r\n", "mark at the start": "\uFEFFa", "NUL": "a\x00b", "shell": "$HOME `ls` \"q\" 'q' \\n #tag",
		"dashes": "--json", "spaces": "  \n\n a \t\n", "terminal": "\x1b[31mred\u009b0m\u202Eltr", "HTML": "<b>&amp;</b>",
	} {
		h.create("From a file: "+name, "--body-file", h.write("body.md", body))
		if got := h.runWithInput(body, "create", "From input: "+name, "--body-file", "-", "--json"); got.code != 0 {
			t.Fatalf("%s: %s", got.command, got.output)
		}
		titles := []string{"From a file: " + name, "From input: " + name}
		if !strings.Contains(body, "\x00") {
			h.create("From an argument: "+name, "--body", body)
			titles = append(titles, "From an argument: "+name)
		}
		for _, title := range titles {
			if got := h.json("read", title).text("body"); got != body {
				t.Errorf("%s: got %q, want %q", title, got, body)
			}
		}
	}
	h.create("Edited", "--body", "x")
	h.json("edit", "Edited", "--from", h.revision("Edited"), "--body-file", h.write("body.md", "\r\n\x1b"))
	if got := h.json("read", "Edited").text("body"); got != "\r\n\x1b" {
		t.Errorf("got %q", got)
	}
}

func TestTextThatIsNotUTF8(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("this system changes such arguments and file names")
	}
	h := newVault(t)
	h.create("Tree")
	bad := h.write("bad.md", "caf\xe9")
	for _, arguments := range [][]string{{"create", "caf\xe9"}, {"create", "A", "--body", "caf\xe9"}, {"create", "A", "--body-file", bad}, {"read", "caf\xe9"},
		{"edit", "Tree", "--from", h.revision("Tree"), "--body-file", bad}, {"append", "Tree", "--body-file", bad}, {"create", "A", "--set-property", "k=\xe9"},
		{"create", "A", "--set-property-json", "k=\"\xe9\""}, {"create", "A", "--alias", "\xe9"}, {"create", "A", "--kind", "\xe9"}, {"create", "--batch", bad}, {"inbox", "add", "caf\xe9"},
		{"rename", "Tree", "\xe9"}, {"upload", bad, "--name", "\xe9"}, {"create", "--batch", h.write("half.json", "[{\"title\":\"\xe9\"}]")}} {
		h.requireFailure("invalid", arguments...)
	}
	h.requireFailure("usage", "list", "--agent", "\xe9")
	h.requireFailure("not_found", "history", "show", "\xe9")
	h.requireFailure("not_found", "download", "\xe9")
	h.requireFailure("usage", "\xe9")
	h.requireFailure("file", "upload", "missing-\xe9")
	h.json("search", "\xe9").require("total", "0")
	h.json("list", "--kind", "\xe9", "--tag", "\xe9").require("total", "0")
	h.json("list").require("total", "1")
}

// Notes and files can hold sequences that would control the terminal.
func TestNothingControlsTheTerminal(t *testing.T) {
	h := newVault(t)
	const hostile = "\x1b]0;title\x07\x1b[2J\u009b31m\x7f\b\u202Edetrever\r"
	h.create("Tree \u202Eeert", "--body", "word "+hostile+" [[Link "+strings.ReplaceAll(hostile, "]", "")+"|text\x1b]] #tag", "--set-property", "k="+hostile)
	id := h.json("list").text("data.0.id")
	h.create("Other", "--body", "[[Tree \u202Eeert]]")
	check := func(got answer) {
		t.Helper()
		for _, r := range got.output + got.errors {
			if r != '\n' && isUnsafe(r) {
				t.Errorf("%s prints %U in %q", got.command, r, got.output+got.errors)
				return
			}
		}
	}
	for _, arguments := range [][]string{{"read", id}, {"list"}, {"search", "word"}, {"links", id}, {"backlinks", id}, {"graph", id}, {"unresolved"}, {"tags"}, {"history", id},
		{"history", "show", h.revision(id)}, {"read", "Tree eert"}, {"read", hostile}, {hostile}, {"read", "--" + hostile}, {"list", "--limit", hostile}, {"list", "--agent", hostile},
		{"create", "tree \u202Eeert"}, {"upload", hostile}, {"list", "--database", hostile}, {"delete", id}, {"trash"}, {"purge", id}} {
		check(h.run(arguments...))
		got := h.run(append([]string{"--json"}, arguments...)...)
		check(got)
		got.document()
	}
}

func TestEditsNeverLoseText(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body", "first", "--set-property", "kept=yes")
	old := h.revision("Tree")
	h.json("edit", "Tree", "--from", old, "--body", "second")
	current := h.revision("Tree")

	got := h.runWithInput("my long text", "edit", "Tree", "--from", old, "--body-file", "-", "--json").requireKind("conflict")
	got.require("current_revision", current)
	kept := got.text("text_file")
	if h.readFile(kept) != "my long text" {
		t.Errorf("the text was not kept in %s", kept)
	}
	for _, path := range []string{kept, filepath.Dir(kept)} {
		if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("others can read %s: %v, %v", path, info, err)
		}
	}
	mine := h.write("mine.md", "mine")
	h.requireFailure("conflict", "edit", "Tree", "--from", old, "--body-file", mine).require("text_file", mine)
	if message := h.run("edit", "Tree", "--from", old, "--body", "argument").errors; !strings.Contains(message, "Your text is in ") {
		t.Errorf("got %s", message)
	}
	found := h.json("read", "Tree")
	found.require("body", "second")
	found.require("properties.kept", "yes")
	h.requireFailure("conflict", "rename", "Tree", "Bush", "--from", old)
}

func TestTextsAreKeptAfterEveryFailure(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body", "first")
	h.create("Taken")
	revision := h.revision("Tree")
	const text = "my long text"
	for _, test := range []struct {
		home      *home
		kind      string
		arguments []string
	}{
		{h, "title_taken", []string{"create", "Taken"}},
		{h, "title_taken", []string{"edit", "Tree", "--from", revision, "--title", "Taken"}},
		{h, "not_found", []string{"edit", "Missing", "--from", revision}},
		{h, "not_found", []string{"append", "Missing"}},
		{h, "usage", []string{"edit", "Tree", "--from", revision, "--set-property", "novalue"}},
		{h, "forbidden", []string{"append", "Tree", "--agent", "helper", "--access", "read"}},
		{h, "key", []string{"inbox", "add", "--key-file", h.path("missing.key")}},
		{h, "no_database", []string{"create", "A", "--database", h.path("missing.db")}},
	} {
		found := test.home.runWithInput(text, append(test.arguments, "--body-file", "-", "--json")...).requireKind(test.kind)
		if kept := h.readFile(found.text("text_file")); kept != text {
			t.Errorf("%q: kept %q", test.arguments, kept)
		}
	}
	// A file of the user and an argument are still there.
	mine := h.write("mine.md", text)
	for _, arguments := range [][]string{{"--body-file", mine}, {"--body", text}} {
		if got := h.run(append([]string{"create", "Taken", "--json"}, arguments...)...); strings.Contains(got.output, "text_file") {
			t.Errorf("got %s", got.output)
		}
	}
	tooLong := h.runWithInput(strings.Repeat("a", notes.MaxBodySize+100), "create", "A", "--body-file", "-", "--json").requireKind("over_limit")
	tooLong.require("text_is_cut", "true")

	batch := h.runWithInput(`[{"title":"Taken","body":"one"}, {"titel":"X","body":"two"}, {"title":"Taken"}]`, "create", "--batch", "-", "--json").document()
	if kept := h.readFile(batch.text("data.0.text_file")); kept != "one" {
		t.Errorf("kept %q", kept)
	}
	if kept := h.readFile(batch.text("data.1.batch_file")); kept != `{"titel":"X","body":"two"}` {
		t.Errorf("kept %q", kept)
	}
	if _, isNamed := batch.get("data.2").(map[string]any)["text_file"]; isNamed {
		t.Error("an item without a text has a file")
	}
	broken := h.runWithInput(`[{"title":`, "create", "--batch", "-", "--json").requireKind("invalid")
	if kept := h.readFile(broken.text("batch_file")); kept != `[{"title":` {
		t.Errorf("kept %q", kept)
	}
	noDatabase := h.runWithInput(`[{"title":"A"}]`, "create", "--batch", "-", "--json", "--database", h.path("missing.db")).requireKind("no_database")
	if kept := h.readFile(noDatabase.text("batch_file")); kept != `[{"title":"A"}]` {
		t.Errorf("kept %q", kept)
	}
	for _, found := range []document{batch, broken, noDatabase} {
		if fields, isRow := found.value.(map[string]any); isRow && fields["text_file"] != nil {
			t.Errorf("a batch is called the text of a note: %v", fields)
		}
	}
	if _, isNamed := batch.get("data.1").(map[string]any)["text_file"]; isNamed {
		t.Error("an item that cannot be read is called the text of a note")
	}

	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return
	}
	// There is no place for the text, and the revision is still told.
	h.json("append", "Tree", "--body", "theirs")
	if err := os.Mkdir(h.path("closed"), 0o500); err != nil {
		t.Fatal(err)
	}
	nowhere := h.with("TMPDIR="+h.path("closed")).runWithInput(text, "edit", "Tree", "--from", revision, "--body-file", "-", "--json").requireKind("conflict")
	nowhere.require("current_revision", h.revision("Tree"))
	if message := nowhere.text("message"); !strings.Contains(message, "could not be kept") {
		t.Errorf("got %s", message)
	}
}

// A shell can put a deleted file behind /dev/stdin and /dev/fd/7.
func TestTextsFromDeletedFilesAreKept(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux was looked at")
	}
	h := newVault(t)
	h.create("Tree")
	old := h.revision("Tree")
	h.json("append", "Tree", "--body", "theirs")
	for _, name := range []string{"/dev/stdin", "/dev/fd/0", "/proc/self/fd/0"} {
		file, err := os.Open(h.write("deleted.md", "mine"))
		if err != nil {
			t.Fatal(err)
		}
		os.Remove(file.Name())
		process := h.process("edit", "Tree", "--from", old, "--body-file", name, "--json")
		var output, errorOutput bytes.Buffer
		process.Stdin, process.Stdout, process.Stderr = file, &output, &errorOutput
		err = process.Run()
		file.Close()
		found := h.answer(process, &output, &errorOutput, err).requireKind("conflict")
		if path := found.text("text_file"); path == name || h.readFile(path) != "mine" {
			t.Errorf("%s: the text is not in %s", name, path)
		}
	}
}

func TestNothingChanged(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body", "text")
	revision := h.revision("Tree")
	for _, arguments := range [][]string{{"edit", "Tree", "--from", revision, "--body", "text"}, {"append", "Tree", "--body", ""}, {"rename", "Tree", "Tree"},
		{"unhide", "Tree"}, {"revert", "Tree", revision}} {
		found := h.json(arguments...)
		found.require("changed", "false")
		found.require("revision", revision)
		if text := h.succeed(arguments...); !strings.HasPrefix(text, "Nothing changed") {
			t.Errorf("%q: got %s", arguments, text)
		}
	}
	batch := h.write("batch.json", fmt.Sprintf(`[{"note":"Tree","from":%q,"body":"text"}, {"note":"Tree","from":%q,"body":"new"}]`, revision, revision))
	found := h.json("edit", "--batch", batch)
	found.require("data.0.changed", "false")
	found.require("data.1.changed", "true")
	// Only the API has this field.
	batch = h.write("batch.json", `[{"note":"Tree","from":"R","new_revision":true}]`)
	h.run("edit", "--batch", batch, "--json").document().require("data.0.error", "invalid")
}

func TestEditor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the editor of this test is a shell script")
	}
	h := newVault(t)
	h.create("Tree", "--body", "first\n")
	key := strings.TrimSpace(h.readFile(h.path("notes.key")))
	edit := func(script string) answer {
		t.Helper()
		editor := h.write("editor.sh", script)
		return h.with("EDITOR=sh "+editor, store.KeyVariable+"="+key, strings.ToLower(store.KeyVariable)+"="+key).run("edit", "Tree")
	}
	leftBehind := func() (texts []string) {
		found, _ := filepath.Glob(h.path("tmp/*/note.md"))
		for _, path := range found {
			texts = append(texts, h.readFile(path))
			os.RemoveAll(filepath.Dir(path))
		}
		return texts
	}
	noted := func(got answer, want string) {
		t.Helper()
		if texts := leftBehind(); len(texts) != 1 || texts[0] != want || !strings.Contains(got.errors+got.output, h.path("tmp")) {
			t.Errorf("%s%s: kept %q, want %q, named", got.output, got.errors, texts, want)
		}
	}
	if got := edit(`env > "` + h.path("editor.env") + `"; echo second >> "$1"`); got.code != 0 {
		t.Fatalf("got %s", got.errors)
	}
	h.json("read", "Tree").require("body", "first\nsecond\n")
	if strings.Contains(h.readFile(h.path("editor.env")), key) {
		t.Error("the editor gets the key")
	}
	if texts := leftBehind(); len(texts) > 0 {
		t.Errorf("texts were left behind: %q", texts)
	}
	// Like an editor that returns before the user has written anything.
	before := h.revision("Tree")
	got := edit("true")
	if h.revision("Tree") != before || got.code != 0 || strings.Contains(got.output, "Saved") || !strings.Contains(got.output, "code --wait") || !strings.Contains(got.output, "not encrypted. Delete it") {
		t.Errorf("exit code %d, %s%s", got.code, got.output, got.errors)
	}
	noted(got, "first\nsecond\n")
	if got := edit(`rm "$1"`); got.code != exitUserError || !strings.Contains(got.errors, "left no text") {
		t.Errorf("exit code %d, %s", got.code, got.errors)
	}
	// The terminal sends these to knoten too.
	for _, name := range []string{"INT", "QUIT", "HUP"} {
		got := edit(fmt.Sprintf(`kill -%s $PPID; sleep 0.1; kill -%s $PPID; sleep 0.1; echo %s >> "$1"`, name, name, name))
		if body := h.json("read", "Tree").text("body"); got.code != 0 || !strings.HasSuffix(body, "\n"+name+"\n") {
			t.Errorf("SIG%s: exit code %d, %s, the note is %q", name, got.code, got.errors, body)
		}
	}
	h.json("edit", "Tree", "--from", h.revision("Tree"), "--body", "first\nsecond\n")
	// Someone stops knoten itself, and insists.
	got = edit(`kill -TERM $PPID; sleep 0.1; kill -TERM $PPID; sleep 0.1; echo more >> "$1"`)
	if got.code != exitSystemError || strings.Contains(got.errors, "context") {
		t.Errorf("exit code %d, %s", got.code, got.errors)
	}
	noted(got, "first\nsecond\nmore\n")
	for script, wantCode := range map[string]int{
		`echo mine > "$1"; exit 3`: exitUserError,
		`printf 'caf\351' > "$1"`:  exitUserError,
		os.Args[0] + ` append Tree --body theirs >/dev/null; echo mine > "$1"`: exitUserError,
	} {
		got := edit(script)
		if texts := leftBehind(); got.code != wantCode || len(texts) != 1 || !strings.Contains(got.errors, "ext is in ") {
			t.Errorf("%s: exit code %d, %s, kept %q", script, got.code, got.errors, texts)
		}
	}
	h.json("read", "Tree").require("body", "first\nsecond\ntheirs")
	h.requireFailure("usage", "edit", "Tree") // Without an editor.
}

func TestBatches(t *testing.T) {
	h := newVault(t)
	got := h.runWithInput(`[{"title":"A","body":"a\r\n","aliases":["AA"],"kind":"entity","properties":{"type":"topic","n":1.50}}, {"title":"a"}, {"title":"B","titel":1}, {"title":"C","title":"D"},
		{"title":"\ud800"}, 5, {"title":"E","hidden":true}]`, "create", "--batch", "-", "--json")
	found := got.document()
	found.require("total", "7")
	found.require("failed", "5")
	for position, want := range []string{"", "title_taken", "invalid", "invalid", "invalid", "invalid", ""} {
		path := fmt.Sprintf("data.%d.", position)
		found.require(path+"index", fmt.Sprint(position))
		found.require(path+"ok", fmt.Sprint(want == ""))
		if want != "" {
			found.require(path+"error", want)
		}
	}
	if got.code != exitUserError {
		t.Errorf("exit code %d", got.code)
	}
	note := h.json("read", "AA")
	note.require("body", "a\r\n")
	note.require("properties.n", "1.50")
	h.json("read", "E").require("hidden", "true")

	revision := h.revision("A")
	batch := fmt.Sprintf(`[{"note":"A","from":%q,"title":"A2","set_properties":{"m":[1]},"unset_properties":["n"],"aliases":[]}, {"note":"A2","from":%q,"body":"lost?"}, {"note":"E"}]`, revision, revision)
	got = h.runWithInput(batch, "edit", "--batch", "-", "--json")
	found = got.document()
	found.require("data.0.title", "A2")
	found.require("data.1.error", "conflict")
	if kept := h.readFile(found.text("data.1.text_file")); kept != "lost?" {
		t.Errorf("kept %q", kept)
	}
	found.require("data.2.error", "usage")
	// From a file, too, an item only names its own text.
	found = h.run("edit", "--batch", h.write("batch.json", batch), "--json").document()
	found.require("data.1.error", "conflict")
	if kept := h.readFile(found.text("data.1.text_file")); kept != "lost?" {
		t.Errorf("kept %q", kept)
	}
	note = h.json("read", "A2")
	note.require("body", "a\r\n")
	note.require("properties.m.0", "1")
	note.require("aliases.0", "A")
	if properties := note.get("properties").(map[string]any); len(properties) != 2 {
		t.Errorf("got the properties %v", properties)
	}
	if text := h.run("edit", "--batch", h.write("batch.json", `[]`)); text.code != 0 || text.output != "0 saved, 0 failed\n" {
		t.Errorf("got %d, %q", text.code, text.output)
	}
	h.requireFailure("invalid", "create", "--batch", h.write("batch.json", `null`))
	h.requireFailure("invalid", "create", "--batch", h.write("batch.json", `[] []`))
	// The decoder of Go ignores case, also for letters that only become the same one in capitals.
	for _, item := range []string{`{"title":"F","Title":"G"}`, `{"title":"F","aliases":["f"],"alia\u017fes":["g"]}`} {
		h.runWithInput("["+item+"]", "create", "--batch", "-", "--json").document().require("data.0.error", "invalid")
	}
	h.requireFailure("not_found", "read", "F")
}

// Opening a named pipe that nobody writes to waits for ever, and not even Ctrl+C ends that.
func TestNamedPipesAreRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such files")
	}
	h := newVault(t)
	pipe := h.path("pipe")
	if output, err := exec.Command("mkfifo", "-m", "600", pipe).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	h.requireFailure("key", "list", "--key-file", pipe)
	h.requireFailure("not_a_database", "backup", "restore", pipe, "--yes")
	h.requireFailure("not_a_database", "list", "--database", pipe)
}

// Close titles need a look at every title, so a batch must not ask for them each time.
func TestBatchesLookForFewCloseTitles(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	items := strings.Repeat(`{"note":"Treee","from":"R"},`, 30)
	found := h.runWithInput("["+strings.TrimSuffix(items, ",")+"]", "edit", "--batch", "-", "--json").document()
	hints := 0
	for _, row := range found.get("data").([]any) {
		if _, hasHint := row.(map[string]any)["close_titles"]; hasHint {
			hints++
		}
	}
	if hints < 1 || hints > 5 {
		t.Errorf("%d items have close titles", hints)
	}
}

func TestInbox(t *testing.T) {
	h := newVault(t)
	file := h.write("work/plan.txt", "content")
	for _, test := range []struct {
		arguments []string
		title     string // What the title contains.
		body      string // What the body contains.
	}{
		{[]string{"plan.txt"}, " inbox plan", "[plan.txt](attachment:"},
		{[]string{"plan.txt", "--as-text"}, " inbox plan-txt", "plan.txt"},
		{[]string{file, "--as-file"}, " inbox plan 2", "[plan.txt](attachment:"},
		{[]string{"https://example.org/A/page?x=1#part"}, " inbox example-org-a-page", "https://example.org/A/page?x=1#part"},
		{[]string{"--body-file", h.write("text.md", "```\nnot closed")}, " inbox note", "```\nnot closed"},
		{[]string{"Élan & l'été, a title that is much longer than the limit"}, " inbox élan-l-été-a-title-that-is-much-longer", "Élan"},
	} {
		note := h.json("read", h.json(append([]string{"inbox", "add"}, test.arguments...)...).text("id"))
		if title := note.text("title"); !strings.HasSuffix(title, test.title) && !strings.HasSuffix(title, test.title+" 2") {
			t.Errorf("%q: got the title %q", test.arguments, title)
		}
		if body := note.text("body"); !strings.HasPrefix(body, test.body) {
			t.Errorf("%q: got %q", test.arguments, body)
		}
	}
	h.json("inbox", "list").require("total", "6")
	h.json("tags").require("total", "0")
}

func TestBackupAndRestore(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	h.succeed("backup", h.path("copy.db"))
	h.create("Later")
	replaced := h.json("backup", "restore", h.path("copy.db"), "--yes").text("replaced")
	h.json("list").require("total", "1")
	h.succeed("backup", "restore", replaced, "--yes")
	h.json("list").require("total", "2")
	// On a new computer there is only a backup and the key.
	h.json("backup", "restore", h.path("copy.db"), "--yes", "--database", h.path("new/place/notes.db")).require("replaced", "<nil>")
	h.json("list", "--database", h.path("new/place/notes.db")).require("total", "1")
	// A backup with another key is refused before anything is replaced.
	other := h.with(databaseVariable+"="+h.path("other.db"), keyFileVariable+"="+h.path("other.key"))
	other.succeed("init")
	h.requireFailure("key", "backup", "restore", h.path("other.db"), "--yes")
	h.json("list").require("total", "2")
	// The key of the restored database can be another one, or none, and then knoten says so.
	restore := []string{"backup", "restore", h.path("other.db"), "--yes", "--key-file", h.path("other.key")}
	found := h.json(restore...)
	found.require("key_changed", "<nil>") // A damaged database would look the same.
	found.require("encrypted", "true")
	h.requireFailure("key", "list")
	if text := h.succeed("backup", "restore", h.path("copy.db"), "--yes"); !strings.Contains(text, "it had another key, or it is damaged") {
		t.Errorf("got %s", text)
	}
	h.succeed("init", "--plain", "--database", h.path("plain.db"))
	if text := h.succeed("backup", "restore", h.path("plain.db"), "--yes"); !strings.Contains(text, "not encrypted") {
		t.Errorf("got %s", text)
	}
	h.json("backup", "restore", h.path("copy.db"), "--yes").require("key_changed", "true")
	// With a damaged start, nobody can tell whether the key was the same.
	content := []byte(h.readFile(h.path("notes.db")))
	for position := range 100 {
		content[position] ^= 0xff
	}
	h.write("notes.db", string(content))
	h.json("backup", "restore", h.path("copy.db"), "--yes").require("key_changed", "<nil>")
	h.json("list").require("total", "1")
}

// A program that is killed cannot tidy up, so a file must not have its name before it is complete.
func TestFilesAreWrittenWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	failure := errors.New("stopped")
	for _, replaces := range []bool{false, true} {
		err := writeWhole(path, replaces, 0o644, func(file io.Writer) error {
			io.WriteString(file, "a part")
			if content, err := os.ReadFile(path); err == nil && string(content) != "old" {
				t.Errorf("replaces %t: %q has the name already", replaces, content)
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Errorf("got %v", err)
		}
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Another program creates the file meanwhile.
	contested := filepath.Join(t.TempDir(), "file")
	err := writeWhole(contested, false, 0o644, func(file io.Writer) error {
		_, err := io.WriteString(file, "of knoten")
		return errors.Join(err, os.WriteFile(contested, []byte("of a person"), 0o600))
	})
	if left, readErr := os.ReadFile(contested); !errors.Is(err, fs.ErrExist) || readErr != nil || string(left) != "of a person" {
		t.Errorf("%v, %v, %q", err, readErr, left)
	}
	write := func(file io.Writer) error { _, err := io.WriteString(file, "new"); return err }
	if err := writeWhole(path, false, 0o644, write); !errors.Is(err, fs.ErrExist) {
		t.Errorf("got %v", err)
	}
	if err := writeWhole(path, true, 0o644, write); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	content, readErr := os.ReadFile(path)
	if err != nil || readErr != nil || len(entries) != 1 || string(content) != "new" {
		t.Errorf("%v, %v, %d files, %q", err, readErr, len(entries), content)
	}
}

func TestAnotherProgramHoldsTheLock(t *testing.T) {
	t.Parallel() // It waits for ten seconds.
	h := newVault(t)
	h.create("Tree")
	opened := h.openStore()
	defer opened.Close()
	err := opened.Write(t.Context(), func(*sql.Tx) error {
		got := h.runWithInput("my text", "append", "Tree", "--body-file", "-", "--json")
		found := got.requireKind("in_use")
		if !strings.Contains(found.text("message"), "try again") || got.code != exitSystemError || h.readFile(found.text("text_file")) != "my text" {
			t.Errorf("exit code %d, %s", got.code, got.output)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCleaningAttachments(t *testing.T) {
	h := newVault(t)
	unused := h.json("upload", h.write("unused.txt", "unused")).text("hash")
	used := h.json("upload", h.write("used.txt", "used"))
	h.create("Tree", "--body", used.text("link"))
	h.json("attachments", "clean", "--yes").require("removed", "0")

	for _, variable := range h.environment { // In this process, because only here the clock can be changed.
		name, value, _ := strings.Cut(variable, "=")
		t.Setenv(name, value)
	}
	var output bytes.Buffer
	later := newProgram(strings.NewReader(""), &output, io.Discard)
	later.now = func() time.Time { return time.Now().Add(unusedAge + time.Minute) }
	if code := later.run(t.Context(), []string{"attachments", "clean", "--yes", "--json"}); code != 0 || output.String() != "{\"removed\":1}\n" {
		t.Errorf("exit code %d, %s", code, output.String())
	}
	h.requireFailure("not_found", "download", unused)
	h.json("download", used.text("hash"), "-o", h.path("again.txt"))
	h.requireFailure("exists", "download", used.text("hash"), "-o", h.path("again.txt"))
	if h.readFile(h.path("again.txt")) != "used" {
		t.Error("the file changed")
	}
}

// Without a person to answer, nothing that cannot be undone happens.
func TestConfirmation(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	h.succeed("delete", "Tree")
	h.succeed("backup", h.path("copy.db"))
	for _, arguments := range [][]string{{"purge", "Tree"}, {"attachments", "clean"}, {"backup", "restore", h.path("copy.db")}} {
		h.requireFailure("confirmation_needed", arguments...)
		h.runWithInput("y\n", arguments...) // From a pipe, not from a person.
		process := h.process(arguments...)  // The null device ends at once.
		if err := process.Run(); err == nil {
			t.Errorf("%s: it was done", process.Args[1:])
		}
	}
	h.json("trash").require("total", "1")
}

func TestPurgeWarnsOfAHiddenNote(t *testing.T) {
	h := newVault(t)
	h.create("Seen")
	h.create("Secret", "--hidden")
	for title, isHidden := range map[string]bool{"Seen": false, "Secret": true} {
		h.succeed("delete", title)
		message := h.requireFailure("confirmation_needed", "purge", title).text("message")
		if strings.Contains(message, "agents may still be able to read it on the server") != isHidden {
			t.Errorf("%s: got %s", title, message)
		}
		h.succeed("purge", title, "--yes")
	}
}

func TestStopping(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send Ctrl+C to one process")
	}
	h := newVault(t)
	h.create("Tree")
	stop := func(input io.Reader, arguments ...string) answer {
		t.Helper()
		process := h.process(arguments...)
		var output, errorOutput bytes.Buffer
		process.Stdin, process.Stdout, process.Stderr = input, &output, &errorOutput
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(700 * time.Millisecond)
		signalled := time.Now()
		if err := process.Process.Signal(os.Interrupt); err != nil {
			t.Fatalf("%s: it had already ended: %v", arguments, err)
		}
		err := process.Wait()
		if waited := time.Since(signalled); waited > 5*time.Second {
			t.Errorf("%s: it went on for %v", arguments, waited)
		}
		return h.answer(process, &output, &errorOutput, err)
	}
	require := func(got answer) {
		t.Helper()
		if got.requireKind("stopped"); got.code != exitSystemError || strings.Contains(got.output, "context") || strings.Contains(got.output, "sqlite") {
			t.Errorf("%s: exit code %d, %s", got.command, got.code, got.output)
		}
	}

	// Another program holds the lock, so each of these waits.
	opened := h.openStore()
	defer opened.Close()
	release, isLocked, ended := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		ended <- opened.Write(t.Context(), func(*sql.Tx) error {
			close(isLocked)
			<-release
			return nil
		})
	}()
	<-isLocked
	for _, arguments := range [][]string{{"append", "Tree", "--body", "x"}, {"repair"}, {"upload", h.write("a.txt", "x")}} {
		require(stop(nil, append(arguments, "--json")...))
	}
	close(release)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}

	// Waiting for a text that never comes.
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	require(stop(reader, "create", "Never", "--body-file", "-", "--json"))

	h.json("list").require("total", "1")
	h.json("read", "Tree").require("body", "")
	h.succeed("check")
}

func TestCtrlCWorksAgainAfterTheEditor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the editor of this test is a shell script")
	}
	h := newVault(t)
	h.create("Tree")
	opened := h.openStore()
	defer opened.Close()
	err := opened.Write(t.Context(), func(*sql.Tx) error { // The change waits for this for ten seconds.
		ended := h.path("ended")
		process := h.with("EDITOR=sh "+h.write("editor.sh", `echo mine > "$1"; touch "`+ended+`"`)).process("edit", "Tree")
		var output, errorOutput bytes.Buffer
		process.Stdout, process.Stderr = &output, &errorOutput
		if err := process.Start(); err != nil {
			return err
		}
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(ended); err == nil {
				break
			}
		}
		time.Sleep(700 * time.Millisecond)
		signalled := time.Now()
		if err := process.Process.Signal(os.Interrupt); err != nil {
			return err
		}
		err := process.Wait()
		if waited := time.Since(signalled); waited > 5*time.Second {
			t.Errorf("it went on for %v", waited)
		}
		if got := h.answer(process, &output, &errorOutput, err); got.code != exitSystemError || !strings.Contains(got.errors, "stopped") || !strings.Contains(got.errors, "Your text is in ") {
			t.Errorf("exit code %d, %s", got.code, got.errors)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestClosedOutput(t *testing.T) {
	h := newVault(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	defer writer.Close()
	process := h.process("create", "Tree")
	var errorOutput bytes.Buffer
	process.Stdout, process.Stderr = writer, &errorOutput
	if err := process.Run(); err == nil || strings.Contains(errorOutput.String(), "panic") {
		t.Errorf("got %v, %s", err, errorOutput.String())
	}
	h.json("list").require("total", "1") // The note was saved before.

	if runtime.GOOS != "linux" {
		return
	}
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close()
	process = h.process("create", "Leaf", "--json")
	errorOutput.Reset()
	process.Stdout, process.Stderr = full, &errorOutput
	process.Run()
	if process.ProcessState.ExitCode() != exitSystemError || !strings.Contains(errorOutput.String(), "the command has ended") {
		t.Errorf("exit code %d, %s", process.ProcessState.ExitCode(), errorOutput.String())
	}
	h.json("list").require("total", "2")
	h.succeed("check")
}

func TestGraph(t *testing.T) {
	h := newVault(t)
	h.create("A", "--body", "[[B]] [[B|again]] [[A]]")
	h.create("B", "--body", "[[C]]")
	h.create("C", "--body", "[[A]]")
	h.create("D", "--body", "[[A]]")
	h.create("Far", "--body", "[[D]]")
	for _, test := range []struct{ depth, direction, nodes, edges string }{
		{"0", "both", "A", "A>A"}, {"1", "out", "A B", "A>B A>A"}, {"1", "in", "A C D", "A>A C>A D>A"}, {"2", "out", "A B C", "A>B A>A B>C C>A"},
		{"1", "both", "A B C D", "A>B A>A B>C C>A D>A"}, {"5", "both", "A B C D Far", "A>B A>A B>C C>A D>A Far>D"},
	} {
		found := h.json("graph", "A", "--depth", test.depth, "--direction", test.direction)
		titles := map[any]string{}
		var nodes, edges []string
		for _, node := range found.get("nodes").([]any) {
			fields := node.(map[string]any)
			titles[fields["id"]] = fields["title"].(string)
			nodes = append(nodes, fields["title"].(string))
		}
		for _, edge := range found.get("edges").([]any) {
			fields := edge.(map[string]any)
			edges = append(edges, titles[fields["from"]]+">"+titles[fields["to"]])
		}
		if got := strings.Join(nodes, " "); got != test.nodes {
			t.Errorf("depth %s, %s: got the notes %s, want %s", test.depth, test.direction, got, test.nodes)
		}
		if got := strings.Join(edges, " "); got != test.edges {
			t.Errorf("depth %s, %s: got the links %s, want %s", test.depth, test.direction, got, test.edges)
		}
	}
}
