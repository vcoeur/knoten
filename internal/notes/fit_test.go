package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// newLibrary has one note of each sort to link to.
func newLibrary(t *testing.T) *Notebook {
	t.Helper()
	notebook := newNotebook(t)
	for _, note := range []struct{ title, kind, properties string }{
		{"Kim", KindEntity, `{"type":"person"}`}, {"Acme", KindEntity, `{"type":"organization"}`}, {"Trees", KindEntity, `{"type":"topic"}`},
		{"Cosmos", KindSource, `{"type":"book","authors":"[[Kim]]"}`}, {"Thought", KindNote, `{"type":"idea"}`}, {"Unsorted", KindInbox, `{"type":"person"}`},
	} {
		createAs(t, notebook, Owner(), Content{Title: note.title, Kind: note.kind, Properties: propertiesOf(t, note.properties)}, false)
	}
	return notebook
}

var aFile = "attachment:" + strings.Repeat("a", 64)

// The table of the rules: what a new note has, and what is wrong with it.
func TestRulesForNewNotes(t *testing.T) {
	notebook := newLibrary(t)
	changeSchema(t, notebook, func(s *Schema) { s.Properties["related"] = PropertyRule{Form: FormLink, Several: true} })
	for number, test := range []struct {
		kind, properties string
		want             []string
	}{
		{"", `{}`, nil},
		{KindInbox, `{"type":"nothing","date":[1],"source":"x"}`, nil}, // The inbox has no rules.
		{"topic", `{}`, []string{"kind unknown_kind topic"}},
		{kindSchema, `{}`, []string{"kind unknown_kind schema"}},
		{"permanent", `{"date":"May"}`, []string{"kind unknown_kind permanent", "date not_a_date May"}},

		{KindNote, `{"type":"idea"}`, nil},
		{KindNote, `{}`, []string{"type missing"}},
		{KindNote, `{"type":" "}`, []string{"type missing"}},
		{KindNote, `{"type":null}`, []string{"type missing"}},
		{KindNote, `{"type":["idea"]}`, []string{"type several_values"}},
		{KindNote, `{"type":5}`, []string{"type not_a_text 5"}},
		{KindNote, `{"type":"poem"}`, []string{"type unknown_type poem"}},
		{KindNote, `{"type":"Idea"}`, []string{"type unknown_type Idea"}},
		{KindNote, `{"type":"book"}`, []string{"type type_of_other_kind book"}},
		{KindNote, `{"type":"journal"}`, []string{"date missing"}},
		{KindNote, `{"type":"idea","anything":{"a":[1]}}`, nil},

		{KindSource, `{"type":"book","authors":"[[Kim]]"}`, nil},
		{KindSource, `{"type":"book","authors":["[[Kim]]","[[kim|Kim S.]]","[[Acme#Team]]"]}`, nil},
		{KindSource, `{"type":"book","authors":["[[Nobody yet]]"]}`, nil},
		{KindSource, `{"type":"book"}`, []string{"authors missing"}},
		{KindSource, `{"type":"book","authors":[]}`, []string{"authors missing"}},
		{KindSource, `{"type":"book","authors":["",null]}`, []string{"authors missing"}},
		{KindSource, `{"type":"book","authors":"Kim"}`, []string{"authors not_a_link Kim"}},
		{KindSource, `{"type":"book","authors":"by [[Kim]]"}`, []string{"authors not_a_link by [[Kim]]"}},
		{KindSource, `{"type":"book","authors":["[[Kim]] [[Acme]]"]}`, []string{"authors not_a_link [[Kim]] [[Acme]]"}},
		{KindSource, `{"type":"book","authors":["[[Kim]]","[[Trees]]","[[Cosmos]]","[[Unsorted]]"]}`,
			[]string{"authors wrong_type [[Trees]]", "authors wrong_kind [[Cosmos]]", "authors wrong_kind [[Unsorted]]"}},
		{KindSource, `{"type":"web","url":"https://example.org/a?b"}`, nil},
		{KindSource, `{"type":"web","url":"example.org"}`, []string{"url not_a_url example.org"}},
		{KindSource, `{"type":"web","url":"https://"}`, []string{"url not_a_url https://"}},
		{KindSource, `{"type":"web","url":"ftp://example.org"}`, []string{"url not_a_url ftp://example.org"}},
		{KindSource, `{"type":"document","files":"` + aFile + `"}`, nil},
		{KindSource, `{"type":"document","files":["` + aFile + `","a.pdf"]}`, []string{"files not_a_file a.pdf"}},

		{KindLiterature, `{"source":"[[Cosmos]]"}`, nil},
		{KindLiterature, `{"source":"[[cosmos#Page 3|it]]","location":"3"}`, nil},
		{KindLiterature, `{}`, []string{"source missing"}},
		{KindLiterature, `{"source":["[[Cosmos]]"]}`, []string{"source several_values"}},
		{KindLiterature, `{"source":"[[Nothing]]"}`, []string{"source source_not_found [[Nothing]]"}},
		{KindLiterature, `{"source":"[[Thought]]"}`, []string{"source wrong_kind [[Thought]]"}},
		{KindLiterature, `{"source":"[[Rule 39]]"}`, []string{"source wrong_kind [[Rule 39]]"}}, // Itself.
		{KindLiterature, `{"source":"[[Cosmos]]","type":"book"}`, []string{"type type_of_other_kind book"}},
		{KindNote, `{"type":"idea","source":"[[Nothing]]"}`, nil},
		{KindNote, `{"type":"idea","source":"[[Kim]]"}`, []string{"source wrong_kind [[Kim]]"}},

		{KindEntity, `{"type":"thing","rating":4.5,"related":["[[Unsorted]]","[[Kim]]"]}`, nil},
		{KindEntity, `{"type":"thing","rating":"4"}`, []string{"rating not_a_number 4"}},
		{KindEntity, `{"type":"thing","rating":true}`, []string{"rating not_a_number true"}},
		{KindEntity, `{"type":"thing","date":"2023"}`, nil},
		{KindEntity, `{"type":"thing","date":"2023-05"}`, nil},
		{KindEntity, `{"type":"thing","date":"2024-02-29"}`, nil},
		{KindEntity, `{"type":"thing","date":"2023-02-29"}`, []string{"date not_a_date 2023-02-29"}},
		{KindEntity, `{"type":"thing","date":"2023-13"}`, []string{"date not_a_date 2023-13"}},
		{KindEntity, `{"type":"thing","date":2023}`, []string{"date not_a_date 2023"}},
	} {
		_, err := notebook.Create(t.Context(), Owner(), Content{Title: fmt.Sprint("Rule ", number+1), Kind: test.kind, Properties: propertiesOf(t, test.properties)}, false)
		if got := reasonsOf(err); !slices.Equal(got, test.want) || len(test.want) == 0 && err != nil {
			t.Errorf("rule %d, %s with %s: got %q (%v), want %q", number+1, test.kind, test.properties, got, err, test.want)
		}
		if len(test.want) > 0 {
			requireError(t, test.properties, err, ErrBreaksRules)
		}
	}
	requireHealthy(t, notebook)
}

// A link that may lead anywhere needs no query, and a note can have very many of them.
func TestALinkWithoutADestinationIsNotLookedUp(t *testing.T) {
	schema := Schema{Types: map[string]TypeRule{"idea": {Kind: KindNote}}, Properties: map[string]PropertyRule{"related": {Form: FormLink}}}
	find := func(key string) (linkedNote, bool, error) {
		t.Errorf("%q was looked up", key)
		return linkedNote{}, false, nil
	}
	problems, err := judge{schema, find}.problems(t.Context(), Content{Kind: KindNote, Properties: propertiesOf(t, `{"type":"idea","related":"[[Kim]]"}`)})
	if must(t, problems, err); len(problems) > 0 {
		t.Errorf("got %v", problems)
	}
}

// importOld adds a note as an earlier version left it.
func importOld(t *testing.T, notebook *Notebook, number int, content Content) Note {
	t.Helper()
	note, err := notebook.Import(t.Context(), Owner(), Imported{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", number), Created: time.UnixMilli(1),
		Updated: time.UnixMilli(2), Content: content})
	return must(t, note, err)
}

// An old note can be changed, but not made worse.
func TestOldNotesStayEditable(t *testing.T) {
	notebook := newLibrary(t)
	old := importOld(t, notebook, 1, Content{Title: "Old", Kind: "permanent", Body: "text", Properties: propertiesOf(t, `{"date":"May","authors":"Kim"}`)})
	edit(t, notebook, old.ID, Change{Body: pointer("more"), Title: pointer("Older")})
	edit(t, notebook, old.ID, Change{Properties: pointer(propertiesOf(t, `{"date":"May","authors":"Kim","color":"red"}`))})
	refuse := func(action string, change Change, want ...string) {
		t.Helper()
		current, err := notebook.Get(t.Context(), Owner(), old.ID)
		must(t, current, err)
		_, err = notebook.Edit(t.Context(), Owner(), old.ID, current.RevisionID, change)
		requireReasons(t, action, err, want...)
	}
	refuse("another unknown kind", Change{Kind: pointer("fleeting")}, "kind unknown_kind fleeting")
	refuse("the kind of the schema", Change{Kind: pointer(kindSchema)}, "kind unknown_kind schema")
	refuse("a known kind without its type", Change{Kind: pointer(KindNote)}, "type missing")
	refuse("another wrong date", Change{Properties: pointer(propertiesOf(t, `{"date":"June"}`))}, "date not_a_date June")
	edit(t, notebook, old.ID, Change{Kind: pointer(KindNote), Properties: pointer(propertiesOf(t, `{"date":"May","type":"idea"}`))})
	refuse("no type any more", Change{Properties: pointer(propertiesOf(t, `{"date":"May"}`))}, "type missing")

	// Going back would bring the old kind again.
	current, err := notebook.Get(t.Context(), Owner(), old.ID)
	_, err = notebook.Revert(t.Context(), Owner(), old.ID, must(t, current, err).RevisionID, old.RevisionID)
	requireReasons(t, "an old revision", err, "kind unknown_kind permanent", "authors not_a_link Kim")

	deleteNote(t, notebook, old.ID)
	trashed, err := notebook.Get(t.Context(), Owner(), old.ID)
	restored, restoreErr := notebook.Restore(t.Context(), Owner(), old.ID, must(t, trashed, err).RevisionID, "")
	must(t, restored, restoreErr)
	_, err = notebook.Import(t.Context(), Owner(), Imported{ID: "00000000-0000-4000-8000-000000000009", Created: time.UnixMilli(1), Updated: time.UnixMilli(1),
		Content: Content{Title: "Another schema", Kind: kindSchema}})
	requireError(t, "importing the kind of the schema", err, ErrBadKind)
	requireHealthy(t, notebook)
}

// A message shows only the start of a long value, and the rest counts too.
func TestTwoLongWrongValuesAreNotTheSame(t *testing.T) {
	notebook := newLibrary(t)
	long := strings.Repeat("x", 3*MaxNameSize)
	old := importOld(t, notebook, 1, Content{Title: "Old", Kind: KindNote, Properties: propertiesOf(t, `{"type":"idea","date":"`+long+`"}`)})
	_, err := notebook.Edit(t.Context(), Owner(), old.ID, old.RevisionID, Change{Properties: pointer(propertiesOf(t, `{"type":"idea","date":"`+long+`y"}`))})
	requireReasons(t, "another long date", err, "date not_a_date "+Shorten(long))
	edit(t, notebook, old.ID, Change{Properties: pointer(propertiesOf(t, `{"type":"idea","date":"`+long+`","mood":"good"}`))})
}

func TestMessagesOfProblems(t *testing.T) {
	notebook := newLibrary(t)
	importOld(t, notebook, 1, Content{Title: "Untyped", Kind: KindEntity})
	changeSchema(t, notebook, func(s *Schema) {
		s.Properties["place"] = PropertyRule{Form: FormLink, To: &Destination{Kind: KindEntity}}
	})
	for properties, want := range map[string]string{
		`{"date":2023}`:             `date, "2023": a date must be a text, and this value is not: in a file, write it in quotes, such as "2023"`,
		`{"date":"May"}`:            `date, "May": this is not a date: write one such as 2023, 2023-05 or 2023-05-14`,
		`{"authors":"[[Cosmos]]"}`:  `authors, "[[Cosmos]]": it leads to a note of the kind "source", and the schema allows only the kind "entity" with the type "person" or "organization"`,
		`{"authors":"[[Trees]]"}`:   `authors, "[[Trees]]": it leads to a note of the type "topic", and the schema allows only the kind "entity" with the type "person" or "organization"`,
		`{"authors":"[[Untyped]]"}`: `authors, "[[Untyped]]": it leads to a note without a type, and the schema allows only the kind "entity" with the type "person" or "organization"`,
		`{"place":"[[Unsorted]]"}`:  `place, "[[Unsorted]]": it leads to a note of the kind "inbox", and the schema allows only the kind "entity"`,
	} {
		typed, err := propertiesOf(t, properties).With(map[string]json.RawMessage{propertyType: jsonText("topic")}, nil)
		_, err = notebook.Create(t.Context(), Owner(), Content{Title: "New", Kind: KindEntity, Properties: must(t, typed, err)}, false)
		if got := fmt.Sprint(err); got != ErrBreaksRules.Error()+": "+want {
			t.Errorf("%s: got %s", properties, got)
		}
	}
}

// Where a link leads is judged as it will be after the save.
func TestLinksToItself(t *testing.T) {
	notebook := newLibrary(t)
	kim := createAs(t, notebook, Owner(), Content{Title: "Kim Lee", Aliases: []string{"K. L."}, Kind: KindEntity, Properties: propertiesOf(t, `{"type":"person","authors":"[[K. L.]]"}`)}, false)
	_, err := notebook.Edit(t.Context(), Owner(), kim.ID, kim.RevisionID, Change{Properties: pointer(propertiesOf(t, `{"type":"topic","authors":["[[K. L.]]","[[Kim Lee]]"]}`))})
	requireReasons(t, "another type for a note that links to itself by an alias", err, "authors wrong_type [[K. L.]]", "authors wrong_type [[Kim Lee]]")
	_, err = notebook.Edit(t.Context(), Owner(), kim.ID, kim.RevisionID, Change{Kind: pointer(KindSource), Properties: pointer(propertiesOf(t, `{"type":"book","authors":["[[K. L.]]","[[Kim]]"]}`))})
	requireReasons(t, "another kind for a note that links to itself by an alias", err, "authors wrong_kind [[K. L.]]")

	// Another note with the same title keeps its links, and one with the title as an alias loses them.
	_, err = notebook.Create(t.Context(), Owner(), Content{Title: "Cosmos", Kind: KindLiterature, Properties: propertiesOf(t, `{"source":"[[Cosmos]]"}`)}, false)
	requireError(t, "the title of its source", err, ErrTitleTaken)
	edit(t, notebook, noteTitled(t, notebook, "Cosmos").ID, Change{Aliases: &[]string{"The book"}})
	_, err = notebook.Create(t.Context(), Owner(), Content{Title: "The book", Kind: KindLiterature, Properties: propertiesOf(t, `{"source":"[[The book]]"}`)}, false)
	requireReasons(t, "the title is an alias of its source", err, "source wrong_kind [[The book]]")

	said := createAs(t, notebook, Owner(), Content{Title: "Said", Kind: KindLiterature, Properties: propertiesOf(t, `{"source":"[[Cosmos]]"}`)}, false)
	executeSQL(t, notebook, `UPDATE notes SET title = 'Cosmos', title_key = 'cosmos' WHERE id = ?`, said.ID) // Sync can bring two notes with one title.
	_, err = notebook.Edit(t.Context(), Owner(), said.ID, said.RevisionID, Change{Properties: pointer(propertiesOf(t, `{"source":"[[Cosmos]]","location":"3"}`))})
	must(t, 0, err)
}

// A new rule changes no note, and stops no other change of those that break it.
func TestANewRuleLocksNoNote(t *testing.T) {
	notebook := newLibrary(t)
	found, err := notebook.Resolve(t.Context(), Owner(), "Cosmos")
	must(t, found, err)
	changeSchema(t, notebook, func(s *Schema) {
		s.Types["book"] = TypeRule{Kind: KindSource, Requires: []string{"authors", "date"}}
		s.Properties["authors"] = PropertyRule{Form: FormText}
	})
	edit(t, notebook, found.ID, Change{Properties: pointer(propertiesOf(t, `{"type":"book","authors":"[[Kim]]","doi":"1"}`))})
	_, err = notebook.Create(t.Context(), Owner(), Content{Title: "New", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book","authors":"Kim"}`)}, false)
	requireReasons(t, "a new note", err, "date missing")
}

func TestSourcesOfLiterature(t *testing.T) {
	notebook := newLibrary(t)
	agent := Agent("robot", WriteAccess)
	source := createAs(t, notebook, Owner(), Content{Title: "Paper", Aliases: []string{"The paper"}, Kind: KindSource, Properties: propertiesOf(t, `{"type":"web","url":"https://example.org"}`)}, false)
	createAs(t, notebook, Owner(), Content{Title: "About it", Kind: KindNote, Body: "[[Paper]]", Properties: propertiesOf(t, `{"type":"idea"}`)}, false)
	createAs(t, notebook, Owner(), Content{Title: "Of another", Kind: KindLiterature, Body: "[[Paper]]", Properties: propertiesOf(t, `{"source":"[[Cosmos]]"}`)}, false)
	remove := func(viewer Viewer) error {
		current, err := notebook.Get(t.Context(), viewer, source.ID)
		must(t, current, err)
		_, err = notebook.Delete(t.Context(), viewer, source.ID, current.RevisionID)
		return err
	}
	sortAgain := func(viewer Viewer) error {
		current, err := notebook.Get(t.Context(), viewer, source.ID)
		must(t, current, err)
		_, err = notebook.Edit(t.Context(), viewer, source.ID, current.RevisionID, Change{Kind: pointer(KindEntity), Properties: &aTopic})
		return err
	}
	said := createAs(t, notebook, Owner(), Content{Title: "It says", Kind: KindLiterature, Properties: propertiesOf(t, `{"source":"[[the PAPER]]"}`)}, false)
	for _, viewer := range []Viewer{Owner(), agent} {
		requireReasons(t, "deleting a source", remove(viewer), "source has_literature It says")
		requireReasons(t, "another kind for a source", sortAgain(viewer), "source has_literature It says")
	}
	// Its title and its type are free, because the old title stays an alias.
	edit(t, notebook, source.ID, Change{Title: pointer("Article"), Properties: pointer(propertiesOf(t, `{"type":"media","url":"https://example.org"}`))})
	requireReasons(t, "deleting a source with a new title", remove(Owner()), "source has_literature It says")

	edit(t, notebook, said.ID, Change{Hidden: pointer(true)})
	requireReasons(t, "the owner sees the hidden one", remove(Owner()), "source has_literature It says")
	must(t, 0, sortAgain(agent))
	edit(t, notebook, source.ID, Change{Kind: pointer(KindSource), Properties: &source.Properties})
	must(t, 0, remove(agent))
	edit(t, notebook, said.ID, Change{Body: pointer("still editable")})

	another := createAs(t, notebook, Owner(), Content{Title: "Free", Kind: KindSource, Properties: source.Properties}, false)
	deleteNote(t, notebook, another.ID)
	requireHealthy(t, notebook)
}

// Old notes travel by sync as they are, and so does what one device made with a type that another one has removed.
func TestSyncTakesWhatBreaksTheRules(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, b := w.devices[0], w.devices[1]
	old := importOld(t, a.Notebook, 1, Content{Title: "Old", Kind: "permanent", Properties: propertiesOf(t, `{"date":"May"}`)})
	changeSchema(t, a.Notebook, func(s *Schema) { delete(s.Types, "thing") })
	thing := createAs(t, b.Notebook, Owner(), Content{Title: "Lamp", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"thing"}`)}, false)
	w.settle()
	for _, place := range w.places() {
		if got := getNote(t, place, old.ID); got.Kind != "permanent" {
			t.Errorf("%s has %+v", place.name, got)
		}
		edit(t, place.Notebook, thing.ID, Change{Body: pointer("still editable")})
		w.settle()
	}
}

// insertLiterature adds live notes t1, t2 and so on with their property values, without a history.
func insertLiterature(t *testing.T, notebook *Notebook, count int, properties string) {
	t.Helper()
	executeSQL(t, notebook, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?1)
		INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, title, title_key, kind, aliases, properties, body)
		SELECT 'n' || x, (SELECT revision_id FROM notes LIMIT 1), 0, 1, 1, 't' || x, 't' || x, 'literature', '[]', ?2, '' FROM c`, count, properties)
	for _, value := range propertiesOf(t, properties).values() {
		executeSQL(t, notebook, `INSERT INTO note_properties SELECT number, ?, ?, ?, ? FROM notes WHERE id LIKE 'n%'`, value.name, value.position, value.key, value.isLink)
	}
}

// The answer is the same in every copy of the notes, in whatever order they are stored.
func TestTheFirstLiteratureNoteIsNamed(t *testing.T) {
	notebook := newNotebook(t)
	createAs(t, notebook, Owner(), Content{Title: "Target", Kind: KindSource, Properties: propertiesOf(t, `{"type":"web","url":"https://example.org"}`)}, false)
	insertLiterature(t, notebook, 4, `{"source":"[[Target]]"}`)
	executeSQL(t, notebook, `UPDATE notes SET title_key = 'a' WHERE id = 'n3'`)
	executeSQL(t, notebook, `UPDATE note_properties SET value_key = 'elsewhere' WHERE note = (SELECT number FROM notes WHERE id = 'n3')`)
	executeSQL(t, notebook, `UPDATE notes SET title = 'T', title_key = 't' WHERE id = 'n1'`)
	executeSQL(t, notebook, `UPDATE notes SET title = 't', title_key = 't' WHERE id = 'n2'`)
	for turn, want := range []string{"T", "t", "S"} {
		switch turn {
		case 1:
			executeSQL(t, notebook, `UPDATE notes SET id = 'n9' WHERE id = 'n1'`)
		case 2: // The first title has the last id.
			executeSQL(t, notebook, `UPDATE notes SET id = 'n99', title = 'S', title_key = 's' WHERE id = 'n4'`)
		}
		target := noteTitled(t, notebook, "Target")
		_, err := notebook.Delete(t.Context(), Owner(), target.ID, target.RevisionID)
		requireReasons(t, "deleting the source", err, "source has_literature "+want)
	}
}

// Only a link is a source, and those of other properties never are. Nothing else in a note can keep its source from being found.
func TestWhatCountsAsASource(t *testing.T) {
	many, longAlias := `["`+strings.Repeat(`x","`, MaxPropertyValues)+`"]`, strings.Repeat("t", MaxNameSize-2)
	for properties, isSource := range map[string]bool{
		`{"source":"[[Target]]"}`:                         true,
		`{"source":" [[TARGET#Page 3|it]] "}`:             true,
		`{"a":` + many + `,"source":"[[Target]]"}`:        true,
		`{"type":` + many + `,"source":"[[Target]]"}`:     true,
		`{"source":"see [[Target]]"}`:                     false,
		`{"source":{"a":["[[Target]]"]}}`:                 false,
		`{"other":{"source":"[[Target]]"}}`:               false,
		`{"other":"[[Target]]","source":"[[Elsewhere]]"}`: false,
		`{"other":"[[Target]]","source":5e10384}`:         false,
		// Longer than a name can be, as written.
		`{"source":"[[Target|` + strings.Repeat("x", MaxNameSize) + `]]"}`: true,
		`{"source":"[[Target#` + strings.Repeat("x", MaxNameSize) + `]]"}`: true,
		`{"source":"[[Target]]` + strings.Repeat(" ", MaxNameSize) + `"}`:  true,
		`{"source":"[[` + longAlias + `]]"}`:                               true,
	} {
		notebook := newNotebook(t)
		target := createAs(t, notebook, Owner(), Content{Title: "Target", Aliases: []string{longAlias}, Kind: KindSource, Properties: propertiesOf(t, `{"type":"web","url":"https://example.org"}`)}, false)
		insertLiterature(t, notebook, 1, propertiesOf(t, properties).String())
		_, err := notebook.Delete(t.Context(), Owner(), target.ID, target.RevisionID)
		if errors.Is(err, ErrBreaksRules) != isSource || !isSource && err != nil {
			t.Errorf("%s: got %v", properties, err)
		}
	}
}

// Together, these notes are larger than the memory of a connection, and reading them would take longer than a check may.
func TestASourceOfManyLargeNotes(t *testing.T) {
	notebook := openNotebook(t, filepath.Join(t.TempDir(), "notes.db"), store.Key{}, store.Create)
	target := createAs(t, notebook, Owner(), Content{Title: "Target", Kind: KindSource, Properties: propertiesOf(t, `{"type":"web","url":"https://example.org"}`)}, false)
	insertLiterature(t, notebook, 200, `{"source":"[[Target]]"}`)
	executeSQL(t, notebook, `UPDATE notes SET properties = json_set(properties, '$.text', printf('%1300000s', '')) WHERE id LIKE 'n%'`)
	_, err := notebook.Delete(t.Context(), Owner(), target.ID, target.RevisionID)
	requireReasons(t, "deleting the source", err, "source has_literature t1")
}

// limitsOf counts how often a limit is set for what runs under this context. It relies on context.WithTimeout asking once for the limit
// around it, which Go does not promise. If another version of Go makes the test below fail, only the way to count is wrong.
type limitsOf struct {
	context.Context
	count *int
}

func (l limitsOf) Deadline() (time.Time, bool) {
	*l.count++
	return l.Context.Deadline()
}

// Everybody waits while the checks run, so a change that needs two of them gets no second limit.
func TestAllChecksOfASaveHaveOneLimit(t *testing.T) {
	notebook := newLibrary(t)
	cosmos := noteTitled(t, notebook, "Cosmos")
	err := notebook.write(t.Context(), Owner(), owner, func(s *session) error {
		count, next := 0, cosmos.state()
		next.Kind, next.Properties = KindEntity, aTopic
		s.ctx = limitsOf{s.ctx, &count}
		err := s.requireRules(cosmos.ID, next, cosmos.state())
		if count != 1 {
			t.Errorf("%d limits", count)
		}
		return err
	})
	must(t, 0, err)
}

func TestMisfitImports(t *testing.T) {
	notebook := newLibrary(t)
	here := importOld(t, notebook, 99_999, Content{Title: "Here", Kind: "permanent"})
	planned := []Imported{}
	add := func(title, kind, properties string, aliases ...string) {
		planned = append(planned, Imported{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", len(planned)), Content: Content{Title: title, Kind: kind, Aliases: aliases, Properties: propertiesOf(t, properties)}})
	}
	add("Says", KindLiterature, `{"source":"[[Study]]"}`)            // 0: its source comes later in the list.
	add("Study", KindSource, `{"type":"book","authors":"[[Lee]]"}`)  // 1
	add("L. Lee", KindEntity, `{"type":"person"}`, "Lee")            // 2
	add("Said", KindLiterature, `{"source":"[[Broken]]"}`)           // 3: its source goes to the inbox.
	add("Broken", KindSource, `{"type":"book","authors":"[[X]] !"}`) // 4
	add("Of the library", KindLiterature, `{"source":"[[Cosmos]]"}`) // 5
	add("Older", "permanent", `{}`)                                  // 6
	add("Plain", KindInbox, `{"type":7}`)                            // 7
	planned = append(planned, Imported{ID: here.ID, Content: here.content()})
	misfits, err := notebook.MisfitImports(t.Context(), Owner(), planned)
	got := map[string][]string{}
	for id, problems := range must(t, misfits, err) {
		got[strings.TrimLeft(id[24:], "0")] = reasonsOf(&BrokenRulesError{problems})
	}
	want := map[string][]string{"3": {"source wrong_kind [[Broken]]"}, "4": {"authors not_a_link [[X]] !"}, "6": {"kind unknown_kind permanent"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	// A note that goes to the trash at once is no target.
	web := `{"type":"web","url":"https://example.org"}`
	planned = nil
	add("Says", KindLiterature, `{"source":"[[Deleted]]"}`)
	add("Says too", KindLiterature, `{"source":"[[Removed]]"}`)
	add("Deleted", KindSource, web, "Removed")
	planned[2].Deleted = time.UnixMilli(3)
	misfits, err = notebook.MisfitImports(t.Context(), Owner(), planned)
	if must(t, misfits, err); len(misfits) != 2 || misfits[planned[2].ID] != nil {
		t.Errorf("with a source in the trash: %+v", misfits)
	}

	// Each note here makes the one before it wrong.
	const count = 3000
	planned = nil
	for number := range count {
		add(fmt.Sprint("s", number), KindSource, fmt.Sprintf(`{"type":"web","url":"https://example.org","source":"[[s%d]]"}`, number+1))
	}
	started := time.Now()
	misfits, err = notebook.MisfitImports(t.Context(), Owner(), planned)
	if must(t, misfits, err); len(misfits) != 0 {
		t.Errorf("%d notes without a fault are wrong", len(misfits))
	}
	planned[count-1].Content.Properties = propertiesOf(t, `{"type":"web","url":"no"}`)
	misfits, err = notebook.MisfitImports(t.Context(), Owner(), planned)
	elapsed := time.Since(started)
	t.Logf("%d notes: %v", count, elapsed)
	if must(t, misfits, err); len(misfits) != count || elapsed > 5*time.Second {
		t.Errorf("%d of %d are wrong, after %v", len(misfits), count, elapsed)
	}
}

// Anyone who can write notes can write very many links, and everybody waits while they are checked.
func TestACheckOfRulesHasALimit(t *testing.T) {
	notebook := newLibrary(t)
	links := make([]string, 60_000)
	for number := range links {
		links[number] = fmt.Sprint("[[p", number, "]]")
	}
	list, err := json.Marshal(map[string]any{"type": "book", "authors": links})
	content := Content{Title: "Many", Kind: KindSource, Properties: propertiesOf(t, string(must(t, list, err)))}
	started := time.Now()
	createAs(t, notebook, Agent("robot", WriteAccess), content, false)
	elapsed := time.Since(started)
	t.Logf("%d links: %v", len(links), elapsed)
	if elapsed > 4*time.Second {
		t.Errorf("%d links took %v", len(links), elapsed)
	}

	// Links to the note itself, whose title takes long to compare.
	itself := Content{Title: strings.Repeat("É", MaxNameSize/2), Kind: KindEntity}
	itself.Properties = propertiesOf(t, `{"type":"topic","authors":["[[`+itself.Title+`]]"`+strings.Repeat(`,"[[a]]"`, 100_000)+`]}`)
	short := Content{Title: "Me", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"topic","authors":[`+strings.Repeat(`"[[Me]]",`, 60_000)+`"[[Kim]]"]}`)}
	for _, content := range []Content{itself, short} {
		started = time.Now()
		_, err = notebook.Create(t.Context(), Agent("robot", AppendAccess), content, false)
		elapsed = time.Since(started)
		t.Logf("links to itself: %v", elapsed)
		if len(reasonsOf(err)) == 0 || elapsed > 4*time.Second {
			t.Errorf("links to itself: got %.100v after %v", err, elapsed)
		}
	}

	before := longestCheck
	defer func() { longestCheck = before }()
	longestCheck = time.Millisecond
	content.Title = "Many more"
	_, err = notebook.Create(t.Context(), Owner(), content, false)
	requireError(t, "a check that takes too long", err, ErrTooSlow)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := notebook.Create(stopped, Owner(), content, false); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped call: got %v", err)
	}
	longestCheck = before

	schema, _ := readSchemaOf(t, notebook)
	_, err = newJudge(schema, nil).problems(stopped, Content{Kind: KindEntity, Properties: propertiesOf(t, `{"type":"topic","rating":1}`)})
	requireError(t, "a check without any query", err, context.Canceled)

	wrong := strings.Repeat(`"a",`, 50_000)
	content.Properties = propertiesOf(t, `{"type":"book","authors":[`+wrong+`"b"]}`)
	_, err = notebook.Create(t.Context(), Owner(), content, false)
	if len(reasonsOf(err)) != 100 || len(err.Error()) > 5000 {
		t.Errorf("%d problems are listed, in %d bytes", len(reasonsOf(err)), len(err.Error()))
	}
}

// What the agent must not learn does exist for the owner, so the cases in viewer_test.go can fail.
func TestHiddenTargetsBreakRulesForTheOwnerOnly(t *testing.T) {
	_, notebook, _ := twoNotebooks(t)
	for _, test := range []struct {
		content             Content
		forOwner, forAgents []string
	}{
		{linkingTo(KindLiterature, "source", "Secret source"), nil, []string{"source source_not_found [[Secret source]]"}},
		{linkingTo(KindLiterature, "source", "Secret thing"), []string{"source wrong_kind [[Secret thing]]"}, []string{"source source_not_found [[Secret thing]]"}},
		{linkingTo(KindEntity, "authors", "Secret thing"), []string{"authors wrong_type [[Secret thing]]"}, nil},
	} {
		_, err := notebook.Create(t.Context(), Agent("robot", WriteAccess), test.content, false)
		requireReasons(t, "an agent links to "+test.content.Title, err, test.forAgents...)
		test.content.Title += " again"
		_, err = notebook.Create(t.Context(), Owner(), test.content, false)
		requireReasons(t, "the owner links to "+test.content.Title, err, test.forOwner...)
	}
}
