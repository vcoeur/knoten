package notes

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// misfitsOf writes each note of the list with its problems.
func misfitsOf(t *testing.T, notebook *Notebook, viewer Viewer) []string {
	t.Helper()
	found, err := notebook.Misfits(t.Context(), viewer, Page{})
	return textsOfMisfits(must(t, found, err).Items)
}

func textsOfMisfits(misfits []Misfit) (texts []string) {
	for _, misfit := range misfits {
		texts = append(texts, misfit.Title+": "+strings.Join(reasonsOf(&BrokenRulesError{misfit.Problems}), ", "))
	}
	slices.Sort(texts)
	return texts
}

func TestMisfits(t *testing.T) {
	notebook := newLibrary(t)
	if got := misfitsOf(t, notebook, Owner()); len(got) != 0 {
		t.Errorf("without a fault: %q", got)
	}
	importOld(t, notebook, 1, Content{Title: "Old", Kind: "permanent"})
	importOld(t, notebook, 2, Content{Title: "Inbox", Properties: propertiesOf(t, `{"date":5}`)})
	importOld(t, notebook, 3, Content{Title: "Lost", Kind: KindLiterature, Properties: propertiesOf(t, `{"source":"[[Nowhere]]"}`)})
	edit(t, notebook, importOld(t, notebook, 4, Content{Title: "Secret", Kind: KindNote}).ID, Change{Hidden: pointer(true)})
	deleteNote(t, notebook, importOld(t, notebook, 5, Content{Title: "Gone", Kind: KindNote}).ID)
	wrong := strings.Repeat(`"`+strings.Repeat("x", 2*MaxNameSize)+`",`, 30)
	many := importOld(t, notebook, 6, Content{Title: "Many", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book","authors":[`+wrong+`"[[Kim]]"]}`)})

	page, err := notebook.Misfits(t.Context(), Owner(), Page{})
	if must(t, page, err).Total != 4 || len(page.Items) != 4 {
		t.Fatalf("got %d of %d", len(page.Items), page.Total)
	}
	for position, misfit := range page.Items { // Page by page, in the same order.
		one, err := notebook.Misfits(t.Context(), Owner(), Page{Offset: position, Limit: 1})
		if must(t, one, err).Total != 4 || len(one.Items) != 1 || one.Items[0].ID != misfit.ID {
			t.Errorf("page %d has %+v", position, one)
		}
		if misfit.ID == many.ID && (len(misfit.Problems) != mostListed || misfit.MoreProblems != 30-mostListed || misfit.Problems[0].Value != strings.Repeat("x", mostInList)+"…") {
			t.Errorf("%d problems and %d more", len(misfit.Problems), misfit.MoreProblems)
		}
	}
	deleteNote(t, notebook, many.ID)
	want := []string{"Lost: source source_not_found [[Nowhere]]", "Old: kind unknown_kind permanent"}
	if got := misfitsOf(t, notebook, Agent("robot", ReadAccess)); !slices.Equal(got, want) {
		t.Errorf("an agent gets %q", got)
	}
	if got := misfitsOf(t, notebook, Owner()); !slices.Equal(got, append(want, "Secret: type missing")) {
		t.Errorf("the owner gets %q", got)
	}
	empty, err := notebook.Misfits(t.Context(), Owner(), Page{Offset: 10})
	if must(t, empty, err).Total != 3 || len(empty.Items) != 0 {
		t.Errorf("after the last page: %+v", empty)
	}
}

func TestMisfitsOfAnUnsavedSchema(t *testing.T) {
	notebook := newLibrary(t)
	importOld(t, notebook, 1, Content{Title: "Old", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book","date":"May"}`)})
	schema, revisionID := readSchemaOf(t, notebook)
	preview := func(change func(*Schema), want ...string) {
		t.Helper()
		changed, _ := readSchemaOf(t, notebook)
		change(&changed)
		found, err := notebook.NewMisfits(t.Context(), Owner(), changed, Page{})
		if got := textsOfMisfits(must(t, found, err).Items); !slices.Equal(got, want) || found.Total != len(want) {
			t.Errorf("got %q of %d, want %q", got, found.Total, want)
		}
	}
	preview(func(*Schema) {})
	preview(func(s *Schema) { s.Types["trip"] = TypeRule{Kind: KindNote} })
	// What is wrong already is not told again.
	preview(func(s *Schema) { s.Types["book"] = TypeRule{Kind: KindSource, Requires: []string{"authors", "date"}} }, "Cosmos: date missing")
	preview(func(s *Schema) { s.Types["book"] = TypeRule{Kind: KindSource, Requires: []string{"authors", "url"}} }, "Cosmos: url missing", "Old: url missing")
	preview(func(s *Schema) { delete(s.Types, "idea") }, "Thought: type unknown_type idea")
	preview(func(s *Schema) {
		s.Properties["authors"] = PropertyRule{Form: FormLink, To: &Destination{Kind: KindEntity, Types: []string{"organization"}}}
	}, "Cosmos: authors wrong_type [[Kim]]")
	if _, now := readSchemaOf(t, notebook); now != revisionID || len(schema.Types) != 12 {
		t.Error("a preview changed the schema")
	}
}

// Agents choose how long each text is, and one page can have thousands of problems.
func TestProblemsInAListAreShort(t *testing.T) {
	notebook := newLibrary(t)
	longName, longTitle := "a"+strings.Repeat("é", 490), strings.Repeat("\"", 990)
	importOld(t, notebook, 1, Content{Title: longTitle, Kind: strings.Repeat("k", MaxNameSize)})
	importOld(t, notebook, 2, Content{Title: "Typed", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"`+strings.Repeat("t", 5000)+`"}`)})
	properties := propertiesOf(t, `{"type":"book","authors":["[[Typed]]",`+string(jsonText("[["+longTitle+"]]"))+`],"`+longName+`":"`+strings.Repeat("é", 400)+`"}`)
	importOld(t, notebook, 3, Content{Title: "Wide", Kind: KindSource, Properties: properties})
	types := slices.Repeat([]string{strings.Repeat("n", 5000)}, 3)
	schema, _ := readSchemaOf(t, notebook)
	schema.Properties[longName] = PropertyRule{Form: FormNumber}
	schema.Properties["authors"] = PropertyRule{Form: FormLink, Several: true, To: &Destination{Kind: KindEntity, Types: types}}
	requireShort := func(found PageOf[Misfit], err error, want int) {
		t.Helper()
		count := 0
		for _, misfit := range must(t, found, err).Items {
			for _, problem := range misfit.Problems {
				count++
				text := problem.String()
				for _, part := range []string{problem.Property, problem.Value} {
					if len(part) > mostInList+len("…") || !utf8.ValidString(part) {
						t.Errorf("%s has the text %q", problem.Reason, part)
					}
				}
				// Each quotation mark takes two bytes, and so the value twice its room.
				if most := 5*mostInList + 200; len(text) > most || !strings.HasPrefix(text, problem.Property) {
					t.Errorf("%s has a message of %d bytes: %s", problem.Reason, len(text), text)
				}
			}
		}
		if count != want {
			t.Errorf("%d problems, want %d", count, want)
		}
	}
	found, err := notebook.Misfits(t.Context(), Owner(), Page{})
	requireShort(found, err, 4)
	found, err = notebook.NewMisfits(t.Context(), Owner(), schema, Page{})
	requireShort(found, err, 2) // The links of this note were wrong before.
	schema.Properties["authors"] = PropertyRule{Form: FormLink, Several: true, To: &Destination{Kind: strings.Repeat("d", 5000)}}
	found, err = notebook.NewMisfits(t.Context(), Owner(), schema, Page{})
	requireShort(found, err, 3)

	// An error keeps them, because a program looks for the property.
	_, revisionID := readSchemaOf(t, notebook)
	schema.Properties["authors"] = PropertyRule{Form: FormLink}
	_, err = notebook.SaveSchema(t.Context(), Owner(), revisionID, schema)
	must(t, 0, err)
	_, err = notebook.Create(t.Context(), Owner(), Content{Title: "New", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"topic","`+longName+`":"`+longName+`"}`)}, false)
	requireReasons(t, "a save", err, longName+" not_a_number "+longName)
}

// The text of a problem names the types that a link may lead to, and a preview can have very many of them.
func TestManyTypesDoNotSlowAList(t *testing.T) {
	notebook := newLibrary(t)
	schema, _ := readSchemaOf(t, notebook)
	types := make([]string, 130_000)
	for number := range types {
		types[number] = fmt.Sprintf("%x", number)
	}
	schema.Properties["authors"] = PropertyRule{Form: FormLink, Several: true, To: &Destination{Kind: KindEntity, Types: types}}
	found, err := notebook.NewMisfits(t.Context(), Owner(), schema, Page{})
	if must(t, found, err).Total != 1 || len(found.Items[0].Problems) != 1 {
		t.Fatalf("got %+v", found)
	}
	started := time.Now()
	for range 200 * mostListed { // As many as a page of the server.
		_ = found.Items[0].Problems[0].String()
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Errorf("it took %v", elapsed)
	}
	whole := found.Items[0].Problems[0]
	whole.isBrief = false
	if text := whole.String(); !strings.Contains(text, `the kind "entity" with the type "0" or "1" or "2"`) || !strings.HasSuffix(text, "…") || len(text) > MaxNameSize+200 {
		t.Errorf("got %q", text)
	}
}

// Whatever takes the source away, its literature notes are in the list, and in no other way is anybody told.
func TestLiteratureWithoutItsSource(t *testing.T) {
	web := propertiesOf(t, `{"type":"web","url":"https://example.org"}`)
	for name, lose := range map[string]func(t *testing.T, w *syncWorld, source Note){
		"an alias is removed": func(t *testing.T, w *syncWorld, source Note) {
			edit(t, w.devices[0].Notebook, source.ID, Change{Aliases: &[]string{}})
		},
		"a new title without the old one": func(t *testing.T, w *syncWorld, source Note) {
			edit(t, w.devices[0].Notebook, source.ID, Change{Aliases: &[]string{}})
			edit(t, w.devices[0].Notebook, source.ID, Change{Title: pointer("Other"), Aliases: &[]string{}})
		},
		"another note takes the title": func(t *testing.T, w *syncWorld, source Note) {
			createAs(t, w.devices[0].Notebook, Owner(), Content{Title: "Short", Kind: KindEntity, Properties: aTopic}, false)
		},
		"a restore from the trash": func(t *testing.T, w *syncWorld, source Note) {
			device := w.devices[0].Notebook
			said := noteTitled(t, device, "It says")
			deleteNote(t, device, said.ID)
			deleteNote(t, device, source.ID)
			trashed, err := device.Get(t.Context(), Owner(), said.ID)
			must(t, trashed, err)
			_, err = device.Restore(t.Context(), Owner(), said.ID, trashed.RevisionID, "")
			must(t, 0, err)
		},
		"a sync": func(t *testing.T, w *syncWorld, source Note) {
			// One device deletes the source while another one writes about it.
			a, b := w.devices[0].Notebook, w.devices[1].Notebook
			deleteNote(t, a, noteTitled(t, a, "It says").ID)
			deleteNote(t, a, source.ID)
			edit(t, b, noteTitled(t, b, "It says").ID, Change{Body: pointer("more")})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 2)
			source := createAs(t, w.devices[0].Notebook, Owner(), Content{Title: "Paper", Aliases: []string{"Short"}, Kind: KindSource, Properties: web}, false)
			w.time = w.time.Add(time.Second)
			createAs(t, w.devices[0].Notebook, Owner(), Content{Title: "It says", Kind: KindLiterature, Properties: propertiesOf(t, `{"source":"[[Short]]"}`)}, false)
			w.settle()
			lose(t, w, source)
			w.settle()
			for _, place := range w.places() {
				got := misfitsOf(t, place.Notebook, Owner())
				if len(got) != 1 || !strings.HasPrefix(got[0], "It says: source ") {
					t.Errorf("%s has %q", place.name, got)
				}
			}
		})
	}
}

// One note has room for very many wrong values. Those of a note must be gone before the next one is judged.
func TestMisfitsOfOneNoteAreInMemoryAtATime(t *testing.T) {
	wrong := propertiesOf(t, `{"type":"book","authors":[`+strings.Repeat(`"a",`, 100_000)+`"b"]}`)
	var one [2]int64
	for turn, count := range []int{1, 6} {
		notebook := newLibrary(t)
		for number := range count {
			importOld(t, notebook, number, Content{Title: fmt.Sprint("Wide ", number), Kind: KindSource, Properties: wrong})
		}
		schema, _ := readSchemaOf(t, notebook)
		for position, call := range []func() (PageOf[Misfit], error){
			func() (PageOf[Misfit], error) { return notebook.Misfits(t.Context(), Owner(), Page{}) },
			func() (PageOf[Misfit], error) {
				schema.Types["book"] = TypeRule{Kind: KindSource, Requires: []string{"date"}}
				return notebook.NewMisfits(t.Context(), Owner(), schema, Page{})
			},
		} {
			var found PageOf[Misfit]
			var err error
			memory := highestMemory(func() { found, err = call() })
			if must(t, found, err).Total < count {
				t.Errorf("%d notes", found.Total)
			}
			t.Logf("call %d, %d notes: %.1f MB", position, count, float64(memory)/(1<<20))
			if turn == 0 {
				one[position] = memory
			} else if memory > 2*one[position] {
				t.Errorf("call %d needs %d MB for one note and %d MB for %d", position, one[position]>>20, memory>>20, count)
			}
		}
	}
}

// Each alias of a note is another link, and the note must not be read again for each.
func TestManyAliasesOfALargeNote(t *testing.T) {
	const count = 15_000
	notebook := newLibrary(t)
	aliases, links := make([]string, count), make([]string, count)
	for number := range count {
		aliases[number], links[number] = fmt.Sprint("a", number), fmt.Sprintf(`"[[a%d]]"`, number)
	}
	importOld(t, notebook, 1, Content{Title: "Large", Kind: KindEntity, Aliases: aliases, Properties: propertiesOf(t, `{"type":"topic","text":"`+strings.Repeat("x", 800_000)+`"}`)})
	importOld(t, notebook, 2, Content{Title: "Wide", Kind: KindSource, Properties: propertiesOf(t, `{"type":"book","authors":[`+strings.Join(links, ",")+`]}`)})
	started := time.Now()
	found, err := notebook.Misfits(t.Context(), Owner(), Page{})
	elapsed := time.Since(started)
	t.Logf("%v", elapsed)
	if must(t, found, err); found.Total != 1 || found.Items[0].MoreProblems != count-mostListed || elapsed > 3*time.Second {
		t.Errorf("%d notes after %v", found.Total, elapsed)
	}
}

// Agents choose how many links there are. The judge forgets some of them, and its answers stay right.
func TestAJudgeThatForgets(t *testing.T) {
	notebook := newLibrary(t)
	links := make([]string, mostRemembered+10)
	for number := range links {
		links[number] = fmt.Sprintf(`"[[p%d]]"`, number)
	}
	importOld(t, notebook, 1, Content{Title: "Wide", Kind: KindSource,
		Properties: propertiesOf(t, `{"type":"book","authors":["[[Trees]]",`+strings.Join(links, ",")+`,"[[Trees]]"]}`)})
	want := []string{"Wide: authors wrong_type [[Trees]], authors wrong_type [[Trees]]"}
	if got := misfitsOf(t, notebook, Owner()); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
