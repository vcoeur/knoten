package notes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/store"
)

const editorVariable = "KNOTEN_NOTES_TEST_EDITOR"

// The test program starts itself again as an editor, so that real processes compete for a note.
func TestMain(m *testing.M) {
	if os.Getenv(editorVariable) == "" {
		os.Exit(m.Run())
	}
	if err := editUntilDone(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
}

const editsPerProcess = 40

// editUntilDone adds its lines to a note one by one, first by editing and then by appending. After a conflict it starts
// again from the current note.
func editUntilDone(path, id, name string) error {
	ctx := context.Background()
	key, err := store.KeyFromEnvironment()
	if err != nil {
		return err
	}
	database, err := store.Open(ctx, path, key)
	if err != nil {
		return err
	}
	defer database.Close()
	notebook, err := New(ctx, database)
	if err != nil {
		return err
	}
	current, err := notebook.Get(ctx, Owner(), id)
	if err != nil {
		return err
	}
	for number := 0; number < editsPerProcess; {
		body := fmt.Sprintf("%s%s-%d\n", current.Body, name, number)
		saved, err := notebook.Edit(ctx, Owner(), id, current.RevisionID, Change{Body: &body})
		var conflict *ConflictError
		switch {
		case errors.As(err, &conflict):
			fmt.Println("conflict")
			current = conflict.Current
		case err != nil:
			return err
		default:
			fmt.Println("saved", saved.RevisionID, current.RevisionID)
			current = saved
			number++
		}
	}
	for number := range editsPerProcess {
		if _, err := notebook.Append(ctx, Agent(name, AppendAccess), id, fmt.Sprintf("%s+%d\n", name, number)); err != nil {
			return err
		}
	}
	return nil
}

func TestTwoProcessesEditOneNote(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := store.WriteKeyFile(keyFile, key); err != nil {
		t.Fatal(err)
	}
	keyText, err := os.ReadFile(keyFile)
	must(t, keyText, err)
	notebook := openNotebook(t, path, key, store.Create)
	note := createNote(t, notebook, "Shared", "")

	names := []string{"left", "right"}
	outputs := map[string]*strings.Builder{}
	var processes []*exec.Cmd
	for _, name := range names {
		process := exec.Command(os.Args[0], path, note.ID, name)
		process.Env = append(os.Environ(), editorVariable+"=1", store.KeyVariable+"="+strings.TrimSpace(string(keyText)))
		outputs[name] = &strings.Builder{}
		process.Stdout, process.Stderr = outputs[name], os.Stderr
		if err := process.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { process.Process.Kill() })
		processes = append(processes, process)
	}
	conflicts := 0
	winnerOver := map[string]string{} // For each revision, the one that replaced it.
	for position, process := range processes {
		if err := process.Wait(); err != nil {
			t.Fatalf("%v: %s", err, outputs[names[position]])
		}
		for line := range strings.Lines(outputs[names[position]].String()) {
			words := strings.Fields(line)
			if words[0] == "conflict" {
				conflicts++
				continue
			}
			if other, isTaken := winnerOver[words[2]]; isTaken {
				t.Errorf("revisions %s and %s both replaced %s", other, words[1], words[2])
			}
			winnerOver[words[2]] = words[1]
		}
	}
	final, err := notebook.Get(t.Context(), Owner(), note.ID)
	must(t, final, err)
	for _, name := range names {
		for number := range editsPerProcess {
			for _, action := range []string{"-", "+"} {
				if line := fmt.Sprintf("%s%s%d\n", name, action, number); strings.Count(final.Body, line) != 1 {
					t.Errorf("line %q is lost or repeated", line)
				}
			}
		}
	}
	history, err := notebook.Revisions(t.Context(), Owner(), note.ID)
	if want := 2*len(names)*editsPerProcess + 1; len(must(t, history, err)) != want {
		t.Errorf("%d revisions, want %d", len(history), want)
	}
	requireHealthy(t, notebook)
	t.Logf("%d edits and additions saved, %d refused and made again", len(history)-1, conflicts)
	if conflicts == 0 {
		t.Error("the processes never competed")
	}
}
