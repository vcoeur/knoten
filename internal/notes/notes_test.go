package notes

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

func TestBodyIsKeptByteForByte(t *testing.T) {
	notebook := newNotebook(t)
	for number, body := range []string{
		"", "\n", "no last newline", "trailing spaces  \t\r\nmixed\nline\rendings\r\n\r\n", "\ufeffbyte order mark", "nul \x00 inside\x00",
		"decomposed e\u0301 and composed é", "\u2028\ufffd\U0010ffff", strings.Repeat("long ", 100_000), "<b>'\"%_\\", "---\nkey: value\n---\n",
	} {
		note := createNote(t, notebook, fmt.Sprint("Note ", number), body)
		note = edit(t, notebook, note.ID, Change{Kind: pointer(KindEntity), Properties: &aTopic})
		read, err := notebook.Get(t.Context(), Owner(), note.ID)
		if must(t, read, err).Body != body {
			t.Errorf("%.40q was changed to %.40q", body, read.Body)
		}
		revision, err := notebook.Revision(t.Context(), Owner(), note.RevisionID)
		if must(t, revision, err).Content.Body != body {
			t.Errorf("%.40q was changed in the history", body)
		}
	}
	_, err := notebook.Create(t.Context(), Owner(), Content{Title: "Bad", Body: "\xff"}, false)
	requireError(t, "invalid UTF-8", err, ErrBadText)
	requireHealthy(t, notebook)
}

func TestLifeOfANote(t *testing.T) {
	notebook := newNotebook(t)
	clock := time.UnixMilli(1_800_000_000_000).UTC()
	notebook.now = func() time.Time { return clock }
	properties, err := ParseProperties([]byte(`{"year": 2026}`))
	must(t, properties, err)
	first := createAs(t, notebook, Owner(), Content{Title: " First ", Body: "text", Properties: properties, Aliases: []string{"1st", "FIRST", "1ST"}}, false)
	want := Note{Summary: Summary{ID: first.ID, Title: "First", Kind: KindInbox, Created: clock, Updated: clock},
		RevisionID: first.RevisionID, Body: "text", Aliases: []string{"1st"}, Properties: properties}
	if !reflect.DeepEqual(first, want) {
		t.Errorf("got %+v, want %+v", first, want)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(first.ID) {
		t.Errorf("%s is not a UUID of version 7", first.ID)
	}

	same, err := notebook.Edit(t.Context(), Owner(), first.ID, first.RevisionID, Change{Body: pointer("text"), Title: pointer("First ")})
	if must(t, same, err).RevisionID != first.RevisionID {
		t.Error("saving without a change made a revision")
	}

	clock = clock.Add(-time.Hour) // The computer's clock was set back.
	second := edit(t, notebook, first.ID, Change{Body: pointer("new text")})
	if second.Updated.Before(first.Updated) {
		t.Error("an edit is older than the one before it")
	}
	_, err = notebook.Edit(t.Context(), Owner(), first.ID, first.RevisionID, Change{Body: pointer("other text")})
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !errors.Is(err, ErrConflict) || !reflect.DeepEqual(conflict.Current, second) {
		t.Errorf("an edit of an old revision: got %v", err)
	}
	for _, startedFrom := range []string{"", first.RevisionID} {
		_, editErr := notebook.Edit(t.Context(), Owner(), first.ID, startedFrom, Change{})
		_, deleteErr := notebook.Delete(t.Context(), Owner(), first.ID, startedFrom)
		_, revertErr := notebook.Revert(t.Context(), Owner(), first.ID, startedFrom, first.RevisionID)
		for _, err := range []error{editErr, deleteErr, revertErr} {
			requireError(t, "an old or absent revision", err, ErrConflict)
		}
	}

	appended, err := notebook.Append(t.Context(), Agent("robot", AppendAccess), first.ID, "last line\n")
	if must(t, appended, err).Body != "new text\nlast line\n" {
		t.Errorf("got %q", appended.Body)
	}
	reverted, err := notebook.Revert(t.Context(), Owner(), first.ID, appended.RevisionID, first.RevisionID)
	if must(t, reverted, err).Body != "text" || reverted.RevisionID == first.RevisionID {
		t.Errorf("got %+v", reverted)
	}
	history := historyOf(t, notebook, Owner(), first.ID)
	ids := []string{}
	for position, revision := range history {
		ids = append(ids, revision.ID)
		if position > 0 && history[position-1].ParentID != revision.ID {
			t.Errorf("revision %s has parent %s", history[position-1].ID, history[position-1].ParentID)
		}
	}
	if !slices.Equal(ids, []string{reverted.RevisionID, appended.RevisionID, second.RevisionID, first.RevisionID}) {
		t.Errorf("unexpected history: %v", ids)
	}
	other := createNote(t, notebook, "Other", "")
	_, err = notebook.Revert(t.Context(), Owner(), other.ID, other.RevisionID, first.RevisionID)
	requireError(t, "a revision of another note", err, ErrNotFound)
	requireHealthy(t, notebook)
}

func TestTrash(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Plan", "to do #todo [[Other]]")
	requireError(t, "purging a live note", notebook.Purge(t.Context(), Owner(), note.ID, note.RevisionID), ErrNotInTrash)
	_, err := notebook.Restore(t.Context(), Owner(), note.ID, note.RevisionID, "")
	requireError(t, "restoring a live note", err, ErrNotInTrash)

	deleted := deleteNote(t, notebook, note.ID)
	if !deleted.InTrash() || deleted.Body != note.Body {
		t.Errorf("got %+v", deleted)
	}
	_, editErr := notebook.Edit(t.Context(), Owner(), note.ID, deleted.RevisionID, Change{Body: pointer("x")})
	_, appendErr := notebook.Append(t.Context(), Owner(), note.ID, "x")
	_, deleteErr := notebook.Delete(t.Context(), Owner(), note.ID, deleted.RevisionID)
	_, revertErr := notebook.Revert(t.Context(), Owner(), note.ID, deleted.RevisionID, note.RevisionID)
	for _, err := range []error{editErr, appendErr, deleteErr, revertErr} {
		requireError(t, "changing a note in the trash", err, ErrInTrash)
	}
	live, err := notebook.List(t.Context(), Owner(), Filter{}, Page{})
	trash, trashErr := notebook.Trash(t.Context(), Owner(), Page{})
	tags, tagsErr := notebook.Tags(t.Context(), Owner(), WholeList)
	links, linksErr := notebook.UnresolvedLinks(t.Context(), Owner(), WholeList)
	if err := errors.Join(err, trashErr, tagsErr, linksErr); err != nil {
		t.Fatal(err)
	}
	if live.Total != 0 || trash.Total != 1 || tags.Total != 0 || links.Total != 0 || len(search(t, notebook, Owner(), "plan")) != 0 {
		t.Errorf("live %+v, trash %+v, tags %v, links %v", live, trash, tags, links)
	}
	requireHealthy(t, notebook)

	replacement := createNote(t, notebook, "PLAN", "")
	_, err = notebook.Restore(t.Context(), Owner(), note.ID, deleted.RevisionID, "")
	requireError(t, "restoring onto a taken title", err, ErrTitleTaken)
	edit(t, notebook, replacement.ID, Change{Title: pointer("Plan B")})
	restored, err := notebook.Restore(t.Context(), Owner(), note.ID, deleted.RevisionID, "")
	if must(t, restored, err).InTrash() || restored.Body != note.Body || len(search(t, notebook, Owner(), "todo")) != 1 {
		t.Errorf("got %+v", restored)
	}

	deleted = deleteNote(t, notebook, note.ID)
	requireError(t, "purging an old revision", notebook.Purge(t.Context(), Owner(), note.ID, note.RevisionID), ErrConflict)
	if err := notebook.Purge(t.Context(), Owner(), note.ID, deleted.RevisionID); err != nil {
		t.Fatal(err)
	}
	_, getErr := notebook.Get(t.Context(), Owner(), note.ID)
	_, revisionErr := notebook.Revision(t.Context(), Owner(), note.RevisionID)
	requireError(t, "a purged note", getErr, ErrNotFound)
	requireError(t, "a purged revision", revisionErr, ErrNotFound)
	requireHealthy(t, notebook)
}

func TestTitlesAreUniqueAmongLiveNotes(t *testing.T) {
	notebook := newNotebook(t)
	createNote(t, notebook, "Café", "")
	other := createNote(t, notebook, "Other", "")
	_, err := notebook.Create(t.Context(), Owner(), Content{Title: "CAFE\u0301"}, false)
	requireError(t, "creating", err, ErrTitleTaken)
	_, err = notebook.Edit(t.Context(), Owner(), other.ID, other.RevisionID, Change{Title: pointer("café")})
	requireError(t, "renaming", err, ErrTitleTaken)
	if unchanged, err := notebook.Get(t.Context(), Owner(), other.ID); must(t, unchanged, err).RevisionID != other.RevisionID {
		t.Error("a refused edit left a trace")
	}
}

func TestRenameKeepsLinksAndChangesOneNote(t *testing.T) {
	notebook := newNotebook(t)
	target := createNote(t, notebook, "Old name", "")
	source := createNote(t, notebook, "Source", "[[OLD name#part|text]] [[Missing]] [[old NAME]]")
	backlinks := func(id string) []string {
		t.Helper()
		found, err := notebook.Backlinks(t.Context(), Owner(), id, WholeList)
		return titles(must(t, found, err).Notes)
	}
	leadsTo := func(name string) string {
		t.Helper()
		found, err := notebook.Resolve(t.Context(), Owner(), name)
		return must(t, found, err).ID
	}

	renamed := edit(t, notebook, target.ID, Change{Title: pointer("New name")})
	if !slices.Equal(renamed.Aliases, []string{"Old name"}) {
		t.Errorf("aliases: %q", renamed.Aliases)
	}
	if after, err := notebook.Get(t.Context(), Owner(), source.ID); !reflect.DeepEqual(must(t, after, err), source) {
		t.Error("the rename changed another note")
	}
	links, err := notebook.Links(t.Context(), Owner(), source.ID)
	if must(t, links, err); len(links) != 3 || links[0].Note == nil || links[0].Note.ID != target.ID ||
		links[0].Target != "OLD name" || links[0].Heading != "part" || links[0].Text != "text" || links[1].Note != nil {
		t.Errorf("links: %+v", links)
	}
	if got := backlinks(target.ID); !slices.Equal(got, []string{"Source"}) {
		t.Errorf("backlinks: %q", got)
	}

	// A title wins over an alias, and gives the links back when it goes away.
	usurper := createNote(t, notebook, "old name", "")
	if leadsTo("Old name") != usurper.ID || len(backlinks(target.ID)) != 0 || len(backlinks(usurper.ID)) != 1 {
		t.Error("the alias won over the title")
	}
	// A second rename keeps the links that were made to the second note.
	edit(t, notebook, usurper.ID, Change{Title: pointer("Usurper")})
	if leadsTo("Old name") != usurper.ID {
		t.Error("renaming a note broke the links to it")
	}
	deleteNote(t, notebook, usurper.ID)
	if leadsTo("Old name") != target.ID {
		t.Error("a note in the trash kept the links")
	}

	back := edit(t, notebook, target.ID, Change{Title: pointer("Old Name")})
	if !slices.Equal(back.Aliases, []string{"New name"}) {
		t.Errorf("aliases after renaming back: %q", back.Aliases)
	}
	if recased := edit(t, notebook, target.ID, Change{Title: pointer("OLD NAME")}); !slices.Equal(recased.Aliases, back.Aliases) {
		t.Errorf("aliases after a change of case: %q", recased.Aliases)
	}

	unresolved, err := notebook.UnresolvedLinks(t.Context(), Owner(), WholeList)
	if must(t, unresolved, err); len(unresolved.Items) != 1 || unresolved.Items[0].Target != "Missing" || unresolved.Items[0].From.ID != source.ID {
		t.Errorf("unresolved: %+v", unresolved)
	}
	createNote(t, notebook, "Missing", "")
	if unresolved, err := notebook.UnresolvedLinks(t.Context(), Owner(), WholeList); must(t, unresolved, err).Total != 0 {
		t.Error("a link does not lead to a note made after it")
	}
	requireHealthy(t, notebook)
}

func TestSearch(t *testing.T) {
	notebook := newNotebook(t)
	now := time.Now()
	notebook.now = func() time.Time { now = now.Add(time.Second); return now }
	createAs(t, notebook, Owner(), Content{Title: "Lettres", Kind: KindEntity, Properties: aTopic, Body: strings.Repeat("coeur ", 50)}, false)
	createAs(t, notebook, Owner(), Content{Title: "Le Cœur", Body: "Une étude. #Art\n\nUn garçon."}, false)
	createAs(t, notebook, Owner(), Content{Title: "Autre", Aliases: []string{"cœur battant"}, Body: "étude du garçon #art"}, false)
	for query, want := range map[string][]string{
		"COEUR":              {"Le Cœur", "Autre", "Lettres"},
		"cœ":                 {"Le Cœur", "Autre", "Lettres"},
		"etude garcon":       {"Autre", "Le Cœur"},
		`"etude du" gar`:     {"Autre"},
		`"garcon etude"`:     {},
		"etud garcon":        {},
		"coeur absent":       {},
		"e":                  {},
		"u":                  {},
		"":                   {},
		"* AND OR NOT NEAR(": {},
	} {
		if got := search(t, notebook, Owner(), query); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
	for _, test := range []struct {
		filter Filter
		want   int
	}{{Filter{Kind: KindEntity}, 1}, {Filter{Tag: "#ART"}, 2}, {Filter{Tag: "art", Kind: KindInbox}, 2}, {Filter{Tag: "ar"}, 0}} {
		filter, want := test.filter, test.want
		found, err := notebook.Search(t.Context(), Owner(), "coeur", filter, Page{})
		listed, listErr := notebook.List(t.Context(), Owner(), filter, Page{})
		if must(t, found, errors.Join(err, listErr)).Total != want || listed.Total != want {
			t.Errorf("%+v: %d found, %d listed, want %d", filter, found.Total, listed.Total, want)
		}
	}
	var paged []string
	for offset := range 4 {
		found, err := notebook.Search(t.Context(), Owner(), "coeur", Filter{}, Page{Offset: offset, Limit: 1})
		paged = append(paged, titles(must(t, found, err).Results)...)
		if found.Total != 3 {
			t.Errorf("total %d", found.Total)
		}
	}
	if !slices.Equal(paged, []string{"Le Cœur", "Autre", "Lettres"}) {
		t.Errorf("pages: %q", paged)
	}
	found, err := notebook.Search(t.Context(), Owner(), "garcon", Filter{}, Page{Limit: 1})
	if excerpt := must(t, found, err).Results[0].Excerpt; !strings.Contains(excerpt, "garçon") {
		t.Errorf("the excerpt is not the original text: %q", excerpt)
	}
}

func TestSearchOrder(t *testing.T) {
	notebook := newNotebook(t)
	now := time.Now()
	notebook.now = func() time.Time { now = now.Add(time.Second); return now }
	createNote(t, notebook, "Été bleu", "")
	createNote(t, notebook, "Old", "ete bleu")
	createAs(t, notebook, Owner(), Content{Title: "Bleu", Aliases: []string{"ete"}}, false)
	createAs(t, notebook, Owner(), Content{Title: "Aliases", Aliases: []string{"bleu", "un ete"}}, false)
	createNote(t, notebook, "Bleu d'été", "")
	createNote(t, notebook, "New", strings.Repeat("ete bleu ", 100))
	createAs(t, notebook, Owner(), Content{Title: "Secret été bleu"}, true)
	touched := createNote(t, notebook, "Un été très bleu", "")
	createNote(t, notebook, "Bleu et d'été", "")
	edit(t, notebook, touched.ID, Change{Body: pointer("changed last")})
	for query, want := range map[string][]string{
		" ÉTÉ BLEU ": {"Été bleu", "Un été très bleu", "Bleu et d'été", "Bleu d'été", "Aliases", "Bleu", "New", "Old"},
		"bleu ete":   {"Un été très bleu", "Bleu et d'été", "Bleu d'été", "Été bleu", "Aliases", "Bleu", "New", "Old"}, // Not a title.
	} {
		if got := search(t, notebook, Agent("robot", ReadAccess), query); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", query, got, want)
		}
	}
	notebook.now = func() time.Time { return now } // Equal dates.
	var ids []string
	for number := range 5 {
		ids = append(ids, createNote(t, notebook, fmt.Sprint("Same ", number), "").ID)
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	found, err := notebook.Search(t.Context(), Owner(), "same", Filter{}, Page{})
	for position, result := range must(t, found, err).Results {
		if result.ID != ids[position] {
			t.Errorf("notes with equal dates are not ordered by id")
		}
	}
}

// SQLite gives one connection 256 MB. A note that repeats a few words must not make a search need more.
func TestSearchForWordsRepeatedInOneNote(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
	notebook := openNotebook(t, path, key, store.Create)
	phrases := func(words ...string) string { // Every run of these words, so that each place is in many of them.
		var query strings.Builder
		for first := range words {
			for last := first; last < len(words); last++ {
				fmt.Fprintf(&query, "\"%s\" ", strings.Join(words[first:last+1], " "))
			}
		}
		return query.String()
	}
	repeatedA := strings.Fields(strings.Repeat("a ", 11))
	for title, body := range map[string]string{"One": strings.Repeat("a ", MaxTotalWords), "Three": strings.Repeat("a b c ", MaxTotalWords/3)} {
		createAs(t, notebook, Agent("robot", AppendAccess), Content{Title: title, Body: body}, false)
	}
	for _, query := range []string{strings.Repeat("a ", 32), "a b c", `"` + strings.Repeat("a ", 499) + `"`, phrases(repeatedA...), phrases("a", "b", "c", "a", "b", "c", "a")} {
		ended := make(chan error, 1)
		go func() {
			found, err := notebook.Search(t.Context(), Owner(), query, Filter{}, Page{})
			if err == nil && found.Total == 0 {
				err = errors.New("nothing was found")
			}
			ended <- err
		}()
		select {
		case err := <-ended:
			if err != nil {
				t.Errorf("%.40s: %v", query, err)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%.40s: the search hangs", query)
		}
	}
}

func TestSearchNeverFails(t *testing.T) {
	notebook := newNotebook(t)
	createNote(t, notebook, "Word", "x a b")
	queries := []string{"\x00", "a\x00\"", "\xff", "a\xffb", "\u0301", "\ue000", "ᵃ", "½", "𝒳 ", "हिन्दी", strings.Repeat("word ", 5000),
		strings.Repeat("x", 100_000), strings.Repeat(`"a b" `, 300), strings.Repeat(`"`, 1001)}
	pieces := []string{`"`, `"`, ` `, ` `, `a`, `word`, `'`, `*`, `^`, `:`, `{`, `}`, `(`, `)`, `NEAR(`, `, 2)`, ` AND `, ` OR `, ` NOT `, `title:`, `-`, `+`,
		`é`, `中`, "\x00", "\xff", `;`, `\`, `%`, `?1`}
	for range 1500 {
		query := ""
		for range rand.IntN(8) {
			query += pieces[rand.IntN(len(pieces))]
		}
		queries = append(queries, query)
	}
	for _, query := range queries {
		if _, err := notebook.Search(t.Context(), Owner(), query, Filter{}, Page{}); err != nil {
			t.Errorf("%.80q: %v", query, err)
		}
	}
}

// The encoding must never change by accident: it would make every stored hash wrong. The example is the one that the
// documentation gives to other programs.
func TestRevisionHash(t *testing.T) {
	properties, err := ParseProperties([]byte(`{"year": 2026}`))
	must(t, properties, err)
	example := revision{id: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", noteID: "01a2af23-c32c-7cf9-ba30-a47149ff8998", parentID: "ZYXWVUTSRQPONMLKJIHGFEDCBA",
		created: 1_800_000_000_000, noteCreated: 1_700_000_000_000, author: "agent:scribe", state: state{Content: Content{Title: "Été",
			Kind: "note", Body: "Hello\n", Aliases: []string{"Summer", "Holidays"}, Properties: properties}, hidden: true}}
	documentation, err := os.ReadFile("../../docs/internals.md")
	must(t, documentation, err)
	_, block, _ := strings.Cut(string(documentation), "<!-- hash example -->\n```\n")
	block, _, _ = strings.Cut(block, "```")
	var input []byte
	documentedHash := ""
	for line := range strings.Lines(block) {
		length, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if length == "SHA-256" {
			documentedHash = strings.TrimSpace(value)
			continue
		}
		size, err := strconv.Atoi(length)
		must(t, size, err)
		text, err := strconv.Unquote(strings.TrimSpace(value))
		if must(t, text, err); len(text) != size {
			t.Errorf("the documentation gives %d bytes for %q", size, text)
		}
		input = append(binary.BigEndian.AppendUint64(input, uint64(size)), text...)
	}
	if want := sha256.Sum256(input); !bytes.Equal(example.hash(), want[:]) || documentedHash != hex.EncodeToString(want[:]) {
		t.Errorf("the documented fields give %x, the documented hash is %s, and the program gives %x", want, documentedHash, example.hash())
	}
	changed := []func(*revision){
		func(r *revision) { r.id = "S" }, func(r *revision) { r.noteID = "M" }, func(r *revision) { r.parentID = "" },
		func(r *revision) { r.parentID, r.secondParentID = "", r.parentID }, func(r *revision) { r.created++ },
		func(r *revision) { r.parentWithheld = true }, func(r *revision) { r.noteCreated++ }, func(r *revision) { r.author = "owner" },
		func(r *revision) { r.Title += "x" }, func(r *revision) { r.Kind, r.Title = "Éténote", "" }, func(r *revision) { r.Body = "Hello" },
		func(r *revision) { r.Properties = Properties{} }, func(r *revision) { r.hidden = false }, func(r *revision) { r.deleted = true },
		func(r *revision) { r.Aliases = []string{"SummerH", "olidays"} }, func(r *revision) { r.Aliases = nil },
	}
	seen := map[string]bool{string(example.hash()): true}
	for position, change := range changed {
		other := example
		change(&other)
		if hash := string(other.hash()); seen[hash] {
			t.Errorf("change %d gives a hash seen before", position)
		} else {
			seen[hash] = true
		}
	}
}

func TestImport(t *testing.T) {
	notebook := newNotebook(t)
	const id = "3f0c5a52-9d7e-4b1a-8c3d-0123456789ab"
	created := time.Date(2019, 3, 4, 5, 6, 7, 8_000_000, time.FixedZone("", 3600))
	updated := created.Add(1000 * time.Hour)
	content := Content{Title: "Old note", Body: "[[Other]] #tag", Aliases: []string{"Older"}}
	note, err := notebook.Import(t.Context(), Owner(), Imported{ID: id, Created: created, Updated: updated, Content: content, Hidden: true})
	if must(t, note, err).ID != id || !note.Created.Equal(created) || !note.Updated.Equal(updated) || !note.Hidden || note.Body != content.Body {
		t.Errorf("got %+v", note)
	}
	requireHealthy(t, notebook)
	edited := edit(t, notebook, id, Change{Body: pointer("new")})
	if !edited.Created.Equal(created) || !edited.Updated.After(updated) {
		t.Errorf("after an edit: %+v", edited)
	}
	deleteNote(t, notebook, id)
	other := "4" + id[1:]
	for name, bad := range map[string]Imported{
		"an id in use":            {ID: id, Created: created, Updated: updated},
		"no id":                   {Created: created, Updated: updated},
		"an id in uppercase":      {ID: strings.ToUpper(other), Created: created, Updated: updated},
		"no dates":                {ID: other},
		"dates in disorder":       {ID: other, Created: updated, Updated: created},
		"before year 1":           {ID: other, Created: time.Date(0, 12, 31, 0, 0, 0, 0, time.UTC), Updated: updated},
		"in the future":           {ID: other, Created: created, Updated: time.Now().Add(clockDifference + time.Minute)},
		"after year 9999":         {ID: other, Created: created, Updated: time.Unix(1<<55, 0)},
		"deleted too early":       {ID: other, Created: created, Updated: updated, Deleted: updated.Add(-time.Second)},
		"deleted in the future":   {ID: other, Created: created, Updated: updated, Deleted: time.Now().Add(clockDifference + time.Minute)},
		"deleted after year 9999": {ID: other, Created: created, Updated: updated, Deleted: time.Unix(1<<55, 0)},
	} {
		bad.Content = Content{Title: "Another"}
		_, err := notebook.Import(t.Context(), Owner(), bad)
		requireError(t, name, err, ErrBadImport)
	}
	ahead := time.Now().Add(clockDifference / 2)
	_, err = notebook.Import(t.Context(), Owner(), Imported{ID: other, Created: ahead, Updated: ahead, Content: Content{Title: "Clock ahead"}})
	must(t, 0, err)
	requireHealthy(t, notebook)
	notebook.now = func() time.Time { return time.Date(12_000, 1, 1, 0, 0, 0, 0, time.UTC) }
	_, err = notebook.Import(t.Context(), Owner(), Imported{ID: "5" + id[1:], Created: created, Updated: notebook.now(), Content: Content{Title: "Wrong clock"}})
	requireError(t, "after year 9999 by a wrong clock", err, ErrBadImport)
}

func TestImportOfADeletedNote(t *testing.T) {
	notebook := newNotebook(t)
	live := createNote(t, notebook, "Plan", "")
	created := time.Date(2019, 3, 4, 5, 6, 7, 8_000_000, time.UTC)
	updated, deleted := created.Add(time.Hour), created.Add(48*time.Hour)
	const id = "3f0c5a52-9d7e-4b1a-8c3d-0123456789ab"
	content := Content{Title: "PLAN", Body: "buried #tag [[Nowhere]]", Aliases: []string{"Older"}}
	note, err := notebook.Import(t.Context(), Owner(), Imported{ID: id, Created: created, Updated: updated, Deleted: deleted, Content: content})
	if must(t, note, err).ID != id || !note.Created.Equal(created) || !note.Deleted.Equal(deleted) || !note.Updated.Equal(deleted) || note.Body != content.Body {
		t.Errorf("got %+v", note)
	}
	// Several deleted notes can have one title.
	twin, err := notebook.Import(t.Context(), Owner(), Imported{ID: "4" + id[1:], Created: created, Updated: updated, Deleted: updated, Content: content, Hidden: true})
	must(t, twin, err)
	requireHealthy(t, notebook)

	history := historyOf(t, notebook, Owner(), id)
	if len(history) != 1 || !history[0].Deleted || history[0].Author != authorImport || !history[0].Created.Equal(deleted) {
		t.Errorf("the note was live, or its history is wrong: %+v", history)
	}
	trash, err := notebook.Trash(t.Context(), Owner(), Page{})
	if must(t, trash, err).Total != 2 || trash.Notes[0].ID != id || !trash.Notes[0].Deleted.Equal(deleted) || !trash.Notes[1].Deleted.Equal(updated) {
		t.Errorf("the trash holds %+v", trash)
	}
	tags, err := notebook.Tags(t.Context(), Owner(), WholeList)
	if must(t, tags, err).Total != 0 || len(search(t, notebook, Owner(), "buried")) != 0 {
		t.Errorf("a deleted note is found: %+v", tags)
	}
	found, err := notebook.Resolve(t.Context(), Owner(), "plan")
	if must(t, found, err).ID != live.ID {
		t.Errorf("the title leads to %+v", found)
	}

	_, err = notebook.Restore(t.Context(), Owner(), id, note.RevisionID, "")
	requireError(t, "restoring onto a taken title", err, ErrTitleTaken)
	restored, err := notebook.Restore(t.Context(), Owner(), id, note.RevisionID, "Plan B")
	if must(t, restored, err).InTrash() || !restored.Created.Equal(created) || len(search(t, notebook, Owner(), "buried")) != 1 {
		t.Errorf("restored %+v", restored)
	}
	if err := notebook.Purge(t.Context(), Owner(), twin.ID, twin.RevisionID); err != nil {
		t.Fatal(err)
	}
	requireHealthy(t, notebook)
}

func TestTakenTitlesNameTheirNote(t *testing.T) {
	notebook := newNotebook(t)
	holder := createNote(t, notebook, "Plan", "")
	createAs(t, notebook, Owner(), Content{Title: "Secret"}, true)
	robot := Agent("robot", WriteAccess)
	_, err := notebook.Create(t.Context(), robot, Content{Title: "PLAN"}, false)
	var taken *TitleTakenError
	if !errors.As(err, &taken) || taken.HolderID != holder.ID || !errors.Is(err, ErrTitleTaken) {
		t.Errorf("got %v", err)
	}
	_, err = notebook.Create(t.Context(), robot, Content{Title: "Secret"}, false)
	must(t, 0, err)
}

func TestSizeLimits(t *testing.T) {
	notebook := newNotebook(t)
	largest := strings.Repeat(strings.Repeat("a", 1023)+"\n", MaxBodySize/1024)
	numbered := func(format string, count int) string {
		var text strings.Builder
		for number := range count {
			fmt.Fprintf(&text, format, number)
		}
		return text.String()
	}
	for name, body := range map[string]string{
		"links": strings.Repeat("[[a]] ", MaxEntries+1), "tags": numbered("#t%x ", MaxEntries+1),
		"attachments": numbered("attachment:%064x ", MaxEntries+1), "words": numbered("%x ", MaxWords+1),
		"lines": strings.Repeat("\r\n", MaxLines) + "x", "repeated words": strings.Repeat("a ", MaxTotalWords+1),
	} {
		_, err := notebook.Create(t.Context(), Owner(), Content{Title: name, Body: body}, false)
		requireError(t, name, err, ErrTooLong)
	}
	full := createNote(t, notebook, "As many as possible", strings.Repeat("[[a]] ", MaxEntries)+numbered("%x ", MaxWords-1)+strings.Repeat("\n", MaxLines))
	_, err := notebook.Edit(t.Context(), Owner(), full.ID, full.RevisionID, Change{Body: pointer("[[a]] " + full.Body)})
	requireError(t, "one more link", err, ErrTooLong)
	createNote(t, notebook, "As many words as possible", strings.Repeat("a ", MaxTotalWords))
	note := createNote(t, notebook, "Large", largest)
	_, appendErr := notebook.Append(t.Context(), Owner(), note.ID, "x")
	_, createErr := notebook.Create(t.Context(), Owner(), Content{Title: "Larger", Body: largest + "x"}, false)
	_, editErr := notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, Change{Title: pointer(strings.Repeat("t", MaxDetailsSize+1))})
	_, aliasErr := notebook.Create(t.Context(), Owner(), Content{Title: "Aliases", Aliases: strings.Fields(strings.Repeat("alias ", MaxDetailsSize/5))}, false)
	for action, err := range map[string]error{"append": appendErr, "create": createErr, "title": editErr, "aliases": aliasErr} {
		requireError(t, action, err, ErrTooLong)
	}
	if !strings.Contains(createErr.Error(), "10485761 bytes") || !strings.Contains(createErr.Error(), "10 MB") {
		t.Errorf("unclear: %v", createErr)
	}
	if got, err := notebook.Get(t.Context(), Owner(), note.ID); must(t, got, err).RevisionID != note.RevisionID {
		t.Error("a refused change was saved")
	}
}

// A change is checked again under the lock, because another program may have changed the note since it was read.
func TestLimitsWhenTheNoteChangesMeanwhile(t *testing.T) {
	notebook := newNotebook(t)
	for name, texts := range map[string][3]string{ // At the start, added by the other program, and added by this one.
		"links": {strings.Repeat("[[a]] ", MaxEntries-10), strings.Repeat("[[b]] ", 6), strings.Repeat("[[c]] ", 6)},
		"words": {strings.Repeat("a ", MaxTotalWords-10), strings.Repeat("b ", 6), strings.Repeat("c ", 6)},
		"size":  {strings.Repeat("a", MaxBodySize-10), "bbbbbb", "cccccc"},
	} {
		note := createNote(t, notebook, name, texts[0])
		var changed Note
		isFirst := true
		_, err := notebook.update(t.Context(), Agent("robot", AppendAccess), agentAppending, note.ID, func(_ *session, current Note) (state, error) {
			next := current.state()
			next.Body += texts[2]
			if !isFirst {
				return next, nil
			}
			isFirst = false
			var err error
			changed, err = notebook.Append(t.Context(), Owner(), note.ID, texts[1])
			return next, err
		})
		requireError(t, name, err, ErrTooLong)
		if after, err := notebook.Get(t.Context(), Owner(), note.ID); must(t, after, err).RevisionID != changed.RevisionID {
			t.Errorf("%s: the change was saved", name)
		}
	}
}

// A later version may lower a limit. A note over it must still go to the trash, come back and be hidden.
func TestNotesOverTheLimitsCanBeDeleted(t *testing.T) {
	notebook := newNotebook(t)
	content := Content{Title: strings.Repeat("t", MaxNameSize+1), Kind: KindNote, Body: strings.Repeat("[[a]]\n", MaxEntries+1) + strings.Repeat("\n", MaxLines)}
	var note Note
	err := notebook.write(t.Context(), Owner(), owner, func(s *session) (err error) {
		note, err = s.create(revision{noteID: newNoteID(s.now), created: s.now, noteCreated: s.now, author: authorOwner, state: state{Content: content}})
		return err
	})
	must(t, note, err)
	_, err = notebook.Append(t.Context(), Owner(), note.ID, "x")
	requireError(t, "append", err, ErrTooLong)
	note = edit(t, notebook, note.ID, Change{Hidden: pointer(true)})
	note = deleteNote(t, notebook, note.ID)
	note, err = notebook.Restore(t.Context(), Owner(), note.ID, note.RevisionID, "")
	must(t, note, err)
	note = deleteNote(t, notebook, note.ID)
	requireHealthy(t, notebook)
	must(t, 0, notebook.Purge(t.Context(), Owner(), note.ID, note.RevisionID))
}

// SQLite reads long names in full each time it compares them. A few of them from an agent must not make later saves so slow
// that other programs give up.
func TestLongNamesDoNotSlowDownSaves(t *testing.T) {
	for _, form := range []string{"[[n%d%s]] ", "#n%d%s "} {
		path, key := filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
		notebook := openNotebook(t, path, key, store.Create)
		other := openNotebook(t, path, key, store.Open)
		victim := createNote(t, notebook, "Victim", "")
		agent := Agent("robot", AppendAccess)
		var many strings.Builder
		for number := range MaxEntries {
			fmt.Fprintf(&many, form, number, "")
		}
		timeToSave := func(title string) time.Duration {
			started := time.Now()
			createAs(t, notebook, agent, Content{Title: title, Body: many.String()}, false)
			return time.Since(started)
		}
		before := timeToSave("Before")
		for number := range 8 {
			long := fmt.Sprintf(form, number, strings.Repeat("t", 1_000_000)) + fmt.Sprintf(form, number, strings.Repeat("t", MaxNameSize-10))
			createAs(t, notebook, agent, Content{Title: fmt.Sprint("Long ", number), Body: long}, false)
		}
		saved := make(chan time.Duration)
		go func() { saved <- timeToSave("After") }()
		longestWait := time.Duration(0)
		for after := time.Duration(0); after == 0; {
			started := time.Now()
			_, err := other.Append(t.Context(), Owner(), victim.ID, "important")
			must(t, 0, err)
			longestWait = max(longestWait, time.Since(started))
			select {
			case after = <-saved:
				t.Logf("%q: %v before, %v after, another program waited at most %v", form, before, after, longestWait)
				if after > 4*before+time.Second {
					t.Errorf("%q: a save took %v before and %v after", form, before, after)
				}
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
}

func TestRestoreUnderANewTitle(t *testing.T) {
	notebook := newNotebook(t)
	old := deleteNote(t, notebook, createNote(t, notebook, "Plan", "old").ID)
	createNote(t, notebook, "Plan", "new")
	_, err := notebook.Restore(t.Context(), Owner(), old.ID, old.RevisionID, "PLAN")
	requireError(t, "restoring under a taken title", err, ErrTitleTaken)
	restored, err := notebook.Restore(t.Context(), Owner(), old.ID, old.RevisionID, "Old plan")
	if must(t, restored, err).Title != "Old plan" || restored.InTrash() || restored.Body != "old" || !slices.Equal(restored.Aliases, []string{"Plan"}) {
		t.Errorf("got %+v", restored)
	}
	requireHealthy(t, notebook)
}

func TestRevertKeepsLaterTitles(t *testing.T) {
	notebook := newNotebook(t)
	first := createNote(t, notebook, "First", "")
	edit(t, notebook, first.ID, Change{Title: pointer("Second")})
	current := edit(t, notebook, first.ID, Change{Title: pointer("Third")})
	reverted, err := notebook.Revert(t.Context(), Owner(), first.ID, current.RevisionID, first.RevisionID)
	if must(t, reverted, err).Title != "First" || !slices.Equal(reverted.Aliases, []string{"Second", "Third"}) {
		t.Errorf("got title %q and aliases %q", reverted.Title, reverted.Aliases)
	}
	for _, title := range []string{"First", "Second", "Third"} {
		if found, err := notebook.Resolve(t.Context(), Owner(), title); must(t, found, err).ID != first.ID {
			t.Errorf("links to %s are broken", title)
		}
	}
}

// Another program must be able to save while a large note is read.
func TestReadingANoteDoesNotBlockOthers(t *testing.T) {
	notebook := newNotebook(t)
	slow := strings.Repeat("- ", deepestNesting) + "a\n" + strings.Repeat("\n", 490_000)
	started := time.Now()
	parseMarkdown(slow)
	parsing := time.Since(started)
	note := createNote(t, notebook, "Slow", "first")
	for _, action := range []struct {
		name   string
		change func() error
	}{
		{"create", func() error {
			_, err := notebook.Create(t.Context(), Owner(), Content{Title: "Slow too", Body: slow + "b"}, false)
			return err
		}},
		{"edit", func() error {
			_, err := notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, Change{Body: &slow})
			return err
		}},
		{"rebuild", func() error {
			// Only the large notes: many small ones are written in one go, which takes a while by itself.
			executeSQL(t, notebook, `DELETE FROM derived_versions WHERE note IN (SELECT number FROM notes WHERE title IN ('Slow', 'Slow too'))`)
			_, err := notebook.deriveOutdated(t.Context())
			return err
		}},
	} {
		name := action.name
		done := make(chan error)
		go func() { done <- action.change() }()
		longest := time.Duration(0)
		for number, isDone := 0, false; !isDone; number++ {
			started := time.Now()
			createNote(t, notebook, fmt.Sprint(name, number), "small")
			longest = max(longest, time.Since(started))
			select {
			case err := <-done:
				isDone = true
				must(t, 0, err)
			default:
			}
		}
		t.Logf("%s: reading takes %v, other saves waited at most %v", name, parsing, longest)
		// If reading blocked the other save, that save would wait for the whole reading. Writing the large note blocks it for a while too.
		if longest > parsing*3/4 {
			t.Errorf("%s: another save waited %v, while reading takes %v", name, longest, parsing)
		}
	}
}

func TestLinksOfANoteWithMany(t *testing.T) {
	notebook := newNotebook(t)
	var body strings.Builder
	for number := range MaxEntries - 1 {
		fmt.Fprintf(&body, "[[n%d]] ", number)
	}
	target := createNote(t, notebook, "N77", "")
	note := createNote(t, notebook, "Many", body.String()+"[[n77]]")
	started := time.Now()
	links, err := notebook.Links(t.Context(), Owner(), note.ID)
	elapsed := time.Since(started)
	if must(t, links, err); len(links) != MaxEntries || links[77].Note == nil || links[MaxEntries-1].Note == nil || links[77].Note.ID != target.ID || links[78].Note != nil {
		t.Errorf("%d links, %+v", len(links), links[77:79])
	}
	t.Logf("%v", elapsed)
	if elapsed > time.Second {
		t.Errorf("%d links took %v", MaxEntries, elapsed)
	}
}

func TestFindingNotesByName(t *testing.T) {
	notebook := newNotebook(t)
	insight := createAs(t, notebook, Owner(), Content{Title: "Core insight", Kind: KindEntity, Properties: aTopic}, false)
	createNote(t, notebook, "Été à Nîmes", "")
	createNote(t, notebook, "Unrelated", "")
	for wanted, want := range map[string][]string{
		"core insigth": {"Core insight"}, "insight": {"Core insight"}, "ete a nime": {"Été à Nîmes"}, "zzz": {}, "": {}, "\xff": {},
	} {
		if found, err := notebook.CloseTitles(t.Context(), Owner(), wanted); !slices.Equal(titles(must(t, found, err)), want) {
			t.Errorf("close to %q: got %q, want %q", wanted, titles(found), want)
		}
	}
	for number := range 7 {
		createNote(t, notebook, fmt.Sprint("Numbered ", number), "")
	}
	if found, err := notebook.CloseTitles(t.Context(), Owner(), "numbered 3"); len(must(t, found, err)) != 5 || found[0].Title != "Numbered 3" {
		t.Errorf("got %q", titles(found))
	}
	if kinds, err := notebook.Kinds(t.Context(), Owner(), WholeList); !slices.Equal(must(t, kinds, err).Items, []KindCount{{KindEntity, 1}, {KindInbox, 9}}) {
		t.Errorf("got %+v", kinds)
	}

	first := deleteNote(t, notebook, insight.ID)
	second := deleteNote(t, notebook, createNote(t, notebook, "CORE insight", "").ID)
	third := deleteNote(t, notebook, createAs(t, notebook, Owner(), Content{Title: "Other", Aliases: []string{"Core insight", "Nickname"}}, false).ID)
	for wanted, want := range map[string][]string{
		"core Insight": {second.ID, first.ID}, "nickname": {third.ID}, "Unrelated": {}, "absent": {},
	} {
		found, err := notebook.ResolveTrashed(t.Context(), Owner(), wanted)
		ids := []string{}
		for _, note := range must(t, found, err) {
			ids = append(ids, note.ID)
		}
		if slices.Sort(ids); !slices.Equal(ids, slices.Sorted(slices.Values(want))) {
			t.Errorf("%q in the trash: got %q", wanted, ids)
		}
	}
}

func TestCheckImportSavesNothing(t *testing.T) {
	notebook := newNotebook(t)
	good := Imported{ID: "00000000-0000-4000-8000-000000000001", Created: time.UnixMilli(1), Updated: time.UnixMilli(2), Content: Content{Title: "Good"}}
	if err := notebook.CheckImport(t.Context(), Owner(), good); err != nil {
		t.Error(err)
	}
	for name, test := range map[string]struct {
		change func(*Imported)
		want   error
	}{
		"id":     {func(note *Imported) { note.ID = "1" }, ErrBadImport},
		"dates":  {func(note *Imported) { note.Updated = time.UnixMilli(0) }, ErrBadImport},
		"future": {func(note *Imported) { note.Updated = time.Now().Add(time.Hour) }, ErrBadImport},
		"trash":  {func(note *Imported) { note.Deleted = time.UnixMilli(1) }, ErrBadImport},
		"title":  {func(note *Imported) { note.Content.Title = "a#b" }, ErrBadTitle},
		"kind":   {func(note *Imported) { note.Content.Kind = "My kind" }, ErrBadKind},
		"links":  {func(note *Imported) { note.Content.Body = strings.Repeat("[[a]] ", MaxEntries+1) }, ErrTooLong},
	} {
		note := good
		test.change(&note)
		checked := notebook.CheckImport(t.Context(), Owner(), note)
		_, imported := notebook.Import(t.Context(), Owner(), note)
		requireError(t, name, checked, test.want)
		if imported == nil || imported.Error() != checked.Error() {
			t.Errorf("%s: the check says %v, and the import %v", name, checked, imported)
		}
	}
	if list, err := notebook.List(t.Context(), Owner(), Filter{}, Page{}); must(t, list, err).Total != 0 {
		t.Errorf("%d notes were saved", list.Total)
	}
}
