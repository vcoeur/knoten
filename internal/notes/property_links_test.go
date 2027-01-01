package notes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/store"
)

func propertiesOf(t *testing.T, text string) Properties {
	t.Helper()
	properties, err := ParseProperties([]byte(text))
	return must(t, properties, err)
}

func targets(links []noteLink) []string {
	found := []string{}
	for _, link := range links {
		found = append(found, link.target)
	}
	return found
}

func TestLinksInProperties(t *testing.T) {
	for text, want := range map[string][]noteLink{
		`{}`:                                  nil,
		`{"pdf": "[[Tree]]"}`:                 {{target: "Tree"}},
		`{"pdf": "[[Tree|the tree]]"}`:        {{target: "Tree", label: "the tree"}},
		`{"pdf": "[[Tree#Bark]]"}`:            {{target: "Tree", heading: "Bark"}},
		`{"pdf": "[[Tree#Bark|bark]]"}`:       {{target: "Tree", heading: "Bark", label: "bark"}},
		`{"pdf": "[[#Bark]] [[ ]] [[a\nb]]"}`: nil,
		`{"pdf": "[[Plan [draft]]]"}`:         {{target: "Plan [draft]"}},
		`{"pdf": "[[open [[Tree]]"}`:          {{target: "Tree"}},
		`{"by": "[[Ann]] and [[Bo]]"}`:        {{target: "Ann"}, {target: "Bo"}},
		`{"by": ["[[Ann]]", ["[[Bo]]"]]}`:     {{target: "Ann"}, {target: "Bo"}},
		`{"a": {"b": {"c": ["[[Ann]]"]}}}`:    {{target: "Ann"}},
		`{"a": "\u005b[Ann]\u005d"}`:          {{target: "Ann"}},
		`{"[[key]]": 1, "b": [[1, 2]]}`:       nil,
		`{"n": 1e999, "a": "[[Ann]]"}`:        {{target: "Ann"}}, // A number that Go cannot hold.
		// A property is no Markdown, so nothing hides a link.
		"{\"a\": \"`[[Ann]]` <!-- [[Bo]] -->\"}": {{target: "Ann"}, {target: "Bo"}},
	} {
		if got := propertiesOf(t, text).links(); !slices.Equal(got, want) {
			t.Errorf("%s has the links %q, want %q", text, got, want)
		}
	}
	if got := storedProperties(`{"a": "[[Ann]]"`).links(); got != nil {
		t.Errorf("damaged properties have the links %q", got)
	}
}

// The order must not depend on the text in the database, which another version may write in another way.
func TestTheOrderOfLinksInProperties(t *testing.T) {
	want := []string{"1", "2", "3", "4", "5"}
	for _, text := range []string{
		`{"B":"[[1]]","a":["[[2]]",{"x":"[[3]]","y":"[[4]]"}],"b":"[[5]]"}`,
		`{"b":"[[5]]","a":["[[2]]",{"y":"[[4]]","x":"[[3]]"}],"B":"[[1]]"}`,
	} {
		for range 20 { // Go goes through a map in another order each time.
			if got := targets((Properties{text}).links()); !slices.Equal(got, want) {
				t.Fatalf("%s: got %q, want %q", text, got, want)
			}
		}
	}
}

func TestLinksOfPropertiesCountAsLinks(t *testing.T) {
	notebook := newNotebook(t)
	paper := createNote(t, notebook, "Paper", "")
	author := createNote(t, notebook, "Ann", "")
	source := createAs(t, notebook, Owner(), Content{Title: "Source", Body: "[[Ann]] writes.",
		Properties: propertiesOf(t, `{"pdf": "[[paper#Page 3|PDF]]", "authors": ["[[Ann]]", "[[Nobody]]"]}`)}, false)

	links, err := notebook.Links(t.Context(), Owner(), source.ID)
	written := []string{}
	for _, link := range must(t, links, err) {
		leadsTo := "nowhere"
		if link.Note != nil {
			leadsTo = link.Note.Title
		}
		written = append(written, strings.Join([]string{link.Target, link.Heading, link.Text, leadsTo}, ","))
	}
	if want := []string{"Ann,,,Ann", "Ann,,,Ann", "Nobody,,,nowhere", "paper,Page 3,PDF,Paper"}; !slices.Equal(written, want) {
		t.Errorf("the links are %q, want %q", written, want)
	}
	for _, target := range []Note{paper, author} {
		found, err := notebook.Backlinks(t.Context(), Owner(), target.ID, WholeList)
		if got := titles(must(t, found, err).Notes); !slices.Equal(got, []string{"Source"}) {
			t.Errorf("the backlinks of %s are %q", target.Title, got)
		}
	}
	unresolved, err := notebook.UnresolvedLinks(t.Context(), Owner(), WholeList)
	if must(t, unresolved, err); unresolved.Total != 1 || unresolved.Items[0].Target != "Nobody" {
		t.Errorf("the links that lead nowhere are %+v", unresolved)
	}
	if graph := graphAround(t, notebook, Owner(), paper.ID, 2); len(graph.Nodes) != 3 || len(graph.Edges) != 2 {
		t.Errorf("the graph is %+v", graph)
	}
	requireHealthy(t, notebook)

	edit(t, notebook, source.ID, Change{Properties: &Properties{}})
	found, err := notebook.Backlinks(t.Context(), Owner(), paper.ID, WholeList)
	if must(t, found, err).Total != 0 {
		t.Error("a link that is gone still counts")
	}
	requireHealthy(t, notebook)
}

// knoten 1.0 does not count these links. A note that one side accepts and the other one refuses could never go across.
func TestLinksInPropertiesNeverMakeANoteInvalid(t *testing.T) {
	const others = MaxPropertyLinks + 100
	values := make([]string, others)
	for number := range values {
		values[number] = fmt.Sprintf("[[p%d]]", number)
	}
	values[0], values[1] = "[["+strings.Repeat("l", MaxNameSize+1)+"]]", "[[#only a heading]]" // These are not recorded, so they leave room for others.
	list, err := json.Marshal(map[string]any{"list": values, "type": "idea"})
	content := Content{Title: "Full", Kind: KindNote, Aliases: []string{"Alias"}, Body: strings.Repeat("[[a]] ", MaxEntries-1), Properties: propertiesOf(t, string(must(t, list, err)))}

	w := newSyncWorld(t, 2)
	laptop, phone := w.devices[0].Notebook, w.devices[1].Notebook
	note := createAs(t, laptop, Owner(), content, false)
	links, err := laptop.Links(t.Context(), Owner(), note.ID)
	if must(t, links, err); len(links) != MaxEntries-1+MaxPropertyLinks || links[MaxEntries-1].Target != "p2" || links[len(links)-1].Target != fmt.Sprint("p", MaxPropertyLinks+1) {
		t.Errorf("%d links are recorded", len(links))
	}
	_, err = laptop.Edit(t.Context(), Owner(), note.ID, note.RevisionID, Change{Body: pointer(content.Body + "[[one more]]")})
	requireError(t, "one more link in the body", err, ErrTooLong)
	w.settle()

	// Both sides change it, so its versions are merged, and the merged note has to fit too.
	more, err := content.Properties.With(map[string]json.RawMessage{"more": json.RawMessage(`"[[Tree]]"`)}, nil)
	edit(t, laptop, note.ID, Change{Properties: pointer(must(t, more, err))})
	edit(t, phone, note.ID, Change{Kind: pointer(KindInbox)})
	w.settle()
	for _, place := range w.places() {
		got := getNote(t, place, note.ID)
		if got.Properties != more || got.Kind != KindInbox || !slices.Equal(got.Aliases, content.Aliases) {
			t.Errorf("%s has the kind %s and the aliases %q", place.name, got.Kind, got.Aliases)
		}
		requireHealthy(t, place.Notebook)
	}
}

// The texts are values of a property, and some are the properties themselves.
func TestHostilePropertiesAreReadInStepWithTheirLength(t *testing.T) {
	links := func(text string) func() {
		properties := propertiesOf(t, text)
		return func() { properties.links(); properties.values() }
	}
	requireReadInStep(t, hostileTexts, func(text string) func() {
		value, err := json.Marshal(map[string]string{"text": strings.ToValidUTF8(text, "")})
		return links(string(must(t, value, err)))
	})
	around := func(start, end string, inside func(int) string) func(int) string {
		return func(size int) string { return start + strings.TrimSuffix(inside(size), ",") + end }
	}
	const deepest = 9000 // JSON that is nested deeper is refused.
	requireReadInStep(t, map[string]func(int) string{
		"many texts":    around(`{"a":[`, `]}`, repeated(`"[[a]]",`)),
		"many starts":   around(`{"a":[`, `]}`, repeated(`"[[",`)),
		"many lists":    around(`{"a":[`, `]}`, repeated(`[["[[a"]],`)),
		"many objects":  around(`{"a":[`, `]}`, repeated(`{"a":"[[a]]"},`)),
		"growing texts": around(`{"a":[`, `]}`, growing(func(length int) string { return `"` + strings.Repeat("[[", length) + `",` })),
		"deep lists":    around(`{"a":`, `}`, func(size int) string { return nested("[", "]")(min(size, deepest)) }),
		"deep and wide": around(`{"a":`, `}`, func(size int) string {
			return strings.Repeat(`["[[a]]",`, min(size/20, deepest)) + `"[["` + strings.Repeat("]", min(size/20, deepest))
		}),
		"many keys": func(size int) string {
			var text strings.Builder
			for number := range size / 16 {
				fmt.Fprintf(&text, `,"%d":"[[a]]"`, number)
			}
			return "{" + strings.TrimPrefix(text.String(), ",") + "}"
		},
	}, links)
}

// A database of knoten 1.0 has no links from properties. They must be there once it is open, and nothing else may change.
func TestLinksOfPropertiesInAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	old := openNotebook(t, path, store.Key{}, store.Create)
	paper := createNote(t, old, "Paper", "")
	createAs(t, old, Owner(), Content{Title: "Source", Body: "[[Tree]]", Properties: propertiesOf(t, `{"pdf": "[[Paper]]"}`)}, false)
	deleteNote(t, old, createAs(t, old, Owner(), Content{Title: "Trashed", Properties: propertiesOf(t, `{"pdf": "[[Paper]]"}`)}, false).ID)
	before, newest := databaseText(t, old), newestIn(t, old)
	err := old.store.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(t.Context(), removeSchema+`DELETE FROM note_links WHERE target = 'Paper'; UPDATE derived_versions SET version = '1' || substr(version, 2);
			DROP TABLE consulted_notes; DROP INDEX notes_live_created; DROP TABLE note_properties; PRAGMA user_version=5`)
		return err
	})
	if err := errors.Join(err, old.store.Close()); err != nil {
		t.Fatal(err)
	}
	notebook := openNotebook(t, path, store.Key{}, store.Open)
	requireHealthy(t, notebook)
	if got := databaseText(t, notebook); got != before {
		t.Errorf("it differs: %s", firstDifference(got, before))
	}
	if got := newestIn(t, notebook); got.Number != newest.Number+1 { // The schema is new.
		t.Error("the update counts as a change of a note, so everything would be sent again")
	}
	found, err := notebook.Backlinks(t.Context(), Owner(), paper.ID, WholeList)
	if got := titles(must(t, found, err).Notes); !slices.Equal(got, []string{"Source"}) {
		t.Errorf("the backlinks are %q", got)
	}
}

func TestDamagedLinksOfPropertiesAreRepaired(t *testing.T) {
	notebook := newNotebook(t)
	source := createAs(t, notebook, Owner(), Content{Title: "Source", Properties: propertiesOf(t, `{"pdf": "[[Paper]]"}`)}, false)
	executeSQL(t, notebook, `DELETE FROM note_links`)
	problems, err := notebook.Check(t.Context(), Owner())
	if must(t, problems, err); len(problems) != 1 || problems[0].NoteID != source.ID || !problems[0].Repairable {
		t.Errorf("got %+v", problems)
	}
	must(t, 0, notebook.Repair(t.Context(), Owner()))
	requireHealthy(t, notebook)
	if count := countIn(t, notebook, "note_links"); count != 1 {
		t.Errorf("%d links after the repair", count)
	}
}

// newestIn returns the newest change of any note, which decides whether there is something to sync.
func newestIn(t *testing.T, notebook *Notebook) Position {
	t.Helper()
	list, err := notebook.Changes(t.Context(), Owner(), Position{}, Position{}, 1)
	return must(t, list, err).Newest
}
