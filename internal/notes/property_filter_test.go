package notes

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func having(name, value string) Filter {
	return Filter{Properties: []PropertyFilter{{name, value}}}
}

func TestFilterByProperties(t *testing.T) {
	notebook := newNotebook(t)
	for title, properties := range map[string]string{
		"a": `{"type":"Book","date":"2023-05-14","mood":"Été","authors":["[[Kim Lee]]","[[K. L.|Kim]]"],"rating":4.50,"read":true}`,
		"b": `{"type":"book","date":"2023-05","mood":["calm","  ÉTÉ "],"authors":"[[Nobody#Part]]"}`,
		"c": `{"type":"web","date":"2023","mood":"[[Été]]","note":"see [[Kim Lee]]"}`,
		"d": `{"type":["book","web"],"date":"2023-05-14T10:00","mood":{"a":"été"},"list":[["été"]]}`,
		"e": `{"date":"20231","mood":null,"note":"","Mood":"œuvre"}`,
		"f": `{"date":"2023-5-14","mood":"[[kim lee]]"}`,
	} {
		createAs(t, notebook, Owner(), Content{Title: title, Body: "word", Properties: propertiesOf(t, properties)}, false)
	}
	createAs(t, notebook, Owner(), Content{Title: "Kim Lee", Aliases: []string{"K. L.", "Lee"}}, false)
	require := func(filter Filter, want string) {
		t.Helper()
		listed, err := notebook.List(t.Context(), Owner(), filter, Page{})
		names := titles(must(t, listed, err).Notes)
		slices.Sort(names)
		if got := strings.Join(names, ""); got != want || listed.Total != len(want) {
			t.Errorf("%+v lists %q of %d, want %q", filter, got, listed.Total, want)
		}
		found, err := notebook.Search(t.Context(), Owner(), "word", filter, Page{})
		names = titles(must(t, found, err).Results)
		slices.Sort(names)
		if got := strings.Join(names, ""); got != want || found.Total != len(want) {
			t.Errorf("%+v finds %q of %d, want %q", filter, got, found.Total, want)
		}
	}
	for _, test := range []struct{ name, value, want string }{
		{"type", "book", "abd"}, {"type", " BOOK ", "abd"}, {"Type", "book", ""}, {"type", "boo", ""},
		{"mood", "ete", "ab"}, // In a link, accents count as in every title.
		{"mood", "Été", "abc"}, {"mood", "calm", "b"}, {"Mood", "oeuvre", "e"},
		{"mood", "", ""}, {"mood", "  ", ""}, {"nothing", "x", ""},
		{"authors", "kim lee", "a"}, {"authors", "K. L.", "a"}, {"authors", "Lee", "a"}, {"authors", "nobody", "b"}, {"authors", "[[Kim Lee]]", ""},
		{"note", "Kim Lee", ""}, {"note", "see [[kim lee]]", "c"}, {"mood", "Lee", "f"},
		{"rating", "4.50", "a"}, {"rating", "4.5", ""}, {"read", "true", "a"},
		{"date", "2023", "abc"}, {"date", "2023-05", "ab"}, {"date", "2023-05-14", "a"}, {"date", "2022", ""}, {"date", "202", ""}, {"date", "2023-06", ""}, {"date", "2023-13", ""},
		{"mood", strings.Repeat("x", MaxNameSize+1), ""}, {strings.Repeat("x", MaxNameSize+1), "x", ""}, {"mood", "%' OR 1=1 --", ""}, {"date", "2023*", ""},
	} {
		require(having(test.name, test.value), test.want)
	}
	require(Filter{Type: "book"}, "abd")
	require(Filter{Type: "book", Properties: []PropertyFilter{{"date", "2023"}}}, "ab")
	require(Filter{Type: "book", Kind: KindNote}, "")
	require(Filter{Properties: []PropertyFilter{{"mood", "calm"}, {"mood", "été"}, {"type", "book"}}}, "b")
	require(Filter{Properties: []PropertyFilter{{"mood", "calm"}, {"rating", "4.50"}}}, "")
	require(Filter{Properties: make([]PropertyFilter, MaxFilterProperties)}, "")
	for _, call := range []func(Filter) error{
		func(filter Filter) error { _, err := notebook.List(t.Context(), Owner(), filter, Page{}); return err },
		func(filter Filter) error {
			_, err := notebook.Search(t.Context(), Owner(), "word", filter, Page{})
			return err
		},
	} {
		requireError(t, "too many", call(Filter{Properties: make([]PropertyFilter, MaxFilterProperties+1)}), ErrTooLong)
	}

	// A filter follows the note that a link leads to.
	kim := noteTitled(t, notebook, "Kim Lee")
	edit(t, notebook, kim.ID, Change{Title: pointer("Kim L. Lee")})
	require(having("authors", "Kim L. Lee"), "a")
	edit(t, notebook, kim.ID, Change{Aliases: &[]string{}})
	require(having("authors", "Kim L. Lee"), "")
	require(having("authors", "Kim Lee"), "a")
	deleteNote(t, notebook, kim.ID)
	require(having("authors", "Kim L. Lee"), "")
	requireHealthy(t, notebook)
}

// Each of many notes must not cost a look at its properties or at every title.
func TestFiltersUseIndexes(t *testing.T) {
	notebook := newNotebook(t)
	for _, viewer := range []Viewer{Owner(), Agent("robot", ReadAccess)} {
		condition, arguments := PropertyFilter{"date", "2023"}.condition(viewer)
		for query, arguments := range map[string][]any{
			`SELECT n.id FROM notes n WHERE n.deleted_at IS NULL` + condition: arguments,
			viewer.firstLiterature(): {1},
		} {
			err := notebook.read(t.Context(), viewer, func(s *session) error {
				steps, err := queryAll(s, func(row scanner) (detail string, err error) {
					err = row.Scan(new(int), new(int), new(int), &detail)
					return detail, err
				}, `EXPLAIN QUERY PLAN `+query, arguments...)
				for _, step := range steps {
					if strings.HasPrefix(step, "SCAN") && step != "SCAN k" && !strings.Contains(step, "CONSTANT ROW") {
						t.Errorf("this reads everything: %s, in\n%s", step, strings.Join(steps, "\n"))
					}
				}
				return err
			})
			must(t, 0, err)
		}
	}
}

// Two devices can each make a note with the same title or alias. A filter finds a link by the names of the note that it leads to, and by no
// name of the other one.
func TestFiltersWithSharedNames(t *testing.T) {
	notebook := newNotebook(t)
	importOld(t, notebook, 1, Content{Title: "Kim", Aliases: []string{"First", "K."}})
	createAs(t, notebook, Owner(), Content{Title: "Other", Aliases: []string{"Second", "L."}}, false)
	createAs(t, notebook, Owner(), Content{Title: "Book", Properties: propertiesOf(t, `{"by":"[[Kim]]"}`)}, false)
	createAs(t, notebook, Owner(), Content{Title: "Letter", Properties: propertiesOf(t, `{"by":"[[K.]]"}`)}, false)
	executeSQL(t, notebook, `UPDATE notes SET title = 'KIM', title_key = 'kim' WHERE title = 'Other'`)
	executeSQL(t, notebook, `UPDATE note_aliases SET alias_key = 'k.' WHERE alias_key = 'l.'`) // It is the newer one, so it gets the links.
	for value, want := range map[string][]string{"Kim": {"Book", "Letter"}, "First": {"Book"}, "Second": {"Letter"}, "K.": {"Book", "Letter"}} {
		found, err := notebook.List(t.Context(), Owner(), having("by", value), Page{})
		got := titles(must(t, found, err).Notes)
		if slices.Sort(got); !slices.Equal(got, want) {
			t.Errorf("%s finds %q, want %q", value, got, want)
		}
	}
}

// A list of short values under a long name must not take many times the room of its note.
func TestTheSizeOfTheValuesIsLimited(t *testing.T) {
	many, long := make([]int, MaxPropertyValues), strings.Repeat("n", MaxNameSize)
	for number := range many {
		many[number] = 1000 + number
	}
	encoded, err := json.Marshal(map[string]any{long: many, "type": "book", "source": "[[Cosmos]]", "z": "left out"})
	values := propertiesOf(t, string(must(t, encoded, err))).values()
	size, count := 0, map[string]int{}
	for _, value := range values {
		size += len(value.name) + len(value.key)
		count[value.name]++
	}
	if room := MaxPropertyValuesSize - size; room < 0 || room > MaxNameSize+len("1000") || count["type"] != 1 || count["source"] != 1 || count["z"] != 0 {
		t.Errorf("%d bytes are recorded, in %d values under the long name, and the others are %v", size, count[long], len(values)-count[long])
	}
}

// Nothing in the properties may keep a note from being saved, or take more than its share of the table.
func TestManyAndHostileValues(t *testing.T) {
	notebook := newNotebook(t)
	many := make([]any, 3*MaxPropertyValues)
	for number := range many {
		many[number] = fmt.Sprint("v", number)
	}
	long := strings.Repeat("É", MaxNameSize/2)
	encoded, err := json.Marshal(map[string]any{"a": many, "b": "left out", "type": "book", long + "x": "1", "A": []string{long, long + "x", "[[" + long + "]]", "[[" + long + "x]]"}})
	note := createAs(t, notebook, Owner(), Content{Title: "Many", Properties: propertiesOf(t, string(must(t, encoded, err)))}, false)
	if count := countIn(t, notebook, `note_properties WHERE note = (SELECT number FROM notes WHERE id = ?)`, note.ID); count != MaxPropertyValues {
		t.Errorf("%d values are recorded", count)
	}
	for _, test := range []struct {
		name, value string
		want        int
	}{{"type", "book", 1}, {"a", "v0", 1}, {"a", fmt.Sprint("v", MaxPropertyValues), 0}, {"b", "left out", 0}, {"A", long, 1}} {
		found, err := notebook.List(t.Context(), Owner(), having(test.name, test.value), Page{})
		if must(t, found, err).Total != test.want {
			t.Errorf("%.20s: %d notes for %.20s, want %d", test.name, found.Total, test.value, test.want)
		}
	}
	for number, text := range []string{`{"\u0000":"\u0000","a'b":"'; DROP TABLE notes","a":["\u2028","\ufffd"]}`, `{"":"","type":{"type":"book"}}`, `{"type":[[["book"]]],"n":1e999,"m":-0.0}`} {
		properties, err := ParseProperties([]byte(text))
		if err != nil {
			continue // It is refused before the table.
		}
		_, err = notebook.Create(t.Context(), Owner(), Content{Title: fmt.Sprint("Strange ", number), Properties: properties}, false)
		must(t, 0, err)
	}
	requireHealthy(t, notebook)

	// A change of one value writes one row.
	err = notebook.write(t.Context(), Owner(), owner, func(s *session) error {
		_, number, err := s.load(note.ID)
		if err != nil {
			return err
		}
		stored := note.Properties.values()
		wanted := slices.Clone(stored)
		wanted[0].key = "other"
		var start, end int
		const total = `SELECT total_changes()`
		err = errors.Join(s.queryRow(total).Scan(&start), s.storeValues(number, stored, wanted), s.queryRow(total).Scan(&end), s.storeValues(number, wanted, stored))
		if end-start != 2 {
			t.Errorf("%d rows are written", end-start)
		}
		return err
	})
	must(t, 0, err)
	edit(t, notebook, note.ID, Change{Properties: &Properties{}})
	if count := countIn(t, notebook, `note_properties WHERE note = (SELECT number FROM notes WHERE id = ?)`, note.ID); count != 0 {
		t.Errorf("%d values stay", count)
	}
	requireHealthy(t, notebook)
}

func TestCountBySchema(t *testing.T) {
	notebook := newLibrary(t)
	createAs(t, notebook, Owner(), Content{Title: "Hidden", Kind: KindEntity, Properties: aTopic}, true)
	importOld(t, notebook, 1, Content{Title: "Old", Kind: "permanent", Properties: propertiesOf(t, `{"type":"idea"}`)})
	importOld(t, notebook, 2, Content{Title: "Unknown", Kind: KindNote, Properties: propertiesOf(t, `{"type":"poem"}`)})
	importOld(t, notebook, 3, Content{Title: "Other kind", Kind: KindNote, Properties: propertiesOf(t, `{"type":"person"}`)})
	deleteNote(t, notebook, importOld(t, notebook, 4, Content{Title: "Gone", Kind: KindNote, Properties: propertiesOf(t, `{"type":"idea"}`)}).ID)
	for viewer, topics := range map[Viewer]int{Owner(): 2, Agent("robot", ReadAccess): 1} {
		counts, err := notebook.CountBySchema(t.Context(), viewer)
		must(t, counts, err)
		if got := fmt.Sprint(counts.ByKind); got != fmt.Sprintf("map[entity:%d inbox:1 literature:0 note:3 source:1]", topics+2) {
			t.Errorf("the kinds are %s", got)
		}
		want := fmt.Sprintf("map[article:0 book:1 document:0 draft:0 idea:1 journal:0 media:0 organization:1 person:1 thing:0 topic:%d web:0]", topics)
		if got := fmt.Sprint(counts.ByType); got != want {
			t.Errorf("the types are %s, want %s", got, want)
		}
	}
}
