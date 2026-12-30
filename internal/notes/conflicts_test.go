package notes

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func openConflicts(t *testing.T, notebook *Notebook, noteID string, page Page) PageOf[OpenConflict] {
	t.Helper()
	found, err := notebook.OpenConflicts(t.Context(), Owner(), noteID, page)
	return must(t, found, err)
}

// createConflictNote makes the note that sync makes of a version of origin.
func createConflictNote(t *testing.T, notebook *Notebook, origin string, content Content, hidden bool) Note {
	t.Helper()
	note, err := notebook.create(t.Context(), Owner(), owner, content, func(s *session, content Content) (Note, error) {
		return s.create(revision{noteID: newNoteID(s.now), created: s.now, noteCreated: s.now, author: conflictPrefix + origin,
			state: state{Content: content, hidden: hidden}})
	})
	return must(t, note, err)
}

func TestAConflictIsOpenUntilItsNoteIsRenamedOrDeleted(t *testing.T) {
	w := newSyncWorld(t, 2)
	device := w.devices[1]
	note := w.sharedNote(Content{Title: "Trip", Body: "in Rome\n"})
	other := createNote(t, w.server.Notebook, "Other (conflict, 2026-12-26, laptop)", "only named like one")
	edit(t, w.devices[0].Notebook, note.ID, Change{Body: pointer("Anna in Rome\n")})
	edit(t, device.Notebook, note.ID, Change{Body: pointer("in Paris\n")})
	w.settle()
	separate := requireOneConflict(t, w.server, note.ID)
	requireOpen := func(when string, places ...*syncPlace) (first *Summary) {
		t.Helper()
		for _, place := range places {
			for _, id := range []string{"", note.ID, separate.ID} {
				found := openConflicts(t, place.Notebook, id, Page{})
				if found.Total != 1 || len(found.Items) != 1 || found.Items[0].Conflict.ID != separate.ID {
					t.Fatalf("%s: %s has the open conflicts %+v of %q", when, place.name, found, id)
				}
				first = found.Items[0].First
			}
			if found := openConflicts(t, place.Notebook, other.ID, Page{}); found.Total != 0 || found.Items == nil {
				t.Errorf("%s: another note has the conflicts %+v", when, found)
			}
		}
		return first
	}
	requireSettled := func(when string, places ...*syncPlace) {
		t.Helper()
		for _, place := range places {
			if found := openConflicts(t, place.Notebook, "", Page{}); found.Total != 0 {
				t.Errorf("%s: %s has the open conflicts %+v", when, place.name, found)
			}
		}
	}
	if first := requireOpen("at the start", w.places()...); *first != getNote(t, w.server, note.ID).Summary {
		t.Errorf("the first note is %+v", first)
	}
	edit(t, w.server.Notebook, separate.ID, Change{Body: pointer("in Paris and Rome\n"), Hidden: pointer(true)})
	requireOpen("after another change", w.server)

	edit(t, device.Notebook, separate.ID, Change{Title: pointer("Paris")})
	requireSettled("renamed", device)
	w.settle()
	requireSettled("renamed on a device", w.places()...)
	edit(t, w.server.Notebook, separate.ID, Change{Title: &separate.Title})
	requireOpen("with its title again", w.server)

	deleted := deleteNote(t, w.server.Notebook, separate.ID)
	requireSettled("in the trash", w.server)
	restored, err := w.server.Restore(t.Context(), Owner(), separate.ID, deleted.RevisionID, "")
	must(t, restored, err)
	deletedFirst := deleteNote(t, w.server.Notebook, note.ID)
	if first := requireOpen("without the first note", w.server); first == nil || first.Deleted.IsZero() {
		t.Errorf("the first note is %+v", first)
	}
	must(t, 0, w.server.Purge(t.Context(), Owner(), note.ID, deletedFirst.RevisionID))
	if first := requireOpen("with the first note purged", w.server); first != nil {
		t.Errorf("the purged note is %+v", first)
	}
	_, err = w.server.OpenConflicts(t.Context(), Agent("robot", WriteAccess), "", Page{})
	requireError(t, "an agent asks for conflicts", err, ErrForbidden)
}

// A conflict note is a note like any other, so sync can make a conflict note of it too. Then it is in two conflicts.
func TestTheOwnConflictOfANoteComesFirst(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "")
	first := createConflictNote(t, notebook, note.ID, Content{Title: "Tree (conflict, 2026-12-26)"}, false)
	second := createConflictNote(t, notebook, first.ID, Content{Title: "Tree (conflict, 2026-12-26) (conflict, 2026-12-27)"}, false)
	found := openConflicts(t, notebook, first.ID, Page{})
	if found.Total != 2 || found.Items[0].Conflict.ID != first.ID || found.Items[1].Conflict.ID != second.ID || found.Items[1].First.ID != first.ID {
		t.Errorf("got %+v", found)
	}
}

func TestPagesOfConflicts(t *testing.T) {
	notebook := newNotebook(t)
	want := []string{}
	for number := range 5 {
		note := createNote(t, notebook, fmt.Sprint("Note ", number), "")
		want = append(want, createConflictNote(t, notebook, note.ID, Content{Title: fmt.Sprintf("Note %d (conflict, 2026-12-26)", number)}, false).ID)
	}
	slices.Reverse(want)
	got := []string{}
	for offset := 0; offset < 6; offset += 2 {
		page := openConflicts(t, notebook, "", Page{Offset: offset, Limit: 2})
		if page.Total != 5 {
			t.Errorf("the total is %d", page.Total)
		}
		for _, open := range page.Items {
			got = append(got, open.Conflict.ID)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	requireHealthy(t, notebook)
}

// The index of the authors finds the conflicts, however many other revisions there are and however long.
func TestConflictsAreFoundWithoutReadingEveryRevision(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "")
	createConflictNote(t, notebook, note.ID, Content{Title: "Tree (conflict, 2026-12-26)"}, false)
	executeSQL(t, notebook, `WITH RECURSIVE numbers(number) AS (SELECT 1 UNION ALL SELECT number + 1 FROM numbers WHERE number < 100000)
		INSERT INTO revisions (id, note_id, parent_withheld, created_at, note_created_at, author, unsent, hash, hidden, deleted, title, kind, aliases, properties, body)
		SELECT 'R' || number, ?, 0, 0, 0, 'owner', 0, x'', 0, 0, 'Tree', 'note', '[]', '{}', '' FROM numbers`, note.ID)
	started := time.Now()
	for range 20 {
		openConflicts(t, notebook, "", Page{})
	}
	if took := time.Since(started) / 20; took > 20*time.Millisecond {
		t.Errorf("one list takes %v", took)
	}
}
