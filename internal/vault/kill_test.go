package vault

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

const workerVariable = "KNOTEN_VAULT_TEST_WORKER"

// The test program starts itself again as a worker, so that a real process can be killed.
func TestMain(m *testing.M) {
	work := os.Getenv(workerVariable)
	if work == "" {
		os.Exit(m.Run())
	}
	if err := runWorker(work, os.Args[1], os.Args[2]); err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
}

func runWorker(work, path, folder string) error {
	ctx := context.Background()
	database, err := store.Open(ctx, path, store.Key{})
	if err != nil {
		return err
	}
	defer database.Close()
	notebook, err := notes.New(ctx, database)
	if err != nil {
		return err
	}
	fmt.Println("ready")
	if work == "export" {
		report, err := Export(ctx, notebook, notes.Owner(), folder, ExportOptions{})
		if err == nil && !report.IsComplete() {
			err = fmt.Errorf("not complete: %+v", report)
		}
		return err
	}
	report, err := Import(ctx, notebook, notes.Owner(), folder, ImportOptions{})
	if err == nil && !report.IsComplete() {
		err = fmt.Errorf("not complete: %+v", report)
	}
	return err
}

// runAndKill lets a worker run for a while after it is ready, and tells whether it came to its end.
func runAndKill(t *testing.T, work, path, folder string, after time.Duration) (isFinished bool) {
	t.Helper()
	process := exec.Command(os.Args[0], path, folder)
	process.Env = append(os.Environ(), workerVariable+"="+work)
	output, err := process.StdoutPipe()
	must(t, output, err)
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 6)
	if _, err := output.Read(line); err != nil || string(line[:5]) != "ready" {
		t.Fatalf("the worker says %q, %v", line, err)
	}
	timer := time.AfterFunc(after, func() { process.Process.Kill() })
	defer timer.Stop()
	rest := make([]byte, 2000)
	length, _ := output.Read(rest)
	if err := process.Wait(); err == nil {
		return true
	}
	if length > 0 {
		t.Fatalf("the worker says %s", rest[:length])
	}
	return false
}

func openWorkerDatabase(t *testing.T) (string, *notes.Notebook) {
	path := filepath.Join(t.TempDir(), "notes.db")
	database, err := store.Create(t.Context(), path, store.Key{})
	must(t, database, err)
	t.Cleanup(func() { database.Close() })
	notebook, err := notes.New(t.Context(), database)
	return path, must(t, notebook, err)
}

func TestAKilledExportLeavesOnlyCompleteFiles(t *testing.T) {
	path, notebook := openWorkerDatabase(t)
	folder := filepath.Join(t.TempDir(), "export")
	const count, lines = 60, 3000
	body := func(round, number int, hash string) string {
		return "attachment:" + hash + "\n" + strings.Repeat(fmt.Sprintf("round %d of note %d\n", round, number), lines)
	}
	ids := []string{}
	for number := range count {
		ids = append(ids, create(t, notebook, fmt.Sprint("Note ", number), "").ID)
	}
	rounds, killed, unfinished := 25, 0, 0
	for round := range rounds {
		hash := attach(t, notebook, "file.txt", strings.Repeat(fmt.Sprint(round), 300_000))
		for number, id := range ids {
			change := notes.Change{Body: pointer(body(round, number, hash))}
			if number%5 == round%5 {
				change.Title = pointer(fmt.Sprintf("Note %d in round %d", number, round))
			}
			edit(t, notebook, id, change)
		}
		if !runAndKill(t, "export", path, folder, time.Duration(rand.IntN(120))*time.Millisecond) {
			killed++
		}
		if _, err := os.Stat(folder); err != nil {
			continue // Killed before it made the folder.
		}
		for name, text := range contents(t, folder) {
			if strings.HasPrefix(name, attachmentsFolder) {
				if hash := strings.TrimPrefix(name, attachmentsFolder+"/")[:64]; hashOfText(text) != hash {
					t.Errorf("round %d: %s is not complete", round, name)
				}
				continue
			}
			file, err := readKnotenFile(text)
			must(t, file, err)
			if got := strings.Count(file.Content.Body, "\n"); got != lines+1 && got != 0 {
				t.Errorf("round %d: %s has %d lines", round, name, got)
			}
		}
		if left, err := filepath.Glob(filepath.Join(folder, ownFolder, unfinishedPrefix+"*")); len(must(t, left, err)) > 0 {
			unfinished++
		}
		if round%3 == 0 { // The other rounds go on from what the killed one left.
			if report := export(t, notebook, folder, ExportOptions{}); !report.IsComplete() {
				t.Errorf("round %d: %+v", round, report)
			}
		}
	}
	report := export(t, notebook, folder, ExportOptions{})
	files := contents(t, folder)
	if !report.IsComplete() || len(files) != count+1 {
		t.Errorf("at the end: %+v, %d files", report, len(files))
	}
	if left, err := filepath.Glob(filepath.Join(folder, ownFolder, "*")); len(must(t, left, err)) != 2 {
		t.Errorf("left behind: %q", left)
	}
	t.Logf("killed %d of %d times, %d times in the middle of a file", killed, rounds, unfinished)
	if killed == 0 {
		t.Error("the export was never killed")
	}
}

func TestAKilledImportCanBeRunAgain(t *testing.T) {
	source := newNotebook(t)
	for number := range 150 {
		hash := attach(t, source, fmt.Sprintf("file %d.txt", number%10), fmt.Sprint("content ", number%10))
		create(t, source, fmt.Sprint("Note ", number), fmt.Sprintf("[[Note %d]] attachment:%s\n", number+1, hash))
	}
	folder := t.TempDir()
	export(t, source, folder, ExportOptions{})
	// A deleted note must never be live, not even after a kill.
	for number := range 60 {
		id := derivedID("test", fmt.Sprint(number))
		writeFiles(t, folder, map[string]string{fmt.Sprintf(".trash/note/! Deleted.%s.md", id): "---\nkind: permanent\nfamily: permanent\ntitle: Deleted\n" +
			"created: \"2026-01-01T00:00:00Z\"\nupdated: \"2026-01-01T00:00:00Z\"\n---\n\nText " + fmt.Sprint(number) + "\n"})
	}
	want := allNotes(t, source)

	path, notebook := openWorkerDatabase(t)
	killed := 0
	requireNoLiveDeleted := func() {
		live, err := listNotes(t.Context(), notebook, notes.Owner())
		for _, note := range must(t, live, err) {
			if strings.Contains(note.Title, "Deleted") {
				t.Errorf("a deleted note is live: %+v", note)
			}
		}
	}
	for !runAndKill(t, "import", path, folder, time.Duration(20+rand.IntN(100)+10*killed)*time.Millisecond) {
		killed++
		requireNoLiveDeleted()
	}
	got := allNotes(t, notebook)
	inTrash := 0
	for id, note := range got {
		if note.InTrash() {
			inTrash++
			delete(got, id)
		}
	}
	requireSameNotes(t, got, want)
	if inTrash != 60 {
		t.Errorf("%d notes in the trash, want 60", inTrash)
	}
	if report := importFolder(t, notebook, folder, ImportOptions{}); report.Notes.Added != 0 || report.Attachments.Added != 0 || !report.IsComplete() {
		t.Errorf("another import: %+v", report)
	}
	t.Logf("killed %d times", killed)
	if killed == 0 {
		t.Error("the import was never killed")
	}
}
