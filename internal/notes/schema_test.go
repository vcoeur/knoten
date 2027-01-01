package notes

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// startSchemaHash can never change after a release: the databases that exist have this first revision, and new ones must have it too.
const startSchemaHash = "e74c202f18d0ad73df0de1cded031f511a3d2cfdbf6a997f891ab167904af32c"

// removeSchema makes a database look like one from before version 2.
const removeSchema = `DELETE FROM search_owner WHERE rowid = (SELECT number FROM notes WHERE id = '` + SchemaID + `');
	DELETE FROM search_agents WHERE rowid = (SELECT number FROM notes WHERE id = '` + SchemaID + `');
	DELETE FROM notes WHERE id = '` + SchemaID + `';`

func TestStartSchemaIsTheSameEverywhere(t *testing.T) {
	notebook := newNotebook(t)
	var first revision
	err := notebook.read(t.Context(), Owner(), func(s *session) (err error) {
		note, err := s.loadSchemaNote()
		if err != nil {
			return err
		}
		first, err = s.loadAnyRevision(note.RevisionID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(first.hash()); got != startSchemaHash || got != hex.EncodeToString(first.storedHash) {
		t.Errorf("the start schema has the hash %s, and stored is %x", got, first.storedHash)
	}
	if again, err := ParseProperties([]byte(first.Properties.String())); err != nil || again != first.Properties {
		t.Errorf("the start schema is not in the usual form: %v, %v", err, again)
	}
	requireHealthy(t, notebook)
}

func readSchemaOf(t *testing.T, notebook *Notebook) (Schema, string) {
	t.Helper()
	schema, revisionID, err := notebook.Schema(t.Context(), Owner())
	return must(t, schema, err), revisionID
}

// changeSchema saves a change that has to be accepted.
func changeSchema(t *testing.T, notebook *Notebook, change func(*Schema)) Schema {
	t.Helper()
	schema, revisionID := readSchemaOf(t, notebook)
	change(&schema)
	_, err := notebook.SaveSchema(t.Context(), Owner(), revisionID, schema)
	must(t, 0, err)
	saved, _ := readSchemaOf(t, notebook)
	return saved
}

// reasonsOf writes the problems of an error in the form "property reason value".
func reasonsOf(err error) (reasons []string) {
	broken, isBroken := err.(*BrokenRulesError)
	if !isBroken {
		return nil
	}
	for _, problem := range broken.Problems {
		reasons = append(reasons, strings.TrimSpace(problem.Property+" "+problem.Reason+" "+problem.Value))
	}
	return reasons
}

func requireReasons(t *testing.T, action string, err error, want ...string) {
	t.Helper()
	if got := reasonsOf(err); !slices.Equal(got, want) {
		t.Errorf("%s: got %q (%v), want %q", action, got, err, want)
	}
}

func problemsOf(schema Schema) (problems []BrokenRule) {
	schema.problems(func(problem BrokenRule) { problems = append(problems, problem) })
	return problems
}

func TestStartSchemaFitsItsOwnRules(t *testing.T) {
	schema, _ := readSchemaOf(t, newNotebook(t))
	if problems := problemsOf(schema); len(problems) > 0 {
		t.Errorf("got %+v", problems)
	}
	for name, kind := range map[string]string{"web": KindSource, "article": KindSource, "book": KindSource, "media": KindSource, "document": KindSource,
		"journal": KindNote, "idea": KindNote, "draft": KindNote, "person": KindEntity, "organization": KindEntity, "topic": KindEntity, "thing": KindEntity} {
		if rule := schema.Types[name]; rule.Kind != kind || rule.MeantFor == "" {
			t.Errorf("%s is %+v", name, rule)
		}
	}
	if len(schema.Types) != 12 || len(schema.Properties) != 6 || schema.Today != "journal" {
		t.Errorf("got %+v", schema)
	}
	if got := schema.Suggested(KindLiterature, ""); !slices.Equal(got, []string{"location"}) {
		t.Errorf("a literature note suggests %q", got)
	}
}

func TestSaveSchema(t *testing.T) {
	notebook := newNotebook(t)
	person := createAs(t, notebook, Owner(), Content{Title: "Kim", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person"}`)}, false)
	schema, first := readSchemaOf(t, notebook)
	save := func(startedFrom string, change func(*Schema)) (string, error) {
		changed, _ := readSchemaOf(t, notebook)
		change(&changed)
		problems, _, err := notebook.CheckSchema(t.Context(), Owner(), changed)
		must(t, 0, err)
		revisionID, err := notebook.SaveSchema(t.Context(), Owner(), startedFrom, changed)
		if (len(problems) > 0) != (len(reasonsOf(err)) > 0) {
			t.Errorf("the test finds %+v, and the save says %v", problems, err)
		}
		return revisionID, err
	}
	if same, err := save(first, func(*Schema) {}); must(t, same, err) != first {
		t.Error("a save without a difference makes a revision")
	}
	second, err := save(first, func(s *Schema) {
		s.Properties["episode"] = PropertyRule{Form: FormNumber}
		s.Types["podcast"] = TypeRule{Kind: KindSource, MeantFor: "One episode", Requires: []string{"url"}, Suggests: []string{"episode"}}
	})
	must(t, second, err)
	saved, revisionID := readSchemaOf(t, notebook)
	schema.Properties["episode"], schema.Types["podcast"] = saved.Properties["episode"], saved.Types["podcast"]
	if revisionID != second || !reflect.DeepEqual(saved, schema) || saved.Types["podcast"].MeantFor != "One episode" {
		t.Errorf("got %+v, want %+v", saved, schema)
	}
	_, err = save(first, func(s *Schema) { s.Today = "idea" })
	requireError(t, "a change of an older schema", err, ErrConflict)
	if text := err.Error(); !strings.HasPrefix(text, "the schema has changed since ") || !strings.Contains(text, second) {
		t.Errorf("a change of an older schema: %s", text)
	}

	for name, test := range map[string]struct {
		change func(*Schema)
		want   []string
	}{
		"fixed property":      {func(s *Schema) { s.Properties["date"] = PropertyRule{Form: FormText} }, []string{"property date reserved date"}},
		"name of a property":  {func(s *Schema) { s.Properties[" x"] = PropertyRule{Form: FormText} }, []string{"property  x bad_name  x"}},
		"form":                {func(s *Schema) { s.Properties["x"] = PropertyRule{Form: "color"} }, []string{"property x unknown_form color"}},
		"destination":         {func(s *Schema) { s.Properties["x"] = PropertyRule{Form: FormText, To: &Destination{Kind: KindEntity}} }, []string{"property x destination_without_links text"}},
		"kind of destination": {func(s *Schema) { s.Properties["x"] = PropertyRule{Form: FormLink, To: &Destination{Kind: KindInbox}} }, []string{"property x unknown_kind inbox"}},
		"type of destination": {func(s *Schema) {
			s.Properties["x"] = PropertyRule{Form: FormLink, To: &Destination{Kind: KindEntity, Types: []string{"book", "nobody"}}}
		}, []string{"property x type_of_other_kind book", "property x unknown_type nobody"}},
		"name of a type": {func(s *Schema) { s.Types[""] = TypeRule{Kind: KindNote} }, []string{"type  bad_name"}},
		"kind of a type": {func(s *Schema) { s.Types["x"] = TypeRule{Kind: kindSchema} }, []string{"type x unknown_kind schema"}},
		"properties of a type": {func(s *Schema) {
			s.Types["x"] = TypeRule{Kind: KindNote, Requires: []string{"type", "nothing", "url"}, Suggests: []string{"url", "date"}}
		}, []string{"type x reserved type", "type x unknown_property nothing", "type x repeated url"}},
		"type of today": {func(s *Schema) { s.Today = "book" }, []string{"today type_of_other_kind book"}},
		"similar property": {func(s *Schema) {
			s.Properties["Épisode"] = PropertyRule{Form: FormText}
		}, []string{"property episode similar_name episode", "property Épisode similar_name Épisode"}},
		"similar to a fixed property": {func(s *Schema) { s.Properties["Date"] = PropertyRule{Form: FormText} }, []string{"property Date similar_name Date"}},
		"similar type": {func(s *Schema) {
			s.Types["Book"] = TypeRule{Kind: KindSource}
		}, []string{"type Book similar_name Book", "type book similar_name book"}},
		"unknown type of today": {func(s *Schema) { s.Today = "x" }, []string{"today unknown_type x"}},
		"property in use":       {func(s *Schema) { delete(s.Properties, "episode") }, []string{"type podcast unknown_property episode"}},
		"type in use":           {func(s *Schema) { delete(s.Types, "person") }, []string{"property authors unknown_type person", "type person in_use person"}},
		"other kind for a type": {func(s *Schema) {
			s.Types["person"] = TypeRule{Kind: KindNote}
		}, []string{"property authors type_of_other_kind person", "type person in_use person"}},
	} {
		_, err := save(second, test.change)
		requireReasons(t, name, err, test.want...)
	}
	if _, now := readSchemaOf(t, notebook); now != second {
		t.Error("a refused schema was saved")
	}

	// Only a live note keeps its type.
	deleteNote(t, notebook, person.ID)
	changeSchema(t, notebook, func(s *Schema) {
		delete(s.Types, "person")
		s.Properties["authors"] = PropertyRule{Form: FormText}
	})
	history := countIn(t, notebook, "revisions WHERE note_id = ?", SchemaID)
	if history != 3 {
		t.Errorf("the schema has %d revisions, want 3", history)
	}
	requireHealthy(t, notebook)
}

// An agent can send a preview of 1 MB in which one long name has very many problems.
func TestManyProblemsOfOneEntryNeedLittleMemory(t *testing.T) {
	const count, most = 300_000, 40 << 20
	notebook := newNotebook(t)
	name, wrong := strings.Repeat("n", 5900), make([]string, count)
	for what, schema := range map[string]Schema{
		"property": {Properties: map[string]PropertyRule{name: {Form: FormLink, To: &Destination{Kind: KindNote, Types: wrong}}}},
		"type":     {Types: map[string]TypeRule{name: {Kind: KindNote, Requires: wrong}}},
	} {
		var problems []BrokenRule
		var more int
		var err error
		memory := highestMemory(func() {
			problems, more, err = notebook.CheckSchema(t.Context(), Agent("robot", ReadAccess), schema)
		})
		if must(t, problems, err); len(problems) != mostRefused || len(problems)+more != count+1 { // With the name itself.
			t.Errorf("%s: %d problems and %d more", what, len(problems), more)
		}
		t.Logf("%s: %.1f MB", what, float64(memory)/(1<<20))
		if memory > most {
			t.Errorf("%s: %d MB of memory, want at most %d", what, memory>>20, most>>20)
		}
	}
}

// Sync can leave more problems than an error lists. A new one after them is still found.
func TestANewProblemAfterManyOldOnes(t *testing.T) {
	notebook := newNotebook(t)
	old := make([]string, 2*mostRefused)
	for number := range old {
		old[number] = fmt.Sprint("gone ", number)
	}
	encoded, err := json.Marshal(TypeRule{Kind: KindNote, Requires: old})
	strange, withErr := schemaNoteOf(t, notebook).Properties.With(map[string]json.RawMessage{"type a": must(t, encoded, err)}, nil)
	replaceSchema(t, notebook, must(t, strange, withErr))
	schema, revisionID := readSchemaOf(t, notebook)
	schema.Types["z"] = TypeRule{Kind: KindNote, Requires: []string{"nothing"}}
	_, err = notebook.SaveSchema(t.Context(), Owner(), revisionID, schema)
	requireReasons(t, "one more", err, "type z unknown_property nothing")
}

func TestSentencesAboutASchema(t *testing.T) {
	schema := Schema{Types: map[string]TypeRule{"scrap": {Kind: KindInbox}, strings.Repeat("x", 1500): {Kind: KindNote}}}
	var texts []string
	for _, problem := range problemsOf(schema) {
		texts = append(texts, problem.explanation())
	}
	want := []string{"a type or a link in the schema cannot have this kind: use source, literature, note or entity", "a name is one line of text, with at most 1000 bytes and without spaces around it"}
	if !slices.Equal(texts, want) {
		t.Errorf("got %q", texts)
	}
	notebook := newNotebook(t)
	importOld(t, notebook, 1, Content{Title: "Old", Kind: "permanent"})
	found, err := notebook.Misfits(t.Context(), Owner(), Page{})
	if text := must(t, found, err).Items[0].Problems[0].String(); !strings.HasSuffix(text, "use source, literature, note, entity or inbox") {
		t.Errorf("a note has the problem %s", text)
	}
}

// A later version can add what this one does not know. A change of something else must keep it, byte for byte.
func TestSchemaKeepsWhatItDoesNotUnderstand(t *testing.T) {
	notebook := newNotebook(t)
	note := schemaNoteOf(t, notebook)
	strange, err := note.Properties.With(map[string]json.RawMessage{"rule x": json.RawMessage(`[1.50]`), "type book": json.RawMessage(`{"color":"red","kind":"source"}`),
		"property mood": json.RawMessage(`{"form":"color"}`), "type broken": json.RawMessage(`"x"`), "property date": json.RawMessage(`{"form":"number"}`)}, nil)
	replaceSchema(t, notebook, must(t, strange, err))
	schema := changeSchema(t, notebook, func(s *Schema) { s.Types["trip"] = TypeRule{Kind: KindNote} })
	if schema.Types["book"].Kind != KindSource || schema.Properties["mood"].Form != "color" || schema.Types["broken"].Kind != "" {
		t.Errorf("got %+v", schema)
	}
	if rule, isKnown := schema.Property("date"); !isKnown || rule.Form != FormDate {
		t.Errorf("a date has the rule %+v", rule)
	}
	want, err := strange.With(map[string]json.RawMessage{"type trip": json.RawMessage(`{"kind":"note"}`)}, nil)
	if got := schemaNoteOf(t, notebook).Properties; got != must(t, want, err) {
		t.Errorf("got %s\nwant %s", got, want)
	}
	createAs(t, notebook, Owner(), Content{Title: "Sad", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"topic","mood":[1]}`)}, false)
}

// The same holds for a change of the definition itself.
func TestAChangedDefinitionKeepsUnknownFields(t *testing.T) {
	notebook := newNotebook(t)
	strange, err := schemaNoteOf(t, notebook).Properties.With(map[string]json.RawMessage{
		"type trip":     json.RawMessage(`{"color":"red","kind":"note","meant_for":"A trip","suggests":["url"]}`),
		"property with": json.RawMessage(`{"form":"link","label":[1.50],"to":{"depth":2,"kind":"entity","types":["person"]}}`),
		"property gone": json.RawMessage(`{"color":"red","form":"text"}`)}, nil)
	replaceSchema(t, notebook, must(t, strange, err))
	changeSchema(t, notebook, func(s *Schema) {
		s.Types["trip"] = TypeRule{Kind: KindNote, MeantFor: "A journey", Requires: []string{"date"}}
		s.Properties["with"] = PropertyRule{Form: FormLink, Several: true, To: &Destination{Kind: KindEntity}}
		delete(s.Properties, "gone")
	})
	want, err := strange.With(map[string]json.RawMessage{
		"type trip":     json.RawMessage(`{"color":"red","kind":"note","meant_for":"A journey","requires":["date"]}`),
		"property with": json.RawMessage(`{"form":"link","label":[1.50],"several":true,"to":{"depth":2,"kind":"entity"}}`)}, []string{"property gone"})
	if got := schemaNoteOf(t, notebook).Properties; got != must(t, want, err) {
		t.Errorf("got %s\nwant %s", got, want)
	}
	changeSchema(t, notebook, func(s *Schema) { s.Properties["with"] = PropertyRule{Form: FormText} })
	want, err = want.With(map[string]json.RawMessage{"property with": json.RawMessage(`{"form":"text","label":[1.50]}`)}, nil)
	if got := schemaNoteOf(t, notebook).Properties; got != must(t, want, err) {
		t.Errorf("without a destination: got %s\nwant %s", got, want)
	}
}

// Two devices can each add one of two similar names.
func TestSimilarNamesFromSyncStopNothing(t *testing.T) {
	notebook := newNotebook(t)
	pair, err := schemaNoteOf(t, notebook).Properties.With(map[string]json.RawMessage{"type Book": json.RawMessage(`{"kind":"source"}`), "property URL": json.RawMessage(`{"form":"text"}`)}, nil)
	replaceSchema(t, notebook, must(t, pair, err))
	schema := changeSchema(t, notebook, func(s *Schema) {
		s.Types["trip"] = TypeRule{Kind: KindNote}
		s.Types["Book"] = TypeRule{Kind: KindSource, MeantFor: "Novels"}
	})
	if schema.Types["Book"].MeantFor != "Novels" || schema.Types["book"].MeantFor == "" || schema.Properties["URL"].Form != FormText {
		t.Errorf("got %+v", schema)
	}
	changed, revisionID := readSchemaOf(t, notebook)
	changed.Types["BOOK"] = TypeRule{Kind: KindSource}
	_, err = notebook.SaveSchema(t.Context(), Owner(), revisionID, changed)
	requireReasons(t, "a third one", err, "type BOOK similar_name BOOK")
	changeSchema(t, notebook, func(s *Schema) { delete(s.Types, "Book") })
}

func schemaNoteOf(t *testing.T, notebook *Notebook) (note Note) {
	t.Helper()
	err := notebook.read(t.Context(), Owner(), func(s *session) (err error) {
		note, err = s.loadSchemaNote()
		return err
	})
	return must(t, note, err)
}

// replaceSchema saves what SaveSchema would refuse, as sync can.
func replaceSchema(t *testing.T, notebook *Notebook, properties Properties) {
	t.Helper()
	err := notebook.write(t.Context(), Owner(), owner, func(s *session) error {
		current, err := s.loadSchemaNote()
		if err != nil {
			return err
		}
		next := current.state()
		next.Properties = properties
		_, err = s.replace(current, next, nil)
		return err
	})
	must(t, 0, err)
}

func TestHistoryOfTheSchema(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "")
	before, _ := readSchemaOf(t, notebook)
	changeSchema(t, notebook, func(schema *Schema) { schema.Types["podcast"] = TypeRule{Kind: KindSource, Requires: []string{"url"}} })
	now, revisionID := readSchemaOf(t, notebook)
	list, err := notebook.SchemaRevisions(t.Context(), Owner(), Page{Limit: 1})
	if must(t, list, err); list.Total != 2 || len(list.Revisions) != 1 || list.Revisions[0].ID != revisionID || list.Revisions[0].ParentID != startSchemaRevision || list.Revisions[0].NoteID != SchemaID {
		t.Errorf("the history is %+v", list)
	}
	for id, want := range map[string]Schema{startSchemaRevision: before, revisionID: now} {
		revision, schema, err := notebook.SchemaRevision(t.Context(), Owner(), id)
		if must(t, revision, err); revision.ID != id || !reflect.DeepEqual(schema, want) {
			t.Errorf("revision %s is %+v with %+v", id, revision, schema)
		}
	}
	for _, id := range []string{note.RevisionID, "", "x\x00"} {
		_, _, err := notebook.SchemaRevision(t.Context(), Owner(), id)
		requireError(t, "a revision of something else", err, ErrNotFound)
	}
}

// What a kind requires is told to agents, so it must be what a save asks for.
func TestRequiredOfKind(t *testing.T) {
	notebook := newNotebook(t)
	for _, kind := range []string{KindSource, KindLiterature, KindNote, KindEntity, KindInbox} {
		missing := []string{}
		_, err := notebook.Create(t.Context(), Owner(), Content{Title: kind, Kind: kind}, false)
		var broken *BrokenRulesError
		if errors.As(err, &broken) {
			for _, problem := range broken.Problems {
				missing = append(missing, problem.Property)
			}
		}
		if !slices.Equal(missing, RequiredOfKind(kind)) {
			t.Errorf("%s needs %v, and RequiredOfKind says %v", kind, missing, RequiredOfKind(kind))
		}
	}
}

// Two devices can remove and use the same thing. What that leaves must stop neither the notes nor the next change of the schema.
func TestSchemaWithGaps(t *testing.T) {
	notebook := newNotebook(t)
	without, err := schemaNoteOf(t, notebook).Properties.With(nil, []string{"property authors", "type journal", "type person"})
	replaceSchema(t, notebook, must(t, without, err))
	_, err = notebook.Create(t.Context(), Owner(), Content{Title: "Cosmos", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book"}`)}, false)
	requireReasons(t, "a property without a form is still required", err, "authors missing")
	createAs(t, notebook, Owner(), Content{Title: "Cosmos", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book","authors":5}`)}, false)
	_, _, err = notebook.Today(t.Context(), Owner(), hiddenDay)
	requireError(t, "today", err, ErrNoTodayType)
	if schema := changeSchema(t, notebook, func(s *Schema) { s.Types["trip"] = TypeRule{Kind: KindNote} }); schema.Today != "" {
		t.Errorf("today is still %q", schema.Today)
	}
}

func TestSchemaIsShownNowhereElse(t *testing.T) {
	notebook := newNotebook(t)
	createNote(t, notebook, "Links", "[[Schema]] printed")
	for _, viewer := range []Viewer{Owner(), Agent("robot", WriteAccess)} {
		_, err := notebook.Get(t.Context(), viewer, SchemaID)
		requireError(t, "read", err, ErrNotFound)
		_, revisionID, err := notebook.Schema(t.Context(), viewer)
		must(t, 0, err)
		_, err = notebook.Edit(t.Context(), viewer, SchemaID, revisionID, Change{Body: pointer("x")})
		requireError(t, "edit", err, ErrNotFound)
		_, err = notebook.Append(t.Context(), viewer, SchemaID, "x")
		requireError(t, "append", err, ErrNotFound)
		_, err = notebook.Delete(t.Context(), viewer, SchemaID, revisionID)
		requireError(t, "delete", err, ErrNotFound)
		_, err = notebook.Revisions(t.Context(), viewer, SchemaID, Page{})
		requireError(t, "history", err, ErrNotFound)
		_, err = notebook.Revision(t.Context(), viewer, revisionID)
		requireError(t, "revision", err, ErrNotFound)
		_, err = notebook.Graph(t.Context(), viewer, SchemaID, 1, BothDirections)
		requireError(t, "graph", err, ErrNotFound)
		_, err = notebook.Resolve(t.Context(), viewer, "schema")
		requireError(t, "title", err, ErrNotFound)
		if got := search(t, notebook, viewer, "printed"); !slices.Equal(got, []string{"Links"}) {
			t.Errorf("a search finds %q", got)
		}
		listed, err := notebook.List(t.Context(), viewer, Filter{}, Page{})
		kinds, kindsErr := notebook.Kinds(t.Context(), viewer, WholeList)
		unresolved, linksErr := notebook.UnresolvedLinks(t.Context(), viewer, WholeList)
		if must(t, listed, err).Total != 1 || !slices.Equal(must(t, kinds, kindsErr).Items, []KindCount{{KindInbox, 1}}) || must(t, unresolved, linksErr).Total != 1 {
			t.Errorf("%d notes, %+v, %+v", listed.Total, kinds, unresolved)
		}
	}
	_, revisionID := readSchemaOf(t, notebook)
	_, err := notebook.Edit(t.Context(), Owner(), SchemaID, revisionID, Change{Hidden: pointer(true)})
	requireError(t, "hide", err, ErrNotFound)
	requireError(t, "purge", notebook.Purge(t.Context(), Owner(), SchemaID, revisionID), ErrNotFound)
	createNote(t, notebook, "Schema", "The title is free.")

	executeSQL(t, notebook, removeSchema)
	problems, err := notebook.Check(t.Context(), Owner())
	if must(t, problems, err); len(problems) != 1 || problems[0].NoteID != SchemaID {
		t.Errorf("without the schema: %+v", problems)
	}
}

// Both sides change the schema before they ever met. The common start makes that an ordinary merge.
func TestSchemaMergesByEntry(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, b := w.devices[0], w.devices[1]
	changeSchema(t, a.Notebook, func(s *Schema) {
		s.Types["podcast"] = TypeRule{Kind: KindSource, Requires: []string{"url"}}
		delete(s.Properties, "rating")
	})
	changeSchema(t, b.Notebook, func(s *Schema) {
		s.Types["trip"] = TypeRule{Kind: KindNote}
		s.Types["book"] = TypeRule{Kind: KindSource, Requires: []string{"authors", "date"}}
		s.Today = "idea"
	})
	w.settle()
	for _, place := range w.places() {
		schema, _ := readSchemaOf(t, place.Notebook)
		_, hasRating := schema.Properties["rating"]
		if schema.Types["podcast"].Kind != KindSource || schema.Types["trip"].Kind != KindNote || len(schema.Types["book"].Requires) != 2 || schema.Today != "idea" || hasRating {
			t.Errorf("%s has %+v", place.name, schema)
		}
		conflicts, err := place.OpenConflicts(t.Context(), Owner(), SchemaID, Page{})
		if must(t, conflicts, err).Total != 0 {
			t.Errorf("%s has a conflict", place.name)
		}
	}

	// One entry changed twice: the version of the server stays, and the other one is not lost.
	changeSchema(t, a.Notebook, func(s *Schema) { s.Types["trip"] = TypeRule{Kind: KindNote, MeantFor: "From A"} })
	changeSchema(t, b.Notebook, func(s *Schema) { s.Types["trip"] = TypeRule{Kind: KindNote, MeantFor: "From B"} })
	w.settle()
	for _, place := range w.places() {
		schema, _ := readSchemaOf(t, place.Notebook)
		separate := requireOneConflict(t, place, SchemaID)
		if schema.Types["trip"].MeantFor != "From A" || readSchema(separate.Properties).Types["trip"].MeantFor != "From B" {
			t.Errorf("%s has %q, and the conflict note %s", place.name, schema.Types["trip"].MeantFor, separate.Properties)
		}
	}

	// The schema cannot be read by its id, so it is not named as the note of the conflict.
	separate := requireOneConflict(t, a, SchemaID)
	for _, id := range []string{"", SchemaID, separate.ID} {
		conflicts, err := a.OpenConflicts(t.Context(), Owner(), id, Page{})
		if must(t, conflicts, err); conflicts.Total != 1 || conflicts.Items[0].Conflict.ID != separate.ID || conflicts.Items[0].First != nil {
			t.Errorf("the conflicts of %q are %+v", id, conflicts)
		}
	}
	deleteNote(t, a.Notebook, separate.ID)
	w.settle()

	// A change of it waits like one of a note, or the owner could disconnect and lose it.
	changeSchema(t, a.Notebook, func(s *Schema) { s.Today = "draft" })
	createNote(t, a.Notebook, "Tree", "An oak.")
	requireWaiting(t, a.Notebook, 2, 2)
}

func requireWaiting(t *testing.T, notebook *Notebook, counted, sent int) {
	t.Helper()
	waiting, err := notebook.Unsynced(t.Context(), Owner(), 1)
	unsent, unsentErr := notebook.Unsent(t.Context(), Owner(), false, 0, MaxPageSize)
	if must(t, waiting, err).NotesToSend != counted || len(must(t, unsent, unsentErr)) != sent {
		t.Errorf("%d notes wait, want %d, and a round sends %d, want %d", waiting.NotesToSend, counted, len(unsent), sent)
	}
}

// The owner knows nothing of the schema that every database starts with.
func TestTheStartSchemaDoesNotWait(t *testing.T) {
	notebook := newNotebook(t)
	requireWaiting(t, notebook, 0, 1)
	changeSchema(t, notebook, func(s *Schema) { s.Types["trip"] = TypeRule{Kind: KindNote} })
	requireWaiting(t, notebook, 1, 1)
}

func TestSchemaFromOutsideMustStayASchema(t *testing.T) {
	w := newSyncWorld(t, 1)
	_, revisionID := readSchemaOf(t, w.server.Notebook)
	for name, change := range map[string]func(*SharedRevision){
		"hidden": func(r *SharedRevision) { r.Hidden = true }, "deleted": func(r *SharedRevision) { r.Deleted = true },
		"another kind": func(r *SharedRevision) { r.Content.Kind = KindNote },
	} {
		made := SharedRevision{ID: hostileID, NoteID: SchemaID, ParentID: revisionID, Created: w.time, NoteCreated: time.UnixMilli(1798761600000), Author: "owner",
			Content: Content{Title: "Schema", Kind: kindSchema}}
		if _, err := rehashed(made).check(); err != nil {
			t.Fatal(err)
		}
		change(&made)
		_, err := rehashed(made).check()
		requireError(t, name, err, ErrBadRevision)
	}
}

func TestToday(t *testing.T) {
	notebook := newNotebook(t)
	note, isNew, err := notebook.Today(t.Context(), Agent("robot", AppendAccess), hiddenDay)
	if must(t, note, err); !isNew || note.Title != "2027-01-02" || note.Kind != KindNote || note.Properties != propertiesOf(t, `{"date":"2027-01-02","type":"journal"}`) {
		t.Errorf("got %+v, new: %v", note, isNew)
	}
	again, isNew, err := notebook.Today(t.Context(), Owner(), hiddenDay)
	if must(t, again, err); isNew || again.RevisionID != note.RevisionID {
		t.Errorf("the second time: %+v, new: %v", again, isNew)
	}
	next := hiddenDay.AddDate(0, 0, 1)
	changeSchema(t, notebook, func(s *Schema) {
		s.Types["day"] = TypeRule{Kind: KindNote, Requires: []string{"date"}}
		s.Today = "day"
	})
	other, _, err := notebook.Today(t.Context(), Owner(), next)
	if typeName, _ := must(t, other, err).Properties.text("type"); typeName != "day" {
		t.Errorf("got %+v", other)
	}
	deleteNote(t, notebook, other.ID)
	if schema := changeSchema(t, notebook, func(s *Schema) { delete(s.Types, "day") }); schema.Today != "" {
		t.Errorf("today is still %q", schema.Today)
	}
	_, _, err = notebook.Today(t.Context(), Owner(), next)
	requireError(t, "without a type", err, ErrNoTodayType)
	if found, _, err := notebook.Today(t.Context(), Owner(), hiddenDay); must(t, found, err).ID != note.ID {
		t.Errorf("a note that is there needs no type: got %+v", found)
	}
	requireHealthy(t, notebook)
}

// Everybody waits while the schema is saved.
func TestSavingASchemaIsQuick(t *testing.T) {
	const count, most = 5000, 500 * time.Millisecond
	notebook := newNotebook(t)
	executeSQL(t, notebook, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?)
		INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, title, title_key, kind, aliases, properties, body)
		SELECT 'n' || x, (SELECT revision_id FROM notes), 0, 1, 1, 't' || x, 't' || x, 'entity', '[]', '{"type":"person"}', printf('%5000s', '') FROM c`, count)
	started := time.Now()
	changeSchema(t, notebook, func(s *Schema) { delete(s.Types, "thing") })
	elapsed := time.Since(started)
	t.Logf("%v", elapsed)
	if elapsed > most {
		t.Error(fmt.Sprintf("it took %v with %d notes, want at most %v", elapsed, count, most))
	}
}
