package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func renameType(t *testing.T, notebook *Notebook, name, newName string) (int, error) {
	t.Helper()
	_, revisionID := readSchemaOf(t, notebook)
	_, changed, err := notebook.RenameType(t.Context(), Owner(), revisionID, name, newName)
	return changed, err
}

func renameProperty(t *testing.T, notebook *Notebook, name, newName string) (int, error) {
	t.Helper()
	_, revisionID := readSchemaOf(t, notebook)
	_, changed, err := notebook.RenameProperty(t.Context(), Owner(), revisionID, name, newName)
	return changed, err
}

// A change of many notes is only quick if the statements that it needs for each of them are all kept.
func TestStatementsAreKeptForATransaction(t *testing.T) {
	notebook := newLibrary(t)
	cosmos := noteTitled(t, notebook, "Cosmos")
	err := notebook.write(t.Context(), Owner(), owner, func(s *session) error {
		for number := range 3 {
			next := cosmos.state()
			next.Body = fmt.Sprintf("[[Kim]] #tag%d", number)
			next.Aliases = []string{fmt.Sprint("Alias ", number)}
			next.Properties = propertiesOf(t, fmt.Sprintf(`{"type":"book","authors":"[[Kim]]","doi":"%d"}`, number))
			saved, err := s.replace(cosmos, next, nil)
			if err != nil {
				return err
			}
			cosmos = saved
		}
		if len(s.prepared) == 0 || len(s.prepared) > mostPrepared/2 {
			t.Errorf("a save keeps %d statements", len(s.prepared))
		}
		for number := range 2 * mostPrepared { // What is over the limit works too.
			var got int
			if err := s.queryRow(fmt.Sprintf(`SELECT %d + ?`, number), 1).Scan(&got); err != nil || got != number+1 {
				t.Errorf("query %d: got %d, %v", number, got, err)
			}
		}
		if len(s.prepared) != mostPrepared {
			t.Errorf("%d statements are kept", len(s.prepared))
		}
		return nil
	})
	must(t, 0, err)
	requireHealthy(t, notebook)
}

func TestRenameAType(t *testing.T) {
	notebook := newLibrary(t)
	hidden := createAs(t, notebook, Owner(), Content{Title: "Secret", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person"}`)}, true)
	trashed := deleteNote(t, notebook, createAs(t, notebook, Owner(), Content{Title: "Gone", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person"}`)}, false).ID)
	other := importOld(t, notebook, 1, Content{Title: "Inside", Kind: KindNote, Properties: propertiesOf(t, `{"type":"idea","about":{"type":"person"},"text":"\"type\":\"person\""}`)})
	strange, err := schemaNoteOf(t, notebook).Properties.With(map[string]json.RawMessage{
		"type person": json.RawMessage(`{"color":[1.50],"kind":"entity","meant_for":"Somebody"}`), "rule x": json.RawMessage(`1.0`)}, nil)
	replaceSchema(t, notebook, must(t, strange, err))
	kim, before := noteTitled(t, notebook, "Kim"), contentOf(t, notebook)
	notebook.now = func() time.Time { return time.Now().Add(time.Hour) }
	lastChanged := func() []string {
		found, err := notebook.List(t.Context(), Owner(), Filter{}, Page{})
		return titles(must(t, found, err).Notes)
	}
	order := lastChanged()

	changed, err := renameType(t, notebook, "person", "human being")
	if must(t, changed, err) != 4 { // Kim, the hidden one, the one in the trash and the one in the inbox.
		t.Errorf("%d notes changed", changed)
	}
	schema, _ := readSchemaOf(t, notebook)
	if _, exists := schema.Types["person"]; exists || schema.Types["human being"].MeantFor != "Somebody" ||
		!slices.Equal(schema.Properties["authors"].To.Types, []string{"human being", "organization"}) {
		t.Errorf("the schema is %+v", schema)
	}
	if text := schemaNoteOf(t, notebook).Properties.String(); !strings.Contains(text, `"type human being":{"color":[1.50],`) || !strings.Contains(text, `"rule x":1.0`) {
		t.Errorf("the schema is %s", text)
	}
	for _, old := range []Note{kim, hidden, trashed} {
		note, err := notebook.Get(t.Context(), Owner(), old.ID)
		if must(t, note, err).Properties != propertiesOf(t, `{"type":"human being"}`) || note.Hidden != old.Hidden || note.InTrash() != old.InTrash() {
			t.Errorf("got %+v", note)
		}
		history := historyOf(t, notebook, Owner(), old.ID)
		if history[0].ParentID != old.RevisionID || history[0].Author != authorOwner {
			t.Errorf("the history is %+v", history)
		}
		if !note.Deleted.Equal(old.Deleted) || !note.Updated.Equal(old.Updated) || !history[0].Created.Equal(old.Updated) {
			t.Errorf("the date of the last change moved from %v to %v", old.Updated, note.Updated)
		}
	}
	if got := lastChanged(); !slices.Equal(got, order) {
		t.Errorf("the list is in the order %q, and was in the order %q", got, order)
	}
	if same, err := notebook.Get(t.Context(), Owner(), other.ID); must(t, same, err).RevisionID != other.RevisionID {
		t.Error("a note changed that only has the word elsewhere")
	}
	if got := misfitsOf(t, notebook, Owner()); len(got) != 0 {
		t.Errorf("the rename leaves %q", got)
	}
	requireHealthy(t, notebook)

	// And back. Everything but the history is as before.
	changed, err = renameType(t, notebook, "human being", "person")
	if must(t, changed, err) != 4 || schemaNoteOf(t, notebook).Properties != strange {
		t.Errorf("%d notes changed, and the schema is %s", changed, schemaNoteOf(t, notebook).Properties)
	}
	if strings.Count(contentOf(t, notebook), "\n") != strings.Count(before, "\n")+10 {
		t.Error("the old revisions are gone")
	}
	// The name in the note that Today makes.
	changed, err = renameType(t, notebook, "journal", "Journal")
	must(t, changed, err)
	today, _, err := notebook.Today(t.Context(), Owner(), hiddenDay)
	if must(t, today, err).Properties != propertiesOf(t, `{"date":"2027-01-02","type":"Journal"}`) {
		t.Errorf("today is %s", today.Properties)
	}
	requireHealthy(t, notebook)
}

func TestRenameAProperty(t *testing.T) {
	notebook := newLibrary(t)
	createAs(t, notebook, Owner(), Content{Title: "Paper", Kind: KindSource,
		Properties: propertiesOf(t, `{"type":"article","authors":["[[Kim]]","[[Nobody]]"],"date":"2023","url":"https://example.org","rating":1.50}`)}, false)
	hasBoth := deleteNote(t, notebook, importOld(t, notebook, 1, Content{Title: "Gone", Properties: propertiesOf(t, `{"authors":"a","writers":"b"}`)}).ID)
	kim := noteTitled(t, notebook, "Kim")
	links := func() []string {
		found, err := notebook.Backlinks(t.Context(), Owner(), kim.ID, WholeList)
		return titles(must(t, found, err).Notes)
	}
	before := links()
	changed, err := renameProperty(t, notebook, "authors", "writers")
	if must(t, changed, err) != 2 {
		t.Errorf("%d notes changed", changed)
	}
	if got := noteTitled(t, notebook, "Paper").Properties; got != propertiesOf(t, `{"type":"article","writers":["[[Kim]]","[[Nobody]]"],"date":"2023","url":"https://example.org","rating":1.50}`) {
		t.Errorf("got %s", got)
	}
	schema, _ := readSchemaOf(t, notebook)
	if _, exists := schema.Properties["authors"]; exists || schema.Properties["writers"].Form != FormLink || !slices.Contains(schema.Types["book"].Requires, "writers") {
		t.Errorf("got %+v", schema)
	}
	if got := links(); !slices.Equal(got, before) || len(got) != 2 {
		t.Errorf("the backlinks are %q, and were %q", got, before)
	}
	if note, err := notebook.Get(t.Context(), Owner(), hasBoth.ID); must(t, note, err).RevisionID != hasBoth.RevisionID {
		t.Error("the note in the trash with both changed")
	}
	if got := misfitsOf(t, notebook, Owner()); len(got) != 0 {
		t.Errorf("the rename leaves %q", got)
	}
	requireHealthy(t, notebook)
}

// A merge can leave a name in a list that no definition has any more. Then the new name can be there already.
func TestANewNameIsNamedOnce(t *testing.T) {
	notebook := newLibrary(t)
	stored, err := schemaNoteOf(t, notebook).Properties.With(map[string]json.RawMessage{
		"type book": json.RawMessage(`{"kind":"source","requires":["authors","url","writers"]}`), "type web": json.RawMessage(`{"kind":"source","requires":["url","writers"],"suggests":["authors","doi"]}`),
		"type media": json.RawMessage(`{"kind":"source","requires":["authors"],"suggests":["writers","doi"]}`)}, nil)
	replaceSchema(t, notebook, must(t, stored, err))
	changed, err := renameProperty(t, notebook, "authors", "writers")
	must(t, changed, err)
	schema, _ := readSchemaOf(t, notebook)
	for name, want := range map[string]string{"book": "[writers url] []", "web": "[url writers] [doi]", "media": "[writers] [doi]"} {
		if got := fmt.Sprint(schema.Types[name].Requires, schema.Types[name].Suggests); got != want {
			t.Errorf("%s names %s, want %s", name, got, want)
		}
	}
	if problems := problemsOf(schema); len(problems) != 0 {
		t.Errorf("the schema has the problems %v", problems)
	}
}

// One note that goes over a limit refuses the rename of all, also of those that were changed before it.
func TestARenameOverALimit(t *testing.T) {
	for name, test := range map[string]struct {
		content Content
		newName string
	}{
		"size":    {Content{Title: "Full", Properties: propertiesOf(t, `{"type":"person","text":"`+strings.Repeat("x", MaxDetailsSize-len(`Full{"type":"person","text":""}`))+`"}`)}, "persons"},
		"entries": {Content{Title: "Full", Body: strings.Repeat("[[a]] ", MaxEntries), Properties: propertiesOf(t, `{"type":"person"}`)}, aFile}, // It counts as an attachment.
	} {
		t.Run(name, func(t *testing.T) {
			notebook := newNotebook(t)
			importOld(t, notebook, 1, Content{Title: "First", Properties: propertiesOf(t, `{"type":"person"}`)})
			importOld(t, notebook, 2, test.content)
			before, newest := contentOf(t, notebook), newestIn(t, notebook)
			changed, err := renameType(t, notebook, "person", test.newName)
			requireError(t, "the rename", err, ErrTooLong)
			if changed != 0 || contentOf(t, notebook) != before || newestIn(t, notebook) != newest {
				t.Errorf("it changed %d notes, or something else", changed)
			}
		})
	}
}

func TestRefusedRenames(t *testing.T) {
	notebook := newLibrary(t)
	edit(t, notebook, noteTitled(t, notebook, "Cosmos").ID, Change{Properties: pointer(propertiesOf(t, `{"type":"book","authors":"[[Kim]]","writers":"Kim"}`))})
	unreadable, err := schemaNoteOf(t, notebook).Properties.With(map[string]json.RawMessage{"type broken": json.RawMessage(`5`)}, nil)
	replaceSchema(t, notebook, must(t, unreadable, err))
	before, newest := contentOf(t, notebook), newestIn(t, notebook)
	for _, test := range []struct {
		rename   func(*testing.T, *Notebook, string, string) (int, error)
		from, to string
		want     string
	}{
		{renameType, "nothing", "x", "type nothing unknown_type nothing"},
		{renameType, "book", "web", "type web similar_name web"},
		{renameType, "book", "Wéb", "type Wéb similar_name Wéb"},
		{renameType, "book", "broken", "type broken similar_name broken"},
		{renameType, "book", "", "type  bad_name"},
		{renameType, "book", " x", "type  x bad_name  x"},
		{renameProperty, "nothing", "x", "property nothing unknown_property nothing"},
		{renameProperty, "type", "sort", "property type reserved type"},
		{renameProperty, "source", "from", "property source reserved source"},
		{renameProperty, "date", "day", "property date reserved date"},
		{renameProperty, "files", "file", "property files reserved files"},
		{renameProperty, "url", "date", "property date reserved date"},
		{renameProperty, "url", "Date", "property Date similar_name Date"},
		{renameProperty, "url", "doi", "property doi similar_name doi"},
		{renameProperty, "authors", "writers", "property writers has_both Cosmos"},
	} {
		changed, err := test.rename(t, notebook, test.from, test.to)
		requireReasons(t, test.from+" to "+test.to, err, test.want)
		if changed != 0 {
			t.Errorf("%d notes changed", changed)
		}
	}
	_, _, err = notebook.RenameType(t.Context(), Owner(), "old", "book", "volume")
	requireError(t, "a rename in an older schema", err, ErrConflict)
	for _, name := range []string{"book", "authors"} {
		rename := renameType
		if name == "authors" {
			rename = renameProperty
		}
		changed, err := rename(t, notebook, name, name)
		if must(t, changed, err) != 0 {
			t.Errorf("the same name changed %d notes", changed)
		}
	}
	if contentOf(t, notebook) != before || newestIn(t, notebook) != newest {
		t.Error("a refused rename changed something")
	}
}

// A rename that is stopped at any statement leaves everything as it was, or is complete.
func TestAnInterruptedRename(t *testing.T) {
	notebook := newLibrary(t)
	before, _ := readSchemaOf(t, notebook)
	content := contentOf(t, notebook)
	for statements := 1; ; statements++ {
		_, revisionID := readSchemaOf(t, notebook)
		limited, cancel := context.WithCancel(t.Context())
		_, _, err := notebook.RenameType(&stoppingContext{limited, cancel, statements}, Owner(), revisionID, "person", "human")
		cancel()
		if err == nil {
			if statements < 20 {
				t.Errorf("it is over after %d statements", statements)
			}
			break
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if contentOf(t, notebook) != content {
			t.Fatalf("something is left of a rename that was stopped at statement %d", statements)
		}
	}
	after, _ := readSchemaOf(t, notebook)
	if before.Types["person"].MeantFor != after.Types["human"].MeantFor || noteTitled(t, notebook, "Kim").Properties != propertiesOf(t, `{"type":"human"}`) {
		t.Errorf("got %+v", after)
	}
	requireHealthy(t, notebook)
}

func TestRenamesAndSync(t *testing.T) {
	for name, devices := range map[string][2]int{"on a device": {1, 0}, "on the server": {0, 1}, "on one of two devices": {1, 2}} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 2)
			renaming, other := w.places()[devices[0]], w.places()[devices[1]]
			kim := createAs(t, renaming.Notebook, Owner(), Content{Title: "Kim", Kind: KindEntity, Body: "1\n", Properties: propertiesOf(t, `{"type":"person","phone":"1"}`)}, false)
			gone := createAs(t, renaming.Notebook, Owner(), Content{Title: "Gone", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person"}`)}, false)
			w.passTime()
			changeSchema(t, renaming.Notebook, func(s *Schema) { s.Properties["phone"] = PropertyRule{Form: FormText} })
			w.settle()
			changed, err := renameType(t, renaming.Notebook, "person", "human")
			must(t, changed, err)
			changed, err = renameProperty(t, renaming.Notebook, "phone", "telephone")
			must(t, changed, err)
			// Meanwhile, the other side knows nothing of it.
			w.passTime()
			late := createAs(t, other.Notebook, Owner(), Content{Title: "Lee", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person","phone":"2"}`)}, false)
			edit(t, other.Notebook, kim.ID, Change{Body: pointer("1\n2\n")})
			deleteNote(t, other.Notebook, gone.ID)
			w.settle()
			for _, place := range w.places() {
				note := getNote(t, place, kim.ID)
				if note.Body != "1\n2\n" || note.Properties != propertiesOf(t, `{"type":"human","telephone":"1"}`) {
					t.Errorf("%s has %+v", place.name, note)
				}
				if gone := getNote(t, place, gone.ID); !gone.InTrash() || gone.Properties != propertiesOf(t, `{"type":"human"}`) {
					t.Errorf("the note deleted on %s is now %+v on %s", other.name, gone, place.name)
				}
				if got := misfitsOf(t, place.Notebook, Owner()); !slices.Equal(got, []string{"Lee: type unknown_type person"}) {
					t.Errorf("%s has to repair %q", place.name, got)
				}
				conflicts, err := place.OpenConflicts(t.Context(), Owner(), "", Page{})
				if must(t, conflicts, err).Total != 0 {
					t.Errorf("%s has %d conflicts", place.name, conflicts.Total)
				}
			}
			if late := getNote(t, renaming, late.ID); late.Properties != propertiesOf(t, `{"type":"person","phone":"2"}`) {
				t.Errorf("a sync changed %s", late.Properties)
			}

			// Back again, from the other side.
			changed, err = renameType(t, other.Notebook, "human", "person")
			must(t, changed, err)
			w.settle()
			for _, place := range w.places() {
				if got := misfitsOf(t, place.Notebook, Owner()); len(got) != 0 {
					t.Errorf("%s has to repair %q", place.name, got)
				}
			}
		})
	}

	// If the definition is changed elsewhere, one schema wins as a whole, and the one without the new name needs the same rename again.
	for name, test := range map[string]struct {
		rename   func(*testing.T, *Notebook, string, string) (int, error)
		from, to string
		change   func(*Schema)
		misfit   string
	}{
		"type": {renameType, "person", "human", func(s *Schema) { s.Types["person"] = TypeRule{Kind: KindEntity, MeantFor: "Somebody"} }, "Kim: type unknown_type human"},
		"property": {renameProperty, "authors", "writers", func(s *Schema) { s.Properties["authors"] = PropertyRule{Form: FormLink, Several: true} },
			"Cosmos: authors missing"},
	} {
		for _, devices := range [][2]int{{1, 0}, {2, 1}, {0, 1}} { // The schema that is on the server first wins.
			isLost := devices[0] > devices[1]
			t.Run(fmt.Sprint(name, " beside another definition, ", devices), func(t *testing.T) {
				w := newSyncWorld(t, 2)
				renaming, other := w.places()[devices[0]], w.places()[devices[1]]
				createAs(t, renaming.Notebook, Owner(), Content{Title: "Kim", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person"}`)}, false)
				w.passTime()
				if name == "property" {
					createAs(t, renaming.Notebook, Owner(), Content{Title: "Cosmos", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book","authors":"[[Kim]]"}`)}, false)
				}
				w.settle()
				changed, err := test.rename(t, renaming.Notebook, test.from, test.to)
				if must(t, changed, err) != 1 {
					t.Errorf("%d notes changed", changed)
				}
				changeSchema(t, other.Notebook, test.change)
				w.settle()
				requireMisfits := func(want ...string) {
					t.Helper()
					for _, place := range w.places() {
						if got := misfitsOf(t, place.Notebook, Owner()); !slices.Equal(got, want) {
							t.Errorf("%s has to repair %q, want %q", place.name, got, want)
						}
					}
				}
				if !isLost {
					requireMisfits()
					return
				}
				requireMisfits(test.misfit)
				changed, err = test.rename(t, other.Notebook, test.from, test.to)
				if must(t, changed, err) != 0 {
					t.Errorf("the second time, %d notes changed", changed)
				}
				w.settle()
				requireMisfits()
			})
		}
	}
}
