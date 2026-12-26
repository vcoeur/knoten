package notes

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// modelNote is what a note should be, tracked without the database.
type modelNote struct {
	current    Note
	history    []Note
	aliasSince map[string]int // The step at which the note got each alias.
}

type model struct {
	notes map[string]*modelNote
	step  int
}

func (m *model) sees(viewer Viewer, note Note) bool { return viewer.isOwner() || !note.Hidden }

func (m *model) isTaken(viewer Viewer, title, exceptID string) bool {
	for id, note := range m.notes {
		if id != exceptID && !note.current.InTrash() && m.sees(viewer, note.current) && titleKey(note.current.Title) == titleKey(title) {
			return true
		}
	}
	return false
}

// resolve states the rule for links again, without SQL.
func (m *model) resolve(viewer Viewer, title string) string {
	var byTitle, byAlias []*modelNote
	key := titleKey(title)
	for _, note := range m.notes {
		if note.current.InTrash() || !m.sees(viewer, note.current) {
			continue
		}
		if titleKey(note.current.Title) == key {
			byTitle = append(byTitle, note)
		}
		if _, has := note.aliasSince[key]; has {
			byAlias = append(byAlias, note)
		}
	}
	if len(byTitle) > 0 {
		return slices.MinFunc(byTitle, func(a, b *modelNote) int {
			if a.current.Hidden != b.current.Hidden {
				if a.current.Hidden {
					return -1
				}
				return 1
			}
			return cmp.Or(a.current.Created.Compare(b.current.Created), cmp.Compare(a.current.ID, b.current.ID))
		}).current.ID
	}
	if len(byAlias) > 0 {
		return slices.MaxFunc(byAlias, func(a, b *modelNote) int { return cmp.Compare(a.aliasSince[key], b.aliasSince[key]) }).current.ID
	}
	return ""
}

func (m *model) record(note Note) {
	known := m.notes[note.ID]
	if known == nil {
		known = &modelNote{}
		m.notes[note.ID] = known
	}
	if known.current.RevisionID == note.RevisionID {
		return
	}
	known.current = note
	known.history = append(known.history, note)
	since := map[string]int{}
	for _, alias := range note.Aliases {
		key := titleKey(alias)
		since[key] = m.step
		if before, had := known.aliasSince[key]; had {
			since[key] = before
		}
	}
	known.aliasSince = since
}

var randomTitles = []string{"Été", "ÉTÉ", "Plan", "plan", "Note [draft]", "Œuvre", "Straße", "STRASSE", "A", "日本",
	"One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten", "Eleven", "Twelve"}

func randomBody(random *rand.Rand, step int) string {
	pieces := []string{"[[" + randomTitles[random.IntN(len(randomTitles))] + "]]", "#tag" + fmt.Sprint(random.IntN(3)), "`[[Code]]`", "\r\n", "\n\n",
		"  ", "é\x00", "# Head\n", "```\n", "> "}
	body := fmt.Sprintf("unique%dword ", step)
	for range random.IntN(8) {
		body += pieces[random.IntN(len(pieces))]
	}
	return body
}

// Random sequences of changes, some refused, must leave exactly what the model expects, in the notes, the history,
// the links and the search.
func TestRandomChanges(t *testing.T) {
	rounds := 5
	if isFullGate() {
		rounds = 30
	}
	for round := range rounds {
		seed := rand.Uint64()
		t.Run(fmt.Sprintf("round %d", round), func(t *testing.T) {
			t.Logf("seed %d", seed)
			runRandomChanges(t, rand.New(rand.NewPCG(seed, 0)))
		})
	}
}

func runRandomChanges(t *testing.T, random *rand.Rand) {
	notebook := newNotebook(t)
	expected := &model{notes: map[string]*modelNote{}}
	notebook.now = func() time.Time { return time.UnixMilli(1_800_000_000_000 + int64(expected.step)) }
	accepted, refused := 0, 0
	for expected.step = 1; expected.step <= 200; expected.step++ {
		viewer := Owner()
		if random.IntN(3) == 0 {
			viewer = Agent("robot", WriteAccess)
		}
		title := randomTitles[random.IntN(len(randomTitles))]
		body := randomBody(random, expected.step)
		ids := slices.Sorted(maps.Keys(expected.notes))
		if len(ids) == 0 || random.IntN(5) == 0 {
			hidden := viewer.isOwner() && random.IntN(3) == 0
			var want error
			if expected.isTaken(viewer, title, "") {
				want = ErrTitleTaken
			}
			note, err := notebook.Create(t.Context(), viewer, Content{Title: title, Body: body}, hidden)
			requireError(t, "create", err, want)
			if err == nil {
				if note.Title != title || note.Body != body || note.Hidden != hidden {
					t.Fatalf("created %+v", note)
				}
				expected.record(note)
			}
			continue
		}

		target := expected.notes[ids[random.IntN(len(ids))]]
		current := target.current
		startedFrom := current.RevisionID
		if random.IntN(6) == 0 {
			startedFrom = target.history[random.IntN(len(target.history))].RevisionID
		}
		var got Note
		var err, want error
		wanted := current // What the note must become.
		var operation string
		wantsTitle := false
		mustBeInTrash := false
		switch random.IntN(8) {
		case 0, 1:
			operation, wanted.Body = "edit", body
			got, err = notebook.Edit(t.Context(), viewer, current.ID, startedFrom, Change{Body: &body})
		case 2, 3:
			operation, wanted.Title, wantsTitle = "rename", title, titleKey(title) != titleKey(current.Title)
			got, err = notebook.Edit(t.Context(), viewer, current.ID, startedFrom, Change{Title: &title})
		case 4:
			operation, wanted.Deleted = "delete", time.UnixMilli(1)
			got, err = notebook.Delete(t.Context(), viewer, current.ID, startedFrom)
		case 5:
			operation, wanted.Deleted, wantsTitle, mustBeInTrash = "restore", time.Time{}, true, true
			newTitle := ""
			if random.IntN(2) == 0 {
				newTitle, wanted.Title = title, title
			}
			got, err = notebook.Restore(t.Context(), viewer, current.ID, startedFrom, newTitle)
		case 6:
			viewer = Owner()
			hidden := random.IntN(2) == 0
			operation, wanted.Hidden = "hide or show", hidden
			got, err = notebook.Edit(t.Context(), viewer, current.ID, startedFrom, Change{Hidden: &hidden})
		case 7:
			viewer = Owner()
			earlier := target.history[random.IntN(len(target.history))]
			operation, wanted.Title, wanted.Body = "revert", earlier.Title, earlier.Body
			wantsTitle = titleKey(earlier.Title) != titleKey(current.Title)
			got, err = notebook.Revert(t.Context(), viewer, current.ID, startedFrom, earlier.RevisionID)
		}
		switch {
		case !expected.sees(viewer, current):
			want = ErrNotFound
		case startedFrom != current.RevisionID:
			want = ErrConflict
		case mustBeInTrash && !current.InTrash():
			want = ErrNotInTrash
		case !mustBeInTrash && current.InTrash():
			want = ErrInTrash
		case wantsTitle && expected.isTaken(viewer, wanted.Title, current.ID):
			want = ErrTitleTaken
		}
		requireError(t, operation, err, want)
		if err != nil {
			refused++
			continue
		}
		accepted++
		if got.Title != wanted.Title || got.Body != wanted.Body || got.Hidden != wanted.Hidden || got.InTrash() != wanted.InTrash() {
			t.Fatalf("%s: got %+v, want %+v", operation, got, wanted)
		}
		namesOldTitle := func(alias string) bool { return titleKey(alias) == titleKey(current.Title) }
		if titleKey(got.Title) != titleKey(current.Title) && !slices.ContainsFunc(got.Aliases, namesOldTitle) {
			t.Fatalf("%s: the old title %q is not an alias: %q", operation, current.Title, got.Aliases)
		}
		expected.record(got)
		if t.Failed() {
			t.FailNow()
		}
	}
	t.Logf("%d notes, %d changes accepted, %d refused", len(expected.notes), accepted, refused)
	requireModel(t, notebook, expected)
	before := contentOf(t, notebook)
	if err := notebook.Repair(t.Context(), Owner()); err != nil {
		t.Fatal(err)
	}
	requireModel(t, notebook, expected)
	if contentOf(t, notebook) != before {
		t.Error("the repair changed content")
	}
}

func requireModel(t *testing.T, notebook *Notebook, expected *model) {
	t.Helper()
	requireHealthy(t, notebook)
	for id, note := range expected.notes {
		got, err := notebook.Get(t.Context(), Owner(), id)
		if !reflect.DeepEqual(must(t, got, err), note.current) {
			t.Errorf("got %+v, want %+v", got, note.current)
		}
		history, err := notebook.Revisions(t.Context(), Owner(), id)
		if len(must(t, history, err)) != len(note.history) {
			t.Fatalf("%d revisions, want %d", len(history), len(note.history))
		}
		for position, want := range note.history {
			revision, err := notebook.Revision(t.Context(), Owner(), history[len(history)-1-position].ID)
			must(t, revision, err)
			if revision.ID != want.RevisionID || !revision.Content.equal(want.content()) || revision.Hidden != want.Hidden || revision.Deleted != want.InTrash() {
				t.Errorf("got revision %+v, want %+v", revision, want)
			}
		}
		for _, viewer := range []Viewer{Owner(), Agent("robot", ReadAccess)} {
			word := strings.Fields(note.current.Body)[0]
			isFound := slices.ContainsFunc(searchAll(t, notebook, viewer, word), func(found SearchResult) bool { return found.ID == id })
			if isFound != (!note.current.InTrash() && expected.sees(viewer, note.current)) {
				t.Errorf("%+v: note in search %t: %+v", viewer, isFound, note.current)
			}
		}
	}
	for _, title := range randomTitles {
		for _, viewer := range []Viewer{Owner(), Agent("robot", ReadAccess)} {
			found, err := notebook.Resolve(t.Context(), viewer, title)
			if err != nil && !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			if want := expected.resolve(viewer, title); found.ID != want {
				t.Errorf("%+v: %q leads to %q, want %q", viewer, title, found.ID, want)
			}
		}
	}
}

func searchAll(t *testing.T, notebook *Notebook, viewer Viewer, query string) []SearchResult {
	t.Helper()
	found, err := notebook.Search(t.Context(), viewer, query, Filter{}, Page{Limit: 500})
	return must(t, found, err).Results
}
