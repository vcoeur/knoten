package notes

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func consult(t *testing.T, notebook *Notebook, notes ...Note) {
	t.Helper()
	for _, note := range notes {
		if err := notebook.Consult(t.Context(), Owner(), note.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func requireConsulted(t *testing.T, notebook *Notebook, want ...string) {
	t.Helper()
	found, err := notebook.Consulted(t.Context(), Owner(), WholeList)
	if got := titles(must(t, found, err).Items); !slices.Equal(got, want) || found.Total != len(want) {
		t.Errorf("the consulted notes are %q of %d, want %q", got, found.Total, want)
	}
}

func TestConsultedNotes(t *testing.T) {
	notebook := newNotebook(t)
	requireConsulted(t, notebook)
	tree, leaf := createNote(t, notebook, "Tree", ""), createNote(t, notebook, "Leaf", "")
	root := createAs(t, notebook, Owner(), Content{Title: "Root"}, true)
	before, newest := databaseText(t, notebook), newestIn(t, notebook)
	consult(t, notebook, tree, leaf, root, leaf, leaf, tree)
	requireConsulted(t, notebook, "Tree", "Leaf", "Root")
	page, err := notebook.Consulted(t.Context(), Owner(), Page{Offset: 1, Limit: 1})
	if got := titles(must(t, page, err).Items); !slices.Equal(got, []string{"Leaf"}) || page.Total != 3 {
		t.Errorf("the second one is %q of %d", got, page.Total)
	}
	if got := databaseText(t, notebook); got != before || newestIn(t, notebook) != newest {
		t.Errorf("the notes have changed: %s", firstDifference(got, before))
	}
	requireError(t, "an unknown note", notebook.Consult(t.Context(), Owner(), "00000000-0000-4000-8000-000000000001"), ErrNotFound)

	leaf = deleteNote(t, notebook, leaf.ID)
	requireConsulted(t, notebook, "Tree", "Root")
	leaf, err = notebook.Restore(t.Context(), Owner(), leaf.ID, leaf.RevisionID, "")
	must(t, leaf, err)
	requireConsulted(t, notebook, "Tree", "Leaf", "Root")
	leaf = deleteNote(t, notebook, leaf.ID)
	must(t, 0, notebook.Purge(t.Context(), Owner(), leaf.ID, leaf.RevisionID))
	requireConsulted(t, notebook, "Tree", "Root")
	if count := countIn(t, notebook, "consulted_notes"); count != 2 {
		t.Errorf("%d entries are left", count)
	}

	must(t, 0, notebook.Repair(t.Context(), Owner()))
	requireConsulted(t, notebook, "Tree", "Root")
	requireHealthy(t, notebook)
}

func TestOnlyTheLastConsultedNotesAreKept(t *testing.T) {
	notebook := newNotebook(t)
	all := []Note{}
	for number := range mostConsulted + 2 {
		all = append(all, createNote(t, notebook, fmt.Sprint(number), ""))
	}
	consult(t, notebook, all[:mostConsulted]...)
	consult(t, notebook, all[0]) // It is now the last one, and nothing had to go for it.
	if count := countIn(t, notebook, "consulted_notes"); count != mostConsulted {
		t.Errorf("%d are kept, want %d", count, mostConsulted)
	}
	consult(t, notebook, all[mostConsulted:]...)
	found, err := notebook.Consulted(t.Context(), Owner(), WholeList)
	got := titles(must(t, found, err).Items)
	if len(got) != mostConsulted || !slices.Equal(got[:3], []string{fmt.Sprint(mostConsulted + 1), fmt.Sprint(mostConsulted), "0"}) || got[mostConsulted-1] != "3" {
		t.Errorf("%d are kept: %q", len(got), got)
	}
}

// The list belongs to one database, so no device sends or gets anything of it.
func TestConsultedNotesAreNotSynced(t *testing.T) {
	w := newSyncWorld(t, 2)
	note := w.sharedNote(Content{Title: "Tree"})
	laptop := w.devices[0].Notebook
	newest := newestIn(t, laptop)
	consult(t, laptop, note)
	if newestIn(t, laptop) != newest {
		t.Error("sync has something to do")
	}
	w.settle()
	requireConsulted(t, laptop, "Tree")
	requireConsulted(t, w.server.Notebook)
	requireConsulted(t, w.devices[1].Notebook)
	edit(t, w.devices[1].Notebook, note.ID, Change{Title: pointer("Oak")}) // What arrives keeps the entry.
	w.settle()
	requireConsulted(t, laptop, "Oak")
}

// A program that does not know the foreign key could leave an entry behind.
func TestCheckFindsAConsultedNoteThatIsGone(t *testing.T) {
	notebook := newNotebook(t)
	consult(t, notebook, createNote(t, notebook, "Tree", ""))
	const reference = ` REFERENCES notes(number) ON DELETE CASCADE`
	setReference := func(old, new string, version int) {
		t.Helper()
		err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error {
			_, err := transaction.ExecContext(t.Context(), fmt.Sprintf(`PRAGMA writable_schema=on;
				UPDATE sqlite_schema SET sql = replace(sql, 'INTEGER PRIMARY KEY%s', 'INTEGER PRIMARY KEY%s') WHERE name = 'consulted_notes';
				PRAGMA schema_version=%d; PRAGMA writable_schema=reset`, old, new, version))
			return err
		})
		must(t, 0, err)
	}
	setReference(reference, "", 1000)
	executeSQL(t, notebook, `INSERT INTO consulted_notes VALUES (99, 99)`)
	setReference("", reference, 1001)
	problems, err := notebook.Check(t.Context(), Owner())
	if must(t, problems, err); len(problems) != 1 || !strings.Contains(problems[0].Detail, "does not exist") {
		t.Errorf("got %+v", problems)
	}
	must(t, 0, notebook.Repair(t.Context(), Owner()))
	requireHealthy(t, notebook)
	requireConsulted(t, notebook, "Tree")
}

func TestListByCreation(t *testing.T) {
	notebook := newNotebook(t)
	clock := time.UnixMilli(1_800_000_000_000)
	notebook.now = func() time.Time { return clock }
	create := func(title, kind string, hidden bool) Note {
		clock = clock.Add(time.Second)
		content := Content{Title: title, Kind: kind, Body: "#wood"}
		if kind == KindEntity {
			content.Properties = aTopic
		}
		return createAs(t, notebook, Owner(), content, hidden)
	}
	first := create("First", "", false)
	create("Second", KindEntity, false)
	create("Hidden", "", true)
	deleteNote(t, notebook, create("Deleted", "", false).ID)
	last := create("Last", "", false)
	for number := range 3 { // They have the date of the last one, so their ids decide.
		_, err := notebook.Import(t.Context(), Owner(), Imported{ID: fmt.Sprintf("ffffffff-0000-4000-8000-00000000000%d", number), Created: last.Created,
			Updated: last.Created, Content: Content{Title: fmt.Sprint("Equal ", number)}})
		must(t, 0, err)
	}
	clock = clock.Add(time.Second)
	edit(t, notebook, first.ID, Change{Body: pointer("#wood again")}) // The last change does not count.

	require := func(viewer Viewer, filter Filter, page Page, total int, want ...string) {
		t.Helper()
		found, err := notebook.ListByCreation(t.Context(), viewer, filter, page)
		if got := titles(must(t, found, err).Notes); !slices.Equal(got, want) || found.Total != total {
			t.Errorf("%+v, %+v: got %q of %d, want %q of %d", filter, page, got, found.Total, want, total)
		}
	}
	require(Owner(), Filter{}, Page{}, 7, "Equal 2", "Equal 1", "Equal 0", "Last", "Hidden", "Second", "First")
	require(Agent("robot", ReadAccess), Filter{}, Page{}, 6, "Equal 2", "Equal 1", "Equal 0", "Last", "Second", "First")
	require(Owner(), Filter{}, Page{Offset: 3, Limit: 2}, 7, "Last", "Hidden")
	require(Owner(), Filter{Tag: "wood"}, Page{}, 4, "Last", "Hidden", "Second", "First")
	require(Owner(), Filter{Kind: KindEntity}, Page{}, 1, "Second")
}

// SQLite would need memory for all long titles if it had to sort them.
func TestListByCreationSortsNothing(t *testing.T) {
	notebook := newNotebook(t)
	err := notebook.read(t.Context(), Owner(), func(s *session) error {
		steps, err := queryAll(s, func(row scanner) (step string, err error) { return step, row.Scan(new(int), new(int), new(int), &step) },
			`EXPLAIN QUERY PLAN SELECT `+summaryColumns+` FROM notes n`+lastCreated.index+` WHERE n.deleted_at IS NULL ORDER BY `+lastCreated.by+` LIMIT 10`)
		if plan := strings.Join(steps, "\n"); !strings.Contains(plan, "notes_live_created") || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("SQLite does this:\n%s", plan)
		}
		return err
	})
	must(t, 0, err)
}
