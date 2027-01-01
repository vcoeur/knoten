package notes

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vcoeur/knoten/internal/store"
)

// isFullGate asks for the longer runs of make go-gate.
func isFullGate() bool { return os.Getenv("KNOTEN_NOTES_GATE") == "full" }

func newNotebook(t *testing.T) *Notebook {
	t.Helper()
	return openNotebook(t, filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey(), store.Create)
}

type opener = func(ctx context.Context, path string, key store.Key) (*store.Store, error)

func openNotebook(t *testing.T, path string, key store.Key, open opener) *Notebook {
	t.Helper()
	database, err := open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	notebook, err := New(t.Context(), database)
	return must(t, notebook, err)
}

// must returns the value of a call that has to succeed.
func must[T any](t *testing.T, value T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// historyOf returns the whole history of a note.
func historyOf(t *testing.T, notebook *Notebook, viewer Viewer, id string) (history []RevisionSummary) {
	t.Helper()
	for {
		found, err := notebook.Revisions(t.Context(), viewer, id, Page{Offset: len(history), Limit: MaxPageSize})
		history = append(history, must(t, found, err).Revisions...)
		if len(found.Revisions) < MaxPageSize {
			if len(history) != found.Total {
				t.Errorf("%d revisions of %d", len(history), found.Total)
			}
			return history
		}
	}
}

func requireError(t *testing.T, action string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: got %v, want %v", action, err, want)
	}
}

func createNote(t *testing.T, notebook *Notebook, title, body string) Note {
	t.Helper()
	return createAs(t, notebook, Owner(), Content{Title: title, Body: body}, false)
}

func createAs(t *testing.T, notebook *Notebook, viewer Viewer, content Content, hidden bool) Note {
	t.Helper()
	note, err := notebook.Create(t.Context(), viewer, content, hidden)
	return must(t, note, err)
}

// edit changes a note from its current revision.
func edit(t *testing.T, notebook *Notebook, id string, change Change) Note {
	t.Helper()
	current, err := notebook.Get(t.Context(), Owner(), id)
	must(t, current, err)
	edited, err := notebook.Edit(t.Context(), Owner(), id, current.RevisionID, change)
	return must(t, edited, err)
}

func deleteNote(t *testing.T, notebook *Notebook, id string) Note {
	t.Helper()
	current, err := notebook.Get(t.Context(), Owner(), id)
	must(t, current, err)
	deleted, err := notebook.Delete(t.Context(), Owner(), id, current.RevisionID)
	return must(t, deleted, err)
}

func noteTitled(t *testing.T, notebook *Notebook, title string) Note {
	t.Helper()
	found, err := notebook.Resolve(t.Context(), Owner(), title)
	note, err := notebook.Get(t.Context(), Owner(), must(t, found, err).ID)
	return must(t, note, err)
}

// titles lists the titles of notes, to compare results at a glance.
func titles[T interface{ title() string }](notes []T) []string {
	found := []string{}
	for _, note := range notes {
		found = append(found, note.title())
	}
	return found
}

func (s Summary) title() string { return s.Title }

func search(t *testing.T, notebook *Notebook, viewer Viewer, query string) []string {
	t.Helper()
	found, err := notebook.Search(t.Context(), viewer, query, Filter{}, Page{})
	return titles(must(t, found, err).Results)
}

func requireHealthy(t *testing.T, notebook *Notebook) {
	t.Helper()
	problems, err := notebook.Check(t.Context(), Owner())
	for _, problem := range must(t, problems, err) {
		t.Errorf("%+v", problem)
	}
}

// executeSQL changes the database behind the back of this package.
func executeSQL(t *testing.T, notebook *Notebook, statement string, arguments ...any) {
	t.Helper()
	err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error {
		result, err := transaction.ExecContext(t.Context(), statement, arguments...)
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil || changed == 0 {
			return errors.Join(err, errors.New("the statement changed nothing"))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

// aTopic is what a note of the kind entity needs. Tests use the two where any kind other than the inbox will do.
var aTopic = Properties{`{"type":"topic"}`}

func pointer[T any](value T) *T { return &value }
