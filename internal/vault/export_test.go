package vault

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func attach(t testing.TB, notebook *notes.Notebook, name, content string) string {
	t.Helper()
	added, err := notebook.AddAttachment(t.Context(), notes.Owner(), name, "text/plain", strings.NewReader(content))
	return must(t, added, err).Hash
}

func fileNames(files map[string]string) []string { return slices.Sorted(maps.Keys(files)) }

func requireFiles(t testing.TB, folder string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := fileNames(contents(t, folder)); !slices.Equal(got, want) {
		t.Errorf("files %q, want %q", got, want)
	}
}

func TestExportChangesOnlyWhatChanged(t *testing.T) {
	notebook, folder := newNotebook(t), filepath.Join(t.TempDir(), "new", "export")
	hash := attach(t, notebook, "map.txt", "a map")
	first := create(t, notebook, "First", "one\n")
	second := create(t, notebook, "Second", "![map](attachment:"+hash+")")
	report := export(t, notebook, folder, ExportOptions{})
	if report.Notes != 2 || report.Attachments != 1 || report.Written != 3 || !report.IsComplete() {
		t.Errorf("first export: %+v", report)
	}
	requireFiles(t, folder, "First.md", "Second.md", "attachments/"+hash+" map.txt")

	listBefore, err := os.Stat(filepath.Join(folder, listName))
	must(t, listBefore, err)
	if report := export(t, notebook, folder, ExportOptions{}); report.Written+report.Removed != 0 || !report.IsComplete() {
		t.Errorf("second export: %+v", report)
	}
	listAfter, err := os.Stat(filepath.Join(folder, listName))
	if must(t, listAfter, err); !os.SameFile(listBefore, listAfter) {
		t.Error("an export without changes writes the list again")
	}

	edit(t, notebook, first.ID, notes.Change{Title: pointer("Renamed"), Body: pointer("two\n")})
	remove(t, notebook, second.ID)
	if report := export(t, notebook, folder, ExportOptions{}); report.Written != 1 || report.Removed != 3 || !report.IsComplete() {
		t.Errorf("third export: %+v", report)
	}
	requireFiles(t, folder, "Renamed.md")
	if _, err := os.Stat(filepath.Join(folder, attachmentsFolder)); err == nil {
		t.Error("the empty attachments folder stays")
	}
}

func TestExportAfterARevisionWithoutADifference(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	note := create(t, notebook, "Tree", "one\n")
	export(t, notebook, folder, ExportOptions{})
	id := rand.Text()
	edit(t, notebook, note.ID, notes.Change{RevisionID: &id})
	if report := export(t, notebook, folder, ExportOptions{}); report.Notes != 1 || report.Removed != 0 || !report.IsComplete() {
		t.Errorf("got %+v", report)
	}
	requireFiles(t, folder, "Tree.md")
	if problems, err := notebook.Check(t.Context(), notes.Owner()); len(must(t, problems, err)) > 0 {
		t.Errorf("the check finds %+v", problems)
	}
}

func TestExportLeavesFilesOfOthersAlone(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	changed := create(t, notebook, "Changed", "text")
	deleted := create(t, notebook, "Deleted", "text")
	renamed := create(t, notebook, "Old", "text")
	create(t, notebook, "Gone", "text")
	create(t, notebook, "Same", "text")
	export(t, notebook, folder, ExportOptions{})
	mine := map[string]string{"Changed.md": "mine 1", "Deleted.md": "mine 2", "Old.md": "mine 3", "Added.md": "mine 4", "sub/Note.md": "mine 5", "New.md": "mine 6"}
	writeFiles(t, folder, mine)
	if err := os.Remove(filepath.Join(folder, "Gone.md")); err != nil {
		t.Fatal(err)
	}
	edit(t, notebook, changed.ID, notes.Change{Body: pointer("new text")})
	edit(t, notebook, renamed.ID, notes.Change{Title: pointer("Another name")})
	remove(t, notebook, deleted.ID)
	added := create(t, notebook, "New", "text") // Its name is taken by a file of the user.
	for attempt := range 3 {
		report := export(t, notebook, folder, ExportOptions{})
		want := []UntouchedFile{{"Added.md", FileAdded}, {"Changed.md", FileChanged}, {"Deleted.md", FileChanged}, {"New.md", FileAdded}, {"Old.md", FileChanged}, {"sub/", FileAdded}}
		if !slices.Equal(report.Untouched, want) || report.IsComplete() || len(report.NotWritten) != 2 {
			t.Errorf("export %d: %+v", attempt, report)
		}
		if isFirst := attempt == 0; slices.Equal(report.Recreated, []string{"Gone.md"}) != isFirst {
			t.Errorf("export %d recreated %q", attempt, report.Recreated)
		}
		files := contents(t, folder)
		for name, content := range mine {
			if files[name] != content {
				t.Errorf("%s was changed to %q", name, files[name])
			}
		}
		if name := noteFileNames("New", added.ID)[1]; !strings.HasSuffix(files[name], "\n\ntext") || files["Gone.md"] == "" {
			t.Errorf("export %d misses files: %q", attempt, fileNames(files))
		}
	}
	// Once the user has moved the files away, the export is complete again.
	for name := range mine {
		if err := os.RemoveAll(filepath.Join(folder, strings.TrimSuffix(name, "/Note.md"))); err != nil {
			t.Fatal(err)
		}
	}
	if report := export(t, notebook, folder, ExportOptions{}); !report.IsComplete() {
		t.Errorf("after the cleaning: %+v", report)
	}
	requireFiles(t, folder, "Another name.md", "Changed.md", "Gone.md", "Same.md", noteFileNames("New", added.ID)[1])
}

func TestAChangeByHandThatTheNoteAlsoGotIsNoProblem(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	note := create(t, notebook, "Note", "text")
	export(t, notebook, folder, ExportOptions{})
	text, err := renderNote(edit(t, notebook, note.ID, notes.Change{Body: pointer("new")}))
	writeFiles(t, folder, map[string]string{"Note.md": must(t, text, err)})
	for range 2 {
		if report := export(t, notebook, folder, ExportOptions{}); !report.IsComplete() || report.Written != 0 {
			t.Errorf("%+v", report)
		}
	}
}

func TestExportRefusesOtherFolders(t *testing.T) {
	notebook := newNotebook(t)
	create(t, notebook, "Note", "text")
	full := t.TempDir()
	writeFiles(t, full, map[string]string{"mine.txt": "mine"})
	broken, later, escaping := t.TempDir(), t.TempDir(), t.TempDir()
	writeFiles(t, broken, map[string]string{listName: "{"})
	writeFiles(t, later, map[string]string{listName: `{"format":2,"files":[]}`})
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeFiles(t, filepath.Dir(outside), map[string]string{"outside.md": ""})
	relative, err := filepath.Rel(escaping, outside)
	must(t, relative, err)
	list, err := json.Marshal(fileList{Format: listFormat, Files: []listedFile{{Path: filepath.ToSlash(relative), Note: "id", SHA256: hashOfText("")}}})
	writeFiles(t, escaping, map[string]string{listName: string(must(t, list, err))})
	for folder, want := range map[string]error{full: ErrNotExport, filepath.Join(full, "mine.txt"): ErrNotFolder, broken: ErrBadList, later: ErrBadList, escaping: ErrBadList} {
		before := contents(t, filepath.Dir(filepath.Join(folder, "x")))
		if _, err := Export(t.Context(), notebook, notes.Owner(), folder, ExportOptions{}); !errors.Is(err, want) || !IsUserError(err) {
			t.Errorf("%s: %v, want %v", folder, err, want)
		}
		if after := contents(t, filepath.Dir(filepath.Join(folder, "x"))); !maps.Equal(before, after) {
			t.Errorf("%s was changed", folder)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Error(err)
	}
	if _, err := Export(t.Context(), notebook, notes.Viewer{}, filepath.Join(full, "new"), ExportOptions{}); !errors.Is(err, notes.ErrNoViewer) {
		t.Errorf("no viewer: %v", err)
	}
}

func TestOnlyOneExportAtATime(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	first, err := startExport(t.Context(), notebook, notes.Owner(), folder, ExportOptions{})
	must(t, first, err)
	if _, err := Export(t.Context(), notebook, notes.Owner(), folder, ExportOptions{}); !errors.Is(err, ErrInUse) {
		t.Errorf("a second export: %v", err)
	}
	if err := first.folder.close(); err != nil {
		t.Fatal(err)
	}
	export(t, notebook, folder, ExportOptions{})
}

func TestLinksInTheFolderDoNotLeadOutside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making links needs special rights")
	}
	notebook, folder, outside := newNotebook(t), t.TempDir(), t.TempDir()
	hash := attach(t, notebook, "a.txt", "content")
	note := create(t, notebook, "Note", "attachment:"+hash)
	link := func(target, name string) {
		if err := os.RemoveAll(filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	export(t, notebook, folder, ExportOptions{})
	text := contents(t, folder)["Note.md"]
	writeFiles(t, outside, map[string]string{"Note.md": text, "New.md": "outside"})

	link(filepath.Join(outside, "Note.md"), "Note.md") // Even with the content that knoten wrote.
	link(filepath.Join(outside, "New.md"), "New.md")
	edit(t, notebook, note.ID, notes.Change{Body: pointer("changed attachment:" + hash)})
	create(t, notebook, "New", "text")
	report := export(t, notebook, folder, ExportOptions{})
	if !slices.Equal(report.Untouched, []UntouchedFile{{"New.md", FileAdded}, {"Note.md", FileChanged}}) {
		t.Errorf("%+v", report)
	}
	link(outside, attachmentsFolder)
	if _, err := Export(t.Context(), notebook, notes.Owner(), folder, ExportOptions{}); !errors.Is(err, ErrNotExport) {
		t.Errorf("attachments is a link: %v", err)
	}
	if err := os.Remove(filepath.Join(folder, attachmentsFolder)); err != nil {
		t.Fatal(err)
	}
	link(outside, ownFolder)
	if _, err := Export(t.Context(), notebook, notes.Owner(), folder, ExportOptions{}); !errors.Is(err, ErrNotExport) {
		t.Errorf("%s is a link: %v", ownFolder, err)
	}
	if files := contents(t, outside); len(files) != 2 || files["Note.md"] != text || files["New.md"] != "outside" {
		t.Errorf("files outside the folder were changed: %q", files)
	}
}

func TestTitlesThatWantOneFile(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	titles := []string{"a/b", "a:b", "A-B", "CON", "con_", "../up", "x²", "x2", ".knoten", "attachments", strings.Repeat("long ", 60) + "1", strings.Repeat("long ", 60) + "2"}
	for _, title := range titles {
		create(t, notebook, title, title)
	}
	report := export(t, notebook, folder, ExportOptions{})
	files := contents(t, folder)
	keys := map[string]bool{}
	for name := range files {
		keys[nameKey(name)] = true
	}
	if len(files) != len(titles) || len(keys) != len(titles) || !report.IsComplete() {
		t.Fatalf("%d files with %d different names for %d notes: %q", len(files), len(keys), len(titles), fileNames(files))
	}
	// The names stay, even when the note that had the better name is gone, or gets the same title in another case.
	first, err := notebook.Resolve(t.Context(), notes.Owner(), "a/b")
	must(t, first, err)
	remove(t, notebook, first.ID)
	last, err := notebook.Resolve(t.Context(), notes.Owner(), "../up")
	must(t, last, err)
	edit(t, notebook, last.ID, notes.Change{Title: pointer("../UP")})
	report = export(t, notebook, folder, ExportOptions{})
	after := contents(t, folder)
	if report.Removed != 1 || report.Written != 1 || len(after) != len(titles)-1 {
		t.Errorf("%+v, %q", report, fileNames(after))
	}
	for name := range after {
		if _, wasThere := files[name]; !wasThere {
			t.Errorf("new name %q", name)
		}
	}
	// Two notes that swap their titles.
	other := newNotebook(t)
	folder = t.TempDir()
	one, two := create(t, other, "One", "1"), create(t, other, "Two", "2")
	export(t, other, folder, ExportOptions{})
	edit(t, other, one.ID, notes.Change{Title: pointer("Middle"), Aliases: &[]string{}})
	edit(t, other, two.ID, notes.Change{Title: pointer("One")})
	edit(t, other, one.ID, notes.Change{Title: pointer("Two")})
	for range 2 {
		if report := export(t, other, folder, ExportOptions{}); !report.IsComplete() || len(contents(t, folder)) != 2 {
			t.Errorf("%+v %q", report, contents(t, folder))
		}
	}
}

func TestHiddenNotesStayOut(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	secret, shared := attach(t, notebook, "secret.txt", "secret"), attach(t, notebook, "shared.txt", "shared")
	hidden := createFull(t, notebook, notes.Content{Title: "Hidden", Body: "attachment:" + secret + " attachment:" + shared}, true)
	create(t, notebook, "Visible", "attachment:"+shared)
	later := create(t, notebook, "Later", "attachment:"+secret)
	report := export(t, notebook, folder, ExportOptions{})
	if report.HiddenLeftOut != 1 {
		t.Errorf("%+v", report)
	}
	all := []string{"Later.md", "Visible.md", "attachments/" + secret + " secret.txt", "attachments/" + shared + " shared.txt"}
	requireFiles(t, folder, all...)
	edit(t, notebook, later.ID, notes.Change{Hidden: pointer(true)})
	export(t, notebook, folder, ExportOptions{})
	requireFiles(t, folder, "Visible.md", "attachments/"+shared+" shared.txt")
	list, err := os.ReadFile(filepath.Join(folder, listName))
	if text := string(must(t, list, err)); strings.Contains(text, hidden.ID) || strings.Contains(text, later.ID) || strings.Contains(text, secret) {
		t.Error("the list names hidden notes")
	}
	export(t, notebook, folder, ExportOptions{IncludeHidden: true})
	requireFiles(t, folder, append(all, "Hidden.md")...)
	agent := notes.Agent("scribe", notes.WriteAccess)
	report, err = Export(t.Context(), notebook, agent, folder, ExportOptions{IncludeHidden: true})
	if must(t, report, err).HiddenLeftOut != 0 {
		t.Errorf("an agent is told of hidden notes: %+v", report)
	}
	requireFiles(t, folder, "Visible.md", "attachments/"+shared+" shared.txt")
}

func TestAttachmentsOfAnExport(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	big := attach(t, notebook, "big.bin", strings.Repeat("0123456789", 100_000))
	missing := strings.Repeat("ab", 32)
	create(t, notebook, "Note", "ATTACHMENT:"+strings.ToUpper(big))
	inProperty := createFull(t, notebook, notes.Content{Title: "Property", Properties: properties(t, `{"file":"attachment:`+missing+`"}`)}, false)
	report := export(t, notebook, folder, ExportOptions{})
	if !slices.Equal(report.MissingAttachments, []MissingAttachment{{missing, inProperty.ID, false}}) || !report.IsComplete() {
		t.Errorf("%+v", report)
	}
	name := "attachments/" + big + " big.bin"
	if len(contents(t, folder)[name]) != 1_000_000 {
		t.Error("the attachment is not complete")
	}
	writeFiles(t, folder, map[string]string{name: "changed"})
	if report := export(t, notebook, folder, ExportOptions{}); !slices.Equal(report.Untouched, []UntouchedFile{{name, FileChanged}}) {
		t.Errorf("%+v", report)
	}
	if err := os.Remove(filepath.Join(folder, name)); err != nil {
		t.Fatal(err)
	}
	if report := export(t, notebook, folder, ExportOptions{}); !slices.Equal(report.Recreated, []string{name}) || !report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestFollow(t *testing.T) {
	path, folder := filepath.Join(t.TempDir(), "notes.db"), t.TempDir()
	database, err := store.Create(t.Context(), path, store.Key{})
	must(t, database, err)
	defer database.Close()
	notebook, err := notes.New(t.Context(), database)
	must(t, notebook, err)
	// Another connection stands for another program.
	otherDatabase, err := store.Open(t.Context(), path, store.Key{})
	must(t, otherDatabase, err)
	defer otherDatabase.Close()
	other, err := notes.New(t.Context(), otherDatabase)
	must(t, other, err)

	create(t, notebook, "Before", "text")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var lock sync.Mutex
	var reports []ExportReport
	finished := make(chan error, 1)
	go func() {
		finished <- Follow(ctx, notebook, notes.Owner(), folder, FollowOptions{Interval: 10 * time.Millisecond, FullInterval: 200 * time.Millisecond, Report: func(report ExportReport) {
			lock.Lock()
			defer lock.Unlock()
			reports = append(reports, report)
		}})
	}()
	has := func(names ...string) func() bool {
		slices.Sort(names)
		return func() bool {
			lock.Lock()
			defer lock.Unlock()
			return len(reports) > 0 && slices.Equal(fileNames(changingContents(t, folder)), names)
		}
	}
	waitUntil(t, "the first export", has("Before.md"))
	added := create(t, other, "Added", "1")
	waitUntil(t, "a new note", has("Before.md", "Added.md"))
	edit(t, other, added.ID, notes.Change{Title: pointer("Renamed")})
	waitUntil(t, "a new title", has("Before.md", "Renamed.md"))
	edit(t, other, added.ID, notes.Change{Hidden: pointer(true)})
	waitUntil(t, "a hidden note", has("Before.md"))
	edit(t, other, added.ID, notes.Change{Hidden: pointer(false)})
	waitUntil(t, "a note shown again", has("Before.md", "Renamed.md"))
	remove(t, other, added.ID)
	waitUntil(t, "a deleted note", has("Before.md"))
	writeFiles(t, folder, map[string]string{"mine.md": "mine"})
	seen := 0
	waitUntil(t, "a file of the user", func() bool {
		lock.Lock()
		defer lock.Unlock()
		seen = len(reports)
		return slices.Equal(reports[seen-1].Untouched, []UntouchedFile{{"mine.md", FileAdded}})
	})
	time.Sleep(500 * time.Millisecond)
	lock.Lock()
	if len(reports) != seen {
		t.Errorf("%d reports without any news", len(reports)-seen)
	}
	lock.Unlock()
	stop()
	if err := <-finished; err != nil {
		t.Errorf("after the end: %v", err)
	}
	export(t, notebook, folder, ExportOptions{}) // The folder is free again.
}

func TestExportStopsAndGoesOn(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	for number := range 20 {
		create(t, notebook, fmt.Sprint("Note ", number), "text")
	}
	ctx, stop := context.WithCancel(t.Context())
	_, err := Export(ctx, notebook, notes.Owner(), folder, ExportOptions{Progress: func(progress Progress) {
		if progress.Done == 10 {
			stop()
		}
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped: %v", err)
	}
	if report := export(t, notebook, folder, ExportOptions{}); report.Notes != 20 || report.Written < 9 || !report.IsComplete() || len(contents(t, folder)) != 20 {
		t.Errorf("%+v", report)
	}
}
