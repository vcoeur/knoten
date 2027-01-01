package notes

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/store"
)

// dropReferences removes the foreign keys from the schema. Real damage does not respect them, and Check has to find it
// by itself rather than through the check of the storage layer, which does not name the note.
func dropReferences(t *testing.T, notebook *Notebook) {
	t.Helper()
	err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error {
		for _, statement := range []string{
			`PRAGMA writable_schema=on`,
			`UPDATE sqlite_schema SET sql = replace(replace(replace(replace(sql, 'REFERENCES revisions(id)', ''),
				'REFERENCES notes(id)', ''), 'DEFERRABLE INITIALLY DEFERRED', ''), 'ON DELETE CASCADE', '')
				WHERE name IN ('notes', 'revisions')`,
			`UPDATE sqlite_schema SET sql = replace(sql, 'REFERENCES changes(number)', '') WHERE name = 'note_sync'`,
			`UPDATE sqlite_schema SET sql = replace(sql, 'REFERENCES notes(number) ON DELETE CASCADE', '') WHERE name = 'note_properties'`,
			`PRAGMA schema_version=1000`, // Makes every connection read the schema again.
			`PRAGMA writable_schema=reset`,
		} {
			if _, err := transaction.ExecContext(t.Context(), statement); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The first revision of the note is the second one in the database, after that of the schema.
func TestCheckFindsDamage(t *testing.T) {
	const oldRow = `UPDATE notes SET (revision_id, title, body, updated_at) = (SELECT id, title, body, created_at FROM revisions
		WHERE note_id = notes.id ORDER BY sequence LIMIT 1 OFFSET 1) WHERE id = ?`
	for name, damage := range map[string]struct {
		statement  string
		detail     string
		repairable bool
	}{
		"altered body":               {`UPDATE notes SET body = body || 'x' WHERE id = ?`, "differs from its latest revision", false},
		"altered hidden flag":        {`UPDATE notes SET hidden = 1 WHERE id = ?`, "differs from its latest revision", false},
		"altered date":               {`UPDATE notes SET created_at = created_at - 1 WHERE id = ?`, "another date for the creation", false},
		"altered date of a parent":   {`UPDATE revisions SET note_created_at = note_created_at - 1 WHERE sequence = 3 AND note_id = ?`, "another date for the creation", false},
		"altered change date":        {`UPDATE notes SET updated_at = updated_at + 1 WHERE id = ?`, "dates", false},
		"altered author":             {`UPDATE revisions SET author = 'import' WHERE sequence = 3 AND note_id = ?`, "does not match its hash", false},
		"impossible author":          {`UPDATE revisions SET author = 'agent:' WHERE sequence = 3 AND note_id = ?`, "no valid author", false},
		"false gap":                  {`UPDATE revisions SET parent_id = NULL, parent_withheld = 1 WHERE sequence = 3 AND note_id = ?`, "does not match its hash", false},
		"missing version":            {`DELETE FROM derived_versions WHERE note = (SELECT number FROM notes WHERE id = ?)`, "not marked", true},
		"other version":              {`UPDATE derived_versions SET version = 'x' WHERE note = (SELECT number FROM notes WHERE id = ?)`, "not marked", true},
		"altered revision":           {`UPDATE revisions SET body = body || 'x' WHERE sequence = 3 AND note_id = ?`, "does not match its hash", false},
		"altered hash":               {`UPDATE revisions SET hash = x'00' WHERE sequence = 2 AND note_id = ?`, "does not match its hash", false},
		"altered parent":             {`UPDATE revisions SET parent_id = NULL WHERE sequence = 3 AND note_id = ?`, "2 first revisions", false},
		"restored old row":           {oldRow, "old version", false},
		"missing middle revision":    {`DELETE FROM revisions WHERE sequence = 3 AND note_id = ?`, "is missing: it is the parent", false},
		"missing first revision":     {`DELETE FROM revisions WHERE sequence = 2 AND note_id = ?`, "is missing: it is the parent", false},
		"missing latest revision":    {`DELETE FROM revisions WHERE sequence = 4 AND note_id = ?`, "is missing: it is the latest", false},
		"no revision left":           {`DELETE FROM revisions WHERE note_id = ?`, "0 first revisions", false},
		"missing note":               {`DELETE FROM notes WHERE id = ?`, "the note is missing", false},
		"unreadable aliases":         {`UPDATE notes SET aliases = '[' WHERE id = ?`, "cannot be read", false},
		"wrong title key":            {`UPDATE notes SET title_key = 'x' WHERE id = ?`, "look up the title", true},
		"missing tag":                {`DELETE FROM note_tags WHERE note = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"altered link":               {`UPDATE note_links SET target_key = 'x' WHERE note = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"altered value":              {`UPDATE note_properties SET value_key = 'x' WHERE note = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"missing value":              {`DELETE FROM note_properties WHERE note = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"altered alias date":         {`UPDATE note_aliases SET since = 1 WHERE note = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"missing search entry":       {`DELETE FROM search_agents WHERE rowid = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"altered search entry":       {`UPDATE search_owner SET body = 'x' WHERE rowid = (SELECT number FROM notes WHERE id = ?)`, "do not match the note", true},
		"no number for sync":         {`DELETE FROM note_sync WHERE note = (SELECT number FROM notes WHERE id = ?)`, "has no number", true},
		"impossible number for sync": {`UPDATE note_sync SET change_number = 999 WHERE note = (SELECT number FROM notes WHERE id = ?)`, "has no number", true},
		"confirmed elsewhere": {`UPDATE note_sync SET confirmed_id = (SELECT revision_id FROM notes WHERE title = 'Neighbour')
			WHERE note = (SELECT number FROM notes WHERE id = ?)`, "the server confirmed", true},
		"missing attachment record": {`DELETE FROM revision_attachments WHERE revision = (SELECT 2 FROM notes WHERE id = ?)`, "list of attachments", true},
	} {
		t.Run(name, func(t *testing.T) {
			notebook := newNotebook(t)
			note := createNote(t, notebook, "First title", "attachment:"+strings.Repeat("a", 64))
			edit(t, notebook, note.ID, Change{Title: pointer("Second title"), Body: pointer("#tag [[Neighbour]] old"), Properties: pointer(propertiesOf(t, `{"mood":"good"}`))})
			edit(t, notebook, note.ID, Change{Body: pointer("#tag [[Neighbour]] new")})
			createNote(t, notebook, "Neighbour", "[[First title]]")
			requireHealthy(t, notebook)
			dropReferences(t, notebook)
			requireHealthy(t, notebook)
			executeSQL(t, notebook, damage.statement, note.ID)

			problems, err := notebook.Check(t.Context(), Owner())
			isFound := false
			for _, problem := range must(t, problems, err) {
				if problem.NoteID != note.ID && problem.NoteID != "" {
					t.Errorf("a healthy note is accused: %+v", problem)
				}
				if problem.NoteID == note.ID && strings.Contains(problem.Detail, damage.detail) && problem.Repairable == damage.repairable {
					isFound = true
				}
			}
			if !isFound {
				t.Errorf("not found, only %+v", problems)
			}
			if damage.repairable {
				before := contentOf(t, notebook)
				if err := notebook.Repair(t.Context(), Owner()); err != nil {
					t.Fatal(err)
				}
				requireHealthy(t, notebook)
				if contentOf(t, notebook) != before {
					t.Error("the repair changed content")
				}
			}
		})
	}
}

// A new note can get the number of one that is gone, and would then have its values too.
func TestRepairRemovesValuesWithoutANote(t *testing.T) {
	notebook := newNotebook(t)
	createAs(t, notebook, Owner(), Content{Title: "Note", Properties: propertiesOf(t, `{"mood":"good"}`)}, false)
	dropReferences(t, notebook)
	executeSQL(t, notebook, `INSERT INTO note_properties VALUES (999, 'mood', 0, 'bad', 0)`)
	must(t, 0, notebook.Repair(t.Context(), Owner()))
	if all, strays := countIn(t, notebook, `note_properties WHERE name = 'mood'`), countIn(t, notebook, `note_properties WHERE note = 999`); all != 1 || strays != 0 {
		t.Errorf("%d rows are left, %d of them without a note", all, strays)
	}
	requireHealthy(t, notebook)
}

// contentOf returns every note and revision as text, without what is derived from them.
func contentOf(t *testing.T, notebook *Notebook) (content string) {
	t.Helper()
	err := notebook.read(t.Context(), Owner(), func(s *session) error {
		rows, err := queryAll(s, scanText, `
			SELECT concat_ws('|', id, revision_id, hidden, created_at, updated_at, deleted_at, title, kind, aliases, properties, body) FROM notes
			UNION ALL
			SELECT concat_ws('|', sequence, id, note_id, parent_id, second_parent_id, created_at, hex(hash), hidden, deleted, title, kind,
				aliases, properties, body) FROM revisions`)
		content = strings.Join(rows, "\n")
		return err
	})
	return must(t, content, err)
}

// The search tables have an inner index, which can be damaged while their text is right.
func TestRepairOfADamagedSearchIndex(t *testing.T) {
	notebook := newNotebook(t)
	createNote(t, notebook, "Word", "text")
	executeSQL(t, notebook, `DELETE FROM search_owner_data WHERE id > 10`)
	problems, err := notebook.Check(t.Context(), Owner())
	if len(must(t, problems, err)) == 0 {
		t.Error("the damage was not found")
	}
	t.Logf("%+v", problems)
	if err := notebook.Repair(t.Context(), Owner()); err != nil {
		t.Fatal(err)
	}
	requireHealthy(t, notebook)
	if len(search(t, notebook, Owner(), "word")) != 1 {
		t.Error("search does not work after the repair")
	}
}

// After an error of the disk, SQLite ends the transaction by itself. The problems found until then must still be told.
func TestCheckOfDamagedPages(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
	notebook := openNotebook(t, path, key, store.Create)
	note := createNote(t, notebook, "Large", strings.Repeat("wood ", 20_000))
	if err := notebook.store.Close(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	must(t, content, err)
	for position := len(content) / 2; position < len(content)/2+20_000; position += 100 {
		content[position] ^= 0xff
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	notebook = openNotebook(t, path, key, store.Open)
	problems, err := notebook.Check(t.Context(), Owner())
	if len(must(t, problems, err)) == 0 {
		t.Error("the damage was not found")
	}
	_, err = notebook.Revision(t.Context(), Owner(), note.RevisionID)
	requireError(t, "reading damaged pages", err, store.ErrDamaged)
}
