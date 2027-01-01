package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

func TestAnExportImportedGivesTheSameNotes(t *testing.T) {
	source, folder := newNotebook(t), t.TempDir()
	random := newRandom(t)
	hash := attach(t, source, "naïve: name?.txt", "content")
	create(t, source, "Empty", "")
	create(t, source, "Front matter", "---\ntitle: [invalid\n---\nText")
	create(t, source, "Windows", "one\r\ntwo\r\n\r\n")
	create(t, source, "Blank lines", "\n\n\ntext\n\n\n")
	create(t, source, "Attachment", "![[naïve: name?.txt]] ![x](attachment:"+hash+") [y](Empty.md)")
	for number, text := range specialTexts {
		createFull(t, source, notes.Content{Title: fmt.Sprintf("Special %d ", number) + fmt.Sprintf("%.40q", strings.NewReplacer("|", "", "#", "").Replace(text)), Body: text, Properties: properties(t, `{"p":`+jsonText(text)+`}`)}, false)
	}
	for number := range 150 {
		content := notes.Content{Title: randomTitle(t, source, random), Body: randomText(random, 20), Kind: []string{"", notes.KindEntity, notes.KindNote}[number%3],
			Properties: withType(t, properties(t, randomObject(random, 2)), []string{"", "topic", "idea"}[number%3])}
		for range random.IntN(3) {
			content.Aliases = append(content.Aliases, randomTitle(t, source, random))
		}
		note, err := source.Create(t.Context(), notes.Owner(), content, number%4 == 0)
		if err != nil && !errors.Is(err, notes.ErrTitleTaken) {
			t.Fatal(err)
		}
		if err == nil && number%5 == 0 {
			edit(t, source, note.ID, notes.Change{Body: pointer(content.Body + "changed")})
		}
	}
	// With dates that are not from now.
	created := time.Date(1999, 12, 31, 23, 59, 59, 999e6, time.UTC)
	_, err := source.Import(t.Context(), notes.Owner(), notes.Imported{ID: "00000000-0000-0000-0000-000000000001", Created: created, Updated: created.Add(time.Millisecond), Content: notes.Content{Title: "Old"}})
	if err != nil {
		t.Fatal(err)
	}

	if report := export(t, source, folder, ExportOptions{IncludeHidden: true}); !report.IsComplete() {
		t.Fatalf("%+v", report)
	}
	before := contents(t, folder)
	target, want := newNotebook(t), allNotes(t, source)
	report := importFolder(t, target, folder, ImportOptions{DryRun: true})
	if report.Notes.Added != len(want) || len(allNotes(t, target)) != 0 {
		t.Errorf("a dry run: %+v", report.Notes)
	}
	report = importFolder(t, target, folder, ImportOptions{})
	if report.Notes.Verified != len(want) || !report.IsComplete() || len(report.NotImported) > 0 {
		t.Errorf("%+v", report)
	}
	for _, change := range report.Changes {
		if change.Kind != FindingAttachmentMissing {
			t.Errorf("changed: %+v", change)
		}
	}
	requireSameNotes(t, allNotes(t, target), want)
	attachment, err := target.Attachment(t.Context(), notes.Owner(), hash)
	if must(t, attachment, err).Name != "naïve: name?.txt" || attachment.MediaType != "text/plain" {
		t.Errorf("%+v", attachment)
	}
	again := importFolder(t, target, folder, ImportOptions{})
	if again.Notes.Present != len(want) || again.Notes.Added+again.Attachments.Added != 0 || !again.IsComplete() {
		t.Errorf("the second import: %+v", again.Notes)
	}
	if !maps.Equal(before, contents(t, folder)) {
		t.Error("the import changed the folder")
	}
	// The copy gives the same files.
	other := t.TempDir()
	export(t, target, other, ExportOptions{IncludeHidden: true})
	if !maps.Equal(before, contents(t, other)) {
		t.Error("an export of the copy has other files")
	}
}

// The folder has what is easily lost: line ends, empty lines, types of values, accents, and links with labels.
func TestAFolderAndAnExportOfItGiveTheSameNotes(t *testing.T) {
	folder := t.TempDir()
	files := map[string]string{
		"people/@ Ada Example.md": "Engineer at [[$ Example Corp]].\n",
		"$ Example Corp.md":       "See [[@ Ada Example#Life]] and [[@ Ada Example|her]].\n",
		"Key2026= A Book.md": "---\nkind: book\nyear: 2026\nedition: \"2026\"\nversion: 1.10\nzip: \"01234\"\nactive: false\nempty:\nauthors: [\"[[@ Ada Example]]\", \"Someone, Else\"]\n" +
			"nested: {a: [1, 2]}\nquote: \"She said \\\"yes\\\": \\\\o/ # really\"\nurl: https://example.org/#top\ncreated: \"2026-01-01T00:00:00Z\"\nupdated: \"2026-01-02T00:00:00Z\"\n---\n\nThe anchor.\n",
		"2026-04-15 Journal.md": "Wrote [[! A thought]].\r\nWith two kinds of line ends.\n",
		"- - a list.md":         "- item\n",
		"1984.md":               "A number as the title.\n",
		"! A thought.md":        "---\nThis body starts with a line.\n---\n\n\n\nIt has empty lines.\n\n\n",
		"! Empty.md":            "",
		"! été.md":              "Accents: é ü 漢字 😀. See [[! ÉTÉ]].\n",
		"Uses files.md":         "![[A map.png]] and ![[A map.png|large]], [[A map.png]], `![[A map.png]]`.\n",
		"files/A map.png":       "\x89PNG\r\n\x1a\n invented picture \x00\xff",
	}
	writeFiles(t, folder, files)
	notebook := newNotebook(t)
	planned := importFolder(t, notebook, folder, ImportOptions{DryRun: true})
	report := importTwice(t, notebook, folder, ImportOptions{})
	if want := (LinkCounts{Found: 5, LedBefore: 5, LeadAfter: 5}); report.Links != want || planned.Links != want {
		t.Errorf("links: %+v and %+v, want %+v", planned.Links, report.Links, want)
	}
	if !report.IsComplete() || report.Notes.Verified != 10 || len(report.NotImported)+len(report.Warnings) != 0 {
		t.Errorf("%+v", report)
	}
	picture := "attachment:" + hashOfText(files["files/A map.png"])
	for name, content := range files {
		title := strings.TrimSuffix(filepath.Base(name), noteExtension)
		switch title {
		case "A map.png":
			continue
		case "Key2026= A Book":
			content = "\nThe anchor.\n"
		case "Uses files":
			content = "![A map.png](" + picture + ") and ![A map.png|large](" + picture + "), [A map.png](" + picture + "), `![[A map.png]]`.\n"
		}
		if note := noteTitled(t, notebook, title); note.Title != title || note.Body != content {
			t.Errorf("%q has the text %q, want %q", note.Title, note.Body, content)
		}
	}
	book := noteTitled(t, notebook, "Key2026= A Book")
	want := `{"old-kind":"book","year":2026,"edition":"2026","version":1.10,"zip":"01234","active":false,"empty":null,"authors":["[[@ Ada Example]]","Someone, Else"],"nested":{"a":[1,2]},` +
		`"quote":"She said \"yes\": \\o/ # really","url":"https://example.org/#top","created":"2026-01-01T00:00:00Z","updated":"2026-01-02T00:00:00Z"}`
	if book.Kind != notes.KindInbox || !strings.Contains(messageOf(report.Changes, "Key2026= A Book.md", FindingInbox), `"book"`) || book.Properties != properties(t, want) || !book.Created.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) || !book.Updated.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", book)
	}
	if !maps.Equal(contents(t, folder), files) {
		t.Error("the import changed the folder")
	}
	next, exported := newNotebook(t), t.TempDir()
	export(t, notebook, exported, ExportOptions{})
	importFolder(t, next, exported, ImportOptions{})
	requireSameNotes(t, allNotes(t, next), allNotes(t, notebook))
}

func TestNotesInTheTrashOfAFolder(t *testing.T) {
	folder := t.TempDir()
	writeFiles(t, folder, map[string]string{
		"A.md": "live", ".trash/A.md": "deleted", ".trash/sub/A.md": "deleted too", ".trash/B.md": exportedFile("01", "Of an export", "", "text"),
		"Links.md": "[[A]] [[Of an export]]",
	})
	notebook := newNotebook(t)
	before := time.Now().Add(-time.Second)
	report := importTwice(t, notebook, folder, ImportOptions{})
	if report.Notes.Found != 5 || report.Notes.InTrash != 3 || report.Notes.Verified != 5 || !report.IsComplete() || report.Links != (LinkCounts{Found: 2, LedBefore: 1, LeadAfter: 1}) {
		t.Errorf("%+v", report)
	}
	deleted := map[string]bool{}
	for _, note := range allNotes(t, notebook) {
		if !note.InTrash() {
			continue
		}
		deleted[note.Title+": "+note.Body] = true
		if note.Deleted.Before(before) || note.Deleted.After(time.Now()) {
			t.Errorf("%s was deleted on %v", note.Title, note.Deleted)
		}
	}
	if len(deleted) != 3 || !deleted["A: deleted"] || !deleted["A: deleted too"] || !deleted["Of an export: text"] {
		t.Errorf("in the trash: %v", deleted)
	}
	if note, err := notebook.Get(t.Context(), notes.Owner(), testID("01")); must(t, note, err).Body != "text" {
		t.Errorf("%+v", note)
	}
	skipping := importTwice(t, newNotebook(t), folder, ImportOptions{SkipTrash: true})
	if skipping.Notes.InTrash != 0 || skipping.Notes.TrashLeftOut != 3 || skipping.Notes.Added != 2 || !skipping.IsComplete() {
		t.Errorf("without the trash: %+v", skipping.Notes)
	}
}

func TestANoteThatWasDeletedAfterItsImportStaysLive(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	content := "---\nid: " + testID("01") + "\n---\ntext"
	writeFiles(t, folder, map[string]string{"A.md": content})
	importFolder(t, notebook, folder, ImportOptions{})
	writeFiles(t, folder, map[string]string{".trash/A.md": content})
	if err := os.Remove(filepath.Join(folder, "A.md")); err != nil {
		t.Fatal(err)
	}
	report := importFolder(t, notebook, folder, ImportOptions{})
	if note := noteTitled(t, notebook, "A"); note.InTrash() || !strings.Contains(messageOf(report.Different, ".trash/A.md", FindingDifferent), "It is deleted in the folder, and not here") || report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestTwoNotesWhoseNamesDifferOnlyInHowAccentsAreStored(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS takes these names for one")
	}
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"\u00e9.md": "one", "e\u0301.md": "two"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	bodies := map[string]bool{}
	for _, note := range allNotes(t, notebook) {
		bodies[note.Body] = true
	}
	if report.Notes.Verified != 2 || !bodies["one"] || !bodies["two"] {
		t.Errorf("%+v %v", report, bodies)
	}
}

// Only an export gives these keys a meaning of its own. Elsewhere, kind and the dates count, and everything else is a property.
func TestPropertiesOfOtherPrograms(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"Oak.md": "---\nkind: permanent\nfamily: permanent\ntitle: Another\npermissions: NONE\nattachment: a.pdf\ncreated: \"2026-01-01T00:00:00Z\"\n---\ntext",
	})
	report := importTwice(t, notebook, folder, ImportOptions{})
	note := noteTitled(t, notebook, "Oak")
	want := properties(t, `{"old-kind":"permanent","family":"permanent","title":"Another","permissions":"NONE","attachment":"a.pdf","created":"2026-01-01T00:00:00Z"}`)
	if note.Properties != want || note.Kind != notes.KindInbox || !hasFinding(report.Changes, "Oak.md", FindingInbox) || note.Hidden || !note.Created.Equal(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)) || !report.IsComplete() {
		t.Errorf("%+v, %+v", note, report)
	}
}

// withType adds a type, so that the note fits the schema.
func withType(t *testing.T, given notes.Properties, typeName string) notes.Properties {
	t.Helper()
	if typeName == "" {
		return given
	}
	changed, err := given.With(map[string]json.RawMessage{"type": json.RawMessage(jsonText(typeName))}, nil)
	return must(t, changed, err)
}

// A note that fits keeps its kind, whatever the order of the files. One that does not is in the inbox, with the reason in the report.
func TestNotesThatDoNotFitGoToTheInbox(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"A quote.md":  "---\nkind: literature\nsource: \"[[Cosmos]]\"\n---\nIt says so.",
		"Cosmos.md":   "---\nkind: source\ntype: book\nauthors: \"[[Kim|K.]]\"\n---\n",
		"Kim.md":      "---\nkind: entity\ntype: person\n---\n",
		"A remark.md": "---\nkind: literature\nsource: \"[[Page]]\"\n---\nIt says more.",
		"Page.md":     "---\nkind: source\ntype: web\nurl: example.org\n---\n",
		"Schema.md":   "---\nkind: schema\ntoday: idea\n---\n",
		"Loose.md":    "Without a kind.",
	})
	planned := importFolder(t, notebook, folder, ImportOptions{DryRun: true})
	report := importTwice(t, notebook, folder, ImportOptions{})
	if !report.IsComplete() || !slices.Equal(planned.Changes, report.Changes) || !maps.Equal(planned.Kinds, report.Kinds) {
		t.Errorf("the dry run says\n%+v, and the import\n%+v", planned, report)
	}
	for title, want := range map[string]struct{ kind, reason string }{"A quote": {notes.KindLiterature, ""}, "Cosmos": {notes.KindSource, ""}, "Kim": {notes.KindEntity, ""},
		"A remark": {notes.KindInbox, `"[[Page]]"`}, "Page": {notes.KindInbox, `"example.org"`}, "Schema": {notes.KindInbox, `"schema"`}, "Loose": {notes.KindInbox, ""}} {
		message := messageOf(report.Changes, title+".md", FindingInbox)
		if note := noteTitled(t, notebook, title); note.Kind != want.kind || (message == "") != (want.reason == "") || !strings.Contains(message, want.reason) {
			t.Errorf("%s has the kind %s, and the report says %q", title, note.Kind, message)
		}
	}
	if schema, _, err := notebook.Schema(t.Context(), notes.Owner()); must(t, schema, err).Today != "journal" {
		t.Error("an import changed the schema")
	}

	// The schema stays out of an export.
	exported := t.TempDir()
	export(t, notebook, exported, ExportOptions{IncludeHidden: true})
	for name, content := range contents(t, exported) {
		if strings.Contains(content, notes.SchemaID) {
			t.Errorf("%s has the schema", name)
		}
	}
}

// The inbox would otherwise lose the kind for good. importTwice also proves that the second import changes nothing.
func TestTheKindOfANoteForTheInboxIsKept(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"Kim.md":   "---\nkind: person\n---\n",
		"Same.md":  "---\nkind: person\nold-kind: person\n---\n",
		"Taken.md": "---\nkind: person\nold-kind: [mine]\nold-kind-2: 5\n---\n",
		"Loose.md": "---\nold-kind: mine\n---\n",
		"Code.md":  "---\nkind: person\ncommit: 5e10384\n---\n", // A number that is too large for Go.
	})
	importTwice(t, notebook, folder, ImportOptions{})
	for title, want := range map[string]string{"Kim": `{"old-kind":"person"}`, "Same": `{"old-kind":"person"}`, "Loose": `{"old-kind":"mine"}`,
		"Code": `{"commit":5e10384,"old-kind":"person"}`, "Taken": `{"old-kind":["mine"],"old-kind-2":5,"old-kind-3":"person"}`} {
		if note := noteTitled(t, notebook, title); note.Properties.String() != want || note.Kind != notes.KindInbox {
			t.Errorf("%s has the kind %s and %s, want %s", title, note.Kind, note.Properties, want)
		}
	}

	// A type that the schema gets later moves no note out of the inbox, and is no difference either.
	writeFiles(t, folder, map[string]string{"Page.md": "---\nkind: source\ntype: comic\n---\n"})
	importFolder(t, notebook, folder, ImportOptions{})
	schema, revisionID, err := notebook.Schema(t.Context(), notes.Owner())
	must(t, schema, err).Types["comic"] = notes.TypeRule{Kind: notes.KindSource}
	_, err = notebook.SaveSchema(t.Context(), notes.Owner(), revisionID, schema)
	must(t, 0, err)
	if report := importFolder(t, notebook, folder, ImportOptions{}); report.Notes.Present != 6 || report.Notes.Different != 0 {
		t.Errorf("after a change of the schema: %+v", report)
	}
}

// The dry run must say what the import will say.
func TestAFileWithTheIDOfTheSchema(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"A.md": "---\nknoten: 1\nid: " + notes.SchemaID + "\ntitle: A\nkind: note\ntype: idea\n---\ntext", "B.md": "text"})
	planned, err := Import(t.Context(), notebook, notes.Owner(), folder, ImportOptions{DryRun: true})
	must(t, 0, err)
	report, err := Import(t.Context(), notebook, notes.Owner(), folder, ImportOptions{})
	must(t, 0, err)
	if len(report.NotImported) != 1 || report.Notes.Added != 1 || planned.Notes.Added != 1 || !slices.Equal(planned.NotImported, report.NotImported) ||
		!slices.Equal(planned.Changes, report.Changes) {
		t.Errorf("the dry run says\n%+v, and the import\n%+v", planned, report)
	}
}

func TestImportOfAnyFolder(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	taken := create(t, notebook, "Taken", "another text")
	files := map[string]string{
		"Plain.md":              "# Title\n\nSee [[Plain|me]], [[sub/Other]], [[Nowhere]] and ![[picture.png|100]].\n",
		"sub/Other.md":          "---\ntags: [a]\nkind: recipe\naliases: [Another name, \"Third\"]\ncreated: 2020-05-06\n---\n\nText [pdf](../files/a%20b.pdf#page=2 \"x\") [note](../Plain.md)\n[ref]: <../files/a b.pdf>\n",
		"sub/Plain.md":          "The same name.\r\n",
		"Taken.md":              "text",
		"Broken.md":             "---\na: [1\n---\ntext",
		"Twice.md":              "---\na: {b: 1, b: 2}\n---\ntext",
		"Rule.md":               "---\n\nA line first.\n\n---\n",
		"Comment.md":            "---\n# comment\na: 1\n---\ntext",
		"Latin.md":              "caf\xe9",
		"Mark.md":               "\ufefftext",
		"Mark2.md":              "\ufeff---\na: 1\n---\ntext",
		"Bad aliases.md":        "---\naliases: [\"a#b\"]\n---\ntext",
		"With id.md":            "---\nid: 01a2af23-c32c-7cf9-ba30-a47149ff8998\n---\ntext",
		"With id 2.md":          "---\nid: 01a2af23-c32c-7cf9-ba30-a47149ff8998\n---\ntext",
		"UPPER.MD":              "text",
		"Missing.md":            "![[gone.png]] and attachment:" + strings.Repeat("0", 64),
		"Issue #12.md":          "text",
		"files/a b.pdf":         "pdf",
		"files/picture.png":     "png",
		"files/unused.zip":      "zip",
		".obsidian/config.md":   "config",
		"node/! With a mark.md": "text",
	}
	writeFiles(t, folder, files)
	old := time.Date(2021, 2, 3, 4, 5, 6, 789e6, time.UTC)
	if err := os.Chtimes(filepath.Join(folder, "Plain.md"), old, old); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("/etc", filepath.Join(folder, "link.md")); err != nil {
			t.Fatal(err)
		}
	}
	report := importFolder(t, notebook, folder, ImportOptions{})
	get := func(title string) notes.Note {
		t.Helper()
		found, err := notebook.Resolve(t.Context(), notes.Owner(), title)
		note, err := notebook.Get(t.Context(), notes.Owner(), must(t, found, err).ID)
		return must(t, note, err)
	}
	pdf, png := hashOfText("pdf"), hashOfText("png")
	for title, body := range map[string]string{
		"Plain":         "# Title\n\nSee [[Plain|me]], [[sub/Other]], [[Nowhere]] and ![picture.png|100](attachment:" + png + ").\n",
		"Other":         "\nText [pdf](attachment:" + pdf + "#page=2 \"x\") [note](../Plain.md)\n[ref]: <attachment:" + pdf + ">\n",
		"Plain (sub)":   "The same name.\r\n",
		"Broken":        files["Broken.md"],
		"Twice":         files["Twice.md"],
		"Rule":          files["Rule.md"],
		"Mark":          "\ufefftext",
		"Mark2":         "text",
		"UPPER":         "text",
		"Issue -12":     "text",
		"! With a mark": "text",
	} {
		if note := get(title); note.Body != body {
			t.Errorf("%s has the text %q, want %q", title, note.Body, body)
		}
	}
	other := get("Another name")
	if other.Title != "Other" || other.Kind != notes.KindInbox || other.Properties != properties(t, `{"old-kind":"recipe","created":"2020-05-06","tags":["a"]}`) ||
		!slices.Equal(other.Aliases, []string{"Another name", "Third"}) || !other.Created.Equal(time.Date(2020, 5, 6, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", other)
	}
	if plain := get("Plain"); !plain.Updated.Equal(old) || !plain.Created.Equal(old) || plain.Kind != notes.KindInbox {
		t.Errorf("%+v", plain.Summary)
	}
	if get("Taken").ID != taken.ID {
		t.Error("the link to the note that was there leads elsewhere")
	}
	for _, want := range []struct {
		findings   []Finding
		file, kind string
	}{
		{report.NotImported, "Latin.md", FindingUnreadable},
		{report.NotImported, "files/unused.zip", FindingUnusedFile},
		{report.NotImported, ".obsidian/", FindingSkipped},
		{report.Changes, "sub/Plain.md", FindingTitle},
		{report.Changes, "Taken.md", FindingTitle},
		{report.Changes, "Issue #12.md", FindingTitle},
		{report.Changes, "Broken.md", FindingProperties},
		{report.Changes, "Twice.md", FindingProperties},
		{report.Changes, "Comment.md", FindingProperties},
		{report.Changes, "Bad aliases.md", FindingAlias},
		{report.Changes, "With id.md", FindingID},
		{report.Changes, "Missing.md", FindingAttachmentMissing},
		{report.Changes, "Plain.md", FindingLinkToAttachment},
		{report.Changes, "Plain.md", FindingLinkLost},
		{report.Changes, "sub/Other.md", FindingLinkToAttachment},
		{report.Changes, "sub/Other.md", FindingLinkKept},
		{report.Changes, "sub/Other.md", FindingInbox},
	} {
		if !hasFinding(want.findings, want.file, want.kind) {
			t.Errorf("no finding %s for %s", want.kind, want.file)
		}
	}
	if report.Notes.NotImported != 1 || report.IsComplete() || report.Attachments.Missing != 2 || report.Attachments.Added != 2 {
		t.Errorf("%+v %+v", report.Notes, report.Attachments)
	}
	if again := importFolder(t, notebook, folder, ImportOptions{}); again.Notes.Added+again.Notes.Different != 0 || again.Notes.Present != report.Notes.Added {
		t.Errorf("the second import: %+v %+v", again.Notes, again.Different)
	}
	for name, content := range files {
		if contents(t, folder)[name] != content {
			t.Errorf("%s was changed", name)
		}
	}
	// A note that was changed since then stays, and a file that was changed since then does not replace its note.
	edit(t, notebook, get("Rule").ID, notes.Change{Body: pointer("mine")})
	writeFiles(t, folder, map[string]string{"UPPER.MD": "new text"})
	again := importFolder(t, notebook, folder, ImportOptions{})
	if again.Notes.Different != 2 || !hasFinding(again.Different, "Rule.md", FindingDifferent) || !hasFinding(again.Different, "UPPER.MD", FindingDifferent) || again.IsComplete() {
		t.Errorf("%+v %+v", again.Notes, again.Different)
	}
	if get("Rule").Body != "mine" || get("UPPER").Body != "text" {
		t.Error("a note was replaced")
	}
}

func TestAnExportThatWasChangedByHand(t *testing.T) {
	source, folder := newNotebook(t), t.TempDir()
	hash := attach(t, source, "a?.txt", "content")
	first := create(t, source, "First", "attachment:"+hash)
	create(t, source, "Second", "text")
	create(t, source, "Third", "text")
	export(t, source, folder, ExportOptions{})
	files := contents(t, folder)
	if err := errors.Join(os.Remove(filepath.Join(folder, "Third.md")), os.RemoveAll(filepath.Join(folder, ownFolder))); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, folder, map[string]string{
		"First.md":        strings.Replace(files["First.md"], "title: First", "title: First again\nadded: 1.0", 1),
		"Copy.md":         files["First.md"],
		"Second.md":       strings.ReplaceAll(files["Second.md"], "\n", "\r\n"),
		"Added.md":        "added",
		"Bad date.md":     strings.Replace(files["Third.md"], "created: \"", "created: \"never", 1),
		"Later format.md": strings.Replace(files["Third.md"], "knoten: 1", "knoten: 2", 1),
	})
	notebook := newNotebook(t)
	report := importFolder(t, notebook, folder, ImportOptions{})
	all := allNotes(t, notebook)
	if note := all[first.ID]; len(all) != 4 || note.Title != "First" { // Copy.md comes first in the alphabet.
		t.Errorf("%d notes, %+v", len(all), note)
	}
	if !hasFinding(report.Changes, "First.md", FindingID) || !hasFinding(report.NotImported, "Bad date.md", FindingUnreadable) || !hasFinding(report.NotImported, "Later format.md", FindingUnreadable) {
		t.Errorf("%+v", report)
	}
	attachment, err := notebook.Attachment(t.Context(), notes.Owner(), hash)
	if must(t, attachment, err).Name != "a-.txt" { // The list with the real name is gone.
		t.Errorf("%+v", attachment)
	}
}

func TestDatesOfAnImport(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	head := "---\ntags: [x]\n"
	writeFiles(t, folder, map[string]string{
		"! Future.md":   head + "created: \"2026-01-01T00:00:00Z\"\nupdated: \"2999-01-01T00:00:00Z\"\n---\n\n",
		"! Backward.md": head + "created: \"2026-01-02T00:00:00Z\"\nupdated: \"2026-01-01T00:00:00Z\"\n---\n\n",
		"! Bad.md":      head + "created: yesterday\nupdated: \"2026-01-01T00:00:00+02:00\"\n---\n\n",
	})
	report := importFolder(t, notebook, folder, ImportOptions{})
	for _, name := range []string{"! Future.md", "! Backward.md", "! Bad.md"} {
		if !hasFinding(report.Changes, name, FindingDate) {
			t.Errorf("%s: no change reported", name)
		}
	}
	if report.Notes.Verified != 3 {
		t.Errorf("%+v", report)
	}
	if again := importFolder(t, notebook, folder, ImportOptions{}); again.Notes.Present != 3 {
		t.Errorf("%+v %+v", again.Notes, again.Different)
	}
}

func TestImportRefusals(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"Good.md":  "text",
		"Links.md": strings.Repeat("[[a]] ", notes.MaxEntries+1),
		"Big.md":   strings.Repeat("a", notes.MaxBodySize+1),
		"Leads.md": "[[Links]] [[Good]]",
		"Kind.md":  "---\nknoten: 1\nid: " + testID("01") + "\ntitle: Kind\nkind: My kind\n---\n",
		"Year.md":  "---\nknoten: 1\nid: " + testID("02") + "\ntitle: Year\ncreated: 0000-01-01T00:00:00Z\n---\n",
	})
	planned := importFolder(t, notebook, folder, ImportOptions{DryRun: true})
	if list, err := notebook.List(t.Context(), notes.Owner(), notes.Filter{}, notes.Page{}); must(t, list, err).Total != 0 {
		t.Errorf("the dry run added %+v", list)
	}
	report := importFolder(t, notebook, folder, ImportOptions{})
	if planned.Notes.Added != report.Notes.Added || !slices.Equal(planned.NotImported, report.NotImported) || !slices.Equal(planned.Changes, report.Changes) || planned.Links != report.Links || planned.IsComplete() {
		t.Errorf("the dry run says\n%+v, and the import\n%+v", planned, report)
	}
	if !hasFinding(report.Changes, "Kind.md", FindingInbox) || !hasFinding(report.NotImported, "Year.md", FindingRefused) {
		t.Errorf("%+v", report)
	}
	if report.Notes.Added != 3 || report.Notes.NotImported != 3 || !hasFinding(report.NotImported, "Links.md", FindingRefused) || !hasFinding(report.NotImported, "Big.md", FindingRefused) {
		t.Errorf("%+v", report)
	}
	if _, err := Import(t.Context(), notebook, notes.Owner(), filepath.Join(folder, "none"), ImportOptions{}); !errors.Is(err, ErrNotFolder) || !IsUserError(err) {
		t.Error(err)
	}
	if _, err := Import(t.Context(), notebook, notes.Agent("scribe", notes.WriteAccess), folder, ImportOptions{}); !errors.Is(err, notes.ErrForbidden) {
		t.Error(err)
	}
	text, err := json.Marshal(report)
	if must(t, text, err); !strings.Contains(string(text), `"not_imported":[{"file":"Big.md","kind":"refused"`) {
		t.Errorf("%.300s", text)
	}
}
