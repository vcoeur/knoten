package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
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

func TestMisfitImports(t *testing.T) {
	notebook := newLibrary(t)
	here := importOld(t, notebook, 99, Content{Title: "Here", Kind: "permanent"})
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
