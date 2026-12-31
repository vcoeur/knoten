package vault

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func must[T any](t testing.TB, value T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func newNotebook(t testing.TB) *notes.Notebook {
	t.Helper()
	database, err := store.Create(t.Context(), filepath.Join(t.TempDir(), "notes.db"), store.Key{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	notebook, err := notes.New(t.Context(), database)
	return must(t, notebook, err)
}

func create(t testing.TB, notebook *notes.Notebook, title, body string) notes.Note {
	t.Helper()
	return createFull(t, notebook, notes.Content{Title: title, Body: body}, false)
}

func createFull(t testing.TB, notebook *notes.Notebook, content notes.Content, hidden bool) notes.Note {
	t.Helper()
	note, err := notebook.Create(t.Context(), notes.Owner(), content, hidden)
	return must(t, note, err)
}

func edit(t testing.TB, notebook *notes.Notebook, id string, change notes.Change) notes.Note {
	t.Helper()
	current, err := notebook.Get(t.Context(), notes.Owner(), id)
	must(t, current, err)
	edited, err := notebook.Edit(t.Context(), notes.Owner(), id, current.RevisionID, change)
	return must(t, edited, err)
}

func remove(t testing.TB, notebook *notes.Notebook, id string) {
	t.Helper()
	current, err := notebook.Get(t.Context(), notes.Owner(), id)
	must(t, current, err)
	_, err = notebook.Delete(t.Context(), notes.Owner(), id, current.RevisionID)
	must(t, current, err)
}

func properties(t testing.TB, text string) notes.Properties {
	t.Helper()
	parsed, err := notes.ParseProperties([]byte(text))
	return must(t, parsed, err)
}

func export(t testing.TB, notebook *notes.Notebook, folder string, options ExportOptions) ExportReport {
	t.Helper()
	report, err := Export(t.Context(), notebook, notes.Owner(), folder, options)
	return must(t, report, err)
}

func importFolder(t testing.TB, notebook *notes.Notebook, folder string, options ImportOptions) ImportReport {
	t.Helper()
	report, err := Import(t.Context(), notebook, notes.Owner(), folder, options)
	return must(t, report, err)
}

// contents returns every file of a folder except what knoten keeps for itself.
func contents(t testing.TB, folder string) map[string]string {
	t.Helper()
	return readFolder(t, folder, false)
}

// changingContents is for a folder that an export is changing: a file can be gone between listing the folder and reading the file.
func changingContents(t testing.TB, folder string) map[string]string {
	t.Helper()
	return readFolder(t, folder, true)
}

func readFolder(t testing.TB, folder string, isChanging bool) map[string]string {
	t.Helper()
	found := map[string]string{}
	isGone := func(err error) bool { return isChanging && errors.Is(err, fs.ErrNotExist) }
	err := filepath.WalkDir(folder, func(name string, entry fs.DirEntry, err error) error {
		if isGone(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if entry.IsDir() {
			if entry.Name() == ownFolder {
				return fs.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(folder, name)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(name)
		if isGone(err) {
			return nil
		}
		found[filepath.ToSlash(relative)] = string(content)
		return err
	})
	return must(t, found, err)
}

func writeFiles(t testing.TB, folder string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		target := filepath.Join(folder, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// allNotes returns every note in full, by id, the trash included. What a copy cannot have is left out.
func allNotes(t testing.TB, notebook *notes.Notebook) map[string]notes.Note {
	t.Helper()
	live, err := listNotes(t.Context(), notebook, notes.Owner())
	must(t, live, err)
	trash, err := notebook.Trash(t.Context(), notes.Owner(), notes.Page{Limit: 500})
	for _, note := range must(t, trash, err).Notes {
		live[note.ID] = note.Summary
	}
	full := map[string]notes.Note{}
	for id := range live {
		note, err := notebook.Get(t.Context(), notes.Owner(), id)
		must(t, note, err)
		note.RevisionID = ""
		full[id] = note
	}
	return full
}

func requireSameNotes(t testing.TB, got, want map[string]notes.Note) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%d notes, want %d", len(got), len(want))
	}
	for id, wanted := range want {
		if !reflect.DeepEqual(got[id], wanted) {
			t.Errorf("note %s is\n%.500q\nwant\n%.500q", id, fmt.Sprint(got[id]), fmt.Sprint(wanted))
		}
	}
}

// testID returns the id of an invented note.
func testID(number string) string { return "0199aaaa-0000-4000-8000-0000000000" + number }

func hasFinding(findings []Finding, file, kind string) bool {
	return slices.ContainsFunc(findings, func(found Finding) bool { return found.File == file && found.Kind == kind })
}

// specialTexts are texts that YAML, Markdown or a file system treats in a special way.
var specialTexts = []string{
	"", " ", "~", "null", "Null", "true", "TRUE", "yes", "No", "on", "y", "1984", "007", "1.50", "-1", "1e3", "0x1F", "0o7", "1_000", ".5", ".inf", ".nan",
	"2026-01-31", "2026-01-31T10:00:00Z", "12:30:45", "- item", "-", "? key", "?", ": value", ":", "key: value", "key:", "a #b", "#b", "# b", "&anchor", "*alias",
	"!tag", "!!int 3", "| text", "> text", "%YAML 1.2", "@at", "`tick`", "[list]", "{map}", "a, b", "'single'", "\"double\"", "\\", "\\n", "---", "...", "--- ", "<<", "=",
	"line\nbreak", "ends\n", "\ttab", "cr\rlf\r\n", "nul\x00", "bell\x07", "\x1b[31m", "\x7f", "\u0085", "\u00a0", "\u2028", "\u2029", "\ufeff", "\ufffe", "\uffff",
	"\U0001fffe", "\U0010ffff", "\U0001f600", "\u200b", "\u202e", "e\u0301", "\u00e9", " leading", "trailing ", "very " + strings.Repeat("long ", 400),
}

func randomText(random *mathrand.Rand, pieces int) string {
	var text strings.Builder
	for range random.IntN(pieces + 1) {
		switch random.IntN(4) {
		case 0:
			text.WriteString([]string{"\n", "\r\n", "\n---\n", "\n\n", "```\n", "[[Link]]", "#tag", " "}[random.IntN(8)])
		case 1:
			text.WriteRune(rune(random.IntN(0xd7ff)))
		default:
			text.WriteString(specialTexts[random.IntN(len(specialTexts))])
		}
	}
	return text.String()
}

func randomJSON(random *mathrand.Rand, depth int) string {
	switch choice := random.IntN(10); {
	case choice == 0:
		return []string{"null", "true", "false"}[random.IntN(3)]
	case choice <= 2:
		return []string{"0", "-0", "1.50", "1e400", "-12E+5", "123456789012345678901234567890", "0.10", "2026"}[random.IntN(8)]
	case choice == 3 && depth > 0:
		items := []string{}
		for range random.IntN(4) {
			items = append(items, randomJSON(random, depth-1))
		}
		return "[" + strings.Join(items, ",") + "]"
	case choice == 4 && depth > 0:
		return randomObject(random, depth-1)
	}
	return jsonText(randomText(random, 3))
}

func randomObject(random *mathrand.Rand, depth int) string {
	fields := map[string]string{}
	for range random.IntN(6) {
		key := randomText(random, 2)
		if random.IntN(3) == 0 {
			key = reservedKeys[random.IntN(len(reservedKeys))]
		}
		fields[jsonText(key)] = randomJSON(random, depth)
	}
	parts := []string{}
	for key, value := range fields {
		parts = append(parts, key+":"+value)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// randomTitle returns a title that internal/notes accepts, by trying.
func randomTitle(t testing.TB, notebook *notes.Notebook, random *mathrand.Rand) string {
	run := importer{ctx: t.Context(), notebook: notebook}
	for {
		title := strings.TrimSpace(randomText(random, 4))
		if run.checkTitle(title) == nil {
			return title
		}
	}
}

func newRandom(t testing.TB) *mathrand.Rand {
	var seed [32]byte
	rand.Read(seed[:])
	t.Logf("seed %x", seed)
	return mathrand.New(mathrand.NewChaCha8(seed))
}

func waitUntil(t testing.TB, what string, isTrue func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if isTrue() {
			return
		}
	}
	t.Fatalf("timeout: %s", what)
}

func pointer[T any](value T) *T { return &value }
