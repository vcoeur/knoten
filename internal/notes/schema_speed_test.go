package notes

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// fillWithBooks adds books, all of one type, and a person for every ten of them. One book in ten has no author.
func fillWithBooks(t *testing.T, notebook *Notebook, books int) {
	t.Helper()
	random := rand.New(rand.NewPCG(1, 2))
	err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error { // One transaction, to build it quickly.
		s := notebook.session(t.Context(), transaction, Owner(), nil)
		add := func(content Content) error {
			content, err := content.clean()
			if err != nil {
				return err
			}
			_, err = s.create(revision{noteID: newNoteID(s.now), created: s.now, noteCreated: s.now, author: authorOwner, state: state{Content: content}})
			return err
		}
		persons := books / 10
		for number := range persons {
			if err := add(Content{Title: fmt.Sprint("Person ", number), Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person"}`)}); err != nil {
				return err
			}
		}
		for number := range books {
			authors := fmt.Sprintf(`"authors":["[[Person %d]]","[[Person %d]]"],`, random.IntN(persons), random.IntN(persons))
			if number%10 == 0 {
				authors = ""
			}
			body := syntheticWords(random, 50+random.IntN(500)) + fmt.Sprintf("[[Book %d]] #tag%d", random.IntN(books), random.IntN(40))
			err := add(Content{Title: fmt.Sprint("Book ", number), Kind: KindSource, Body: body, Properties: propertiesOf(t, fmt.Sprintf(
				`{"type":"book",%s"date":"%d-%02d","doi":"10.1000/%d","rating":%d}`, authors, 1950+number%70, 1+number%12, number, number%5))})
			if err != nil {
				return err
			}
		}
		return nil
	})
	must(t, 0, err)
}

// Renames and the update have no limit here: their time grows with the number of notes, and other work on the computer adds to it.
func TestSpeedOfTheSchema(t *testing.T) {
	count := 500
	if isFullGate() {
		count = 5000
	}
	path, key := filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
	notebook := openNotebook(t, path, key, store.Create)
	fillWithBooks(t, notebook, count)
	measure := func(name string, most time.Duration, action func() error) {
		t.Helper()
		started := time.Now()
		must(t, 0, action())
		elapsed := time.Since(started)
		t.Logf("%-36s %8v", name, elapsed.Round(100*time.Microsecond))
		if most > 0 && elapsed > most {
			t.Errorf("%s took %v, more than %v", name, elapsed, most)
		}
	}
	list := func(want int, filter Filter) func() error {
		return func() error {
			found, err := notebook.List(t.Context(), Owner(), filter, Page{})
			if err == nil && found.Total != want {
				t.Errorf("%+v finds %d notes, want %d", filter, found.Total, want)
			}
			return err
		}
	}
	const quick = time.Second
	measure("list without a filter", quick, list(count+count/10, Filter{}))
	measure("list of a type", quick, list(count, Filter{Type: "book"}))
	measure("list of a date", quick, list(1, Filter{Properties: []PropertyFilter{{"doi", "10.1000/7"}, {"date", "1957-08"}}}))
	measure("list of a year", quick, func() error {
		found, err := notebook.List(t.Context(), Owner(), Filter{Type: "book", Properties: []PropertyFilter{{"date", "1957"}}}, Page{})
		if found.Total < count/70 {
			t.Errorf("%d books of one year", found.Total)
		}
		return err
	})
	measure("list of an author", quick, func() error {
		found, err := notebook.List(t.Context(), Owner(), Filter{Type: "book", Properties: []PropertyFilter{{"authors", "Person 7"}}}, Page{})
		if found.Total == 0 {
			t.Error("no book of this author")
		}
		return err
	})
	measure("search in a type", quick, func() error {
		_, err := notebook.Search(t.Context(), Owner(), "la re", Filter{Type: "book"}, Page{})
		return err
	})
	measure("numbers of notes", quick, func() error {
		counts, err := notebook.CountBySchema(t.Context(), Owner())
		if counts.ByType["book"] != count || counts.ByKind[KindEntity] != count/10 {
			t.Errorf("got %+v", counts)
		}
		return err
	})
	measure("misfits", 3*time.Second, func() error {
		found, err := notebook.Misfits(t.Context(), Owner(), Page{})
		if found.Total != count/10 {
			t.Errorf("%d misfits", found.Total)
		}
		return err
	})
	schema, revisionID := readSchemaOf(t, notebook)
	measure("misfits of another schema", 3*time.Second, func() error {
		schema.Types["book"] = TypeRule{Kind: KindSource, Requires: []string{"authors", "date", "url"}}
		found, err := notebook.NewMisfits(t.Context(), Owner(), schema, Page{})
		if found.Total != count {
			t.Errorf("%d misfits", found.Total)
		}
		return err
	})
	measure("another name for a type", 0, func() (err error) {
		var changed int
		revisionID, changed, err = notebook.RenameType(t.Context(), Owner(), revisionID, "book", "volume")
		if changed != count {
			t.Errorf("%d notes changed", changed)
		}
		return err
	})
	measure("another name for a property", 0, func() error {
		_, changed, err := notebook.RenameProperty(t.Context(), Owner(), revisionID, "authors", "writers")
		if changed != count-count/10 {
			t.Errorf("%d notes changed", changed)
		}
		return err
	})
	requireHealthy(t, notebook)

	makeVersion11(t, notebook)
	must(t, 0, notebook.store.Close())
	measure("first opening of a 1.1 database", 0, func() error {
		notebook = openNotebook(t, path, key, store.Open)
		return nil
	})
	requireHealthy(t, notebook)
}

// makeVersion11 takes away what version 2 adds to a database.
func makeVersion11(t *testing.T, notebook *Notebook) {
	t.Helper()
	err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(t.Context(), removeSchema+`DROP TABLE note_properties;
			UPDATE derived_versions SET version = '2' || substr(version, 2); PRAGMA user_version=6`)
		return err
	})
	must(t, 0, err)
}
