package vault

import (
	"encoding/base64"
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
	"github.com/vcoeur/knoten/internal/store"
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
		content := notes.Content{Title: randomTitle(t, source, random), Body: randomText(random, 20), Kind: []string{"", "source", "my-kind"}[number%3],
			Properties: properties(t, randomObject(random, 2))}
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

type pythonVault struct {
	Files map[string]string
	Notes []struct {
		ID, Path, Filename, Family, Kind, Source, Body string
		Created, Updated                               time.Time
		Frontmatter                                    map[string]any
		Links                                          map[string]string
	}
	Trash []struct {
		ID, Filename string
		TrashPath    string    `json:"trash_path"`
		Created      time.Time `json:"created_at"`
	}
	Attachments []struct {
		Key  string `json:"storage_key"`
		Name string `json:"original_name"`
		Type string `json:"content_type"`
	}
}

var deletionDate = time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)

func loadPythonVault(t *testing.T) (vault pythonVault, folder string, index *store.PythonIndex) {
	t.Helper()
	text, err := os.ReadFile("testdata/python-vault.json")
	if err := json.Unmarshal(must(t, text, err), &vault); err != nil {
		t.Fatal(err)
	}
	folder = t.TempDir()
	files := map[string]string{}
	for name, encoded := range vault.Files {
		content, err := base64.StdEncoding.DecodeString(encoded)
		files[name] = string(must(t, content, err))
	}
	vault.Files = files
	if runtime.GOOS == "windows" {
		t.Skip("one title has a character that Windows refuses in file names")
	}
	writeFiles(t, folder, files)
	index = &store.PythonIndex{}
	for _, note := range vault.Notes {
		frontmatter, err := json.Marshal(note.Frontmatter)
		index.Notes = append(index.Notes, store.PythonNote{ID: note.ID, Path: note.Path, FileName: note.Filename, Frontmatter: string(must(t, frontmatter, err)),
			Permissions: "ALL", Created: note.Created, Updated: note.Updated, IsPlaceholder: note.Filename == "! Not readable"})
	}
	for _, note := range vault.Trash {
		index.Notes = append(index.Notes, store.PythonNote{ID: note.ID, Path: note.TrashPath, FileName: note.Filename, Frontmatter: "{}", Permissions: "ALL",
			IsDeleted: true, Deleted: deletionDate})
	}
	for _, attachment := range vault.Attachments {
		index.Attachments = append(index.Attachments, store.PythonAttachment{StoredName: attachment.Key, OriginalName: attachment.Name, MediaType: attachment.Type})
	}
	return vault, folder, index
}

func TestImportOfAPythonVault(t *testing.T) {
	vault, folder, index := loadPythonVault(t)
	kinds := map[string]string{"person": "person", "organization": "organization", "entity": "entity", "topic": "topic", "reference": "source", "literature": "literature",
		"day": "journal", "journal": "journal", "file": "file", "fleeting": "fleeting", "permanent": "note"}
	for name, options := range map[string]ImportOptions{"with the index": {Index: index}, "without the index": {}} {
		t.Run(name, func(t *testing.T) {
			notebook := newNotebook(t)
			dry := options
			dry.DryRun = true
			planned := importFolder(t, notebook, folder, dry)
			report := importFolder(t, notebook, folder, options)
			if planned.Links != report.Links || planned.Notes.Added != report.Notes.Added || !slices.Equal(planned.Changes, report.Changes) || !slices.Equal(planned.NotImported, report.NotImported) {
				t.Errorf("the dry run says\n%+v, and the import\n%+v", planned, report)
			}
			if report.Files != len(vault.Files) || report.Notes.Placeholders != 1 || report.Notes.Verified != report.Notes.Found-1 || report.Notes.InTrash != 2 || !report.IsComplete() {
				t.Errorf("%+v", report)
			}
			if len(report.NotImported) != 1 || !hasFinding(report.NotImported, "note/! Not readable.md", FindingPlaceholder) {
				t.Errorf("not imported: %+v", report.NotImported)
			}
			ids := map[string]string{} // The new id for each one of the Python version.
			hashes, picture := map[string]string{}, ""
			for _, attachment := range vault.Attachments {
				hash := hashOfText(vault.Files[".attachments/"+attachment.Key])
				hashes[attachment.Key] = hash
				if attachment.Type == "image/png" {
					picture = "attachment:" + hash
				}
				stored, err := notebook.Attachment(t.Context(), notes.Owner(), hash)
				must(t, stored, err)
				if options.Index != nil && (stored.Name != attachment.Name || stored.MediaType != attachment.Type) {
					t.Errorf("attachment %+v, want %+v", stored, attachment)
				}
				if options.Index == nil && !slices.Contains([]string{"A map.png", "Raw data.txt"}, stored.Name) {
					t.Errorf("attachment %+v", stored)
				}
			}
			for _, old := range vault.Notes {
				title := strings.NewReplacer("#", "-", "|", "-").Replace(old.Filename)
				found, err := notebook.Resolve(t.Context(), notes.Owner(), title)
				if old.Filename == "! Not readable" {
					if !errors.Is(err, notes.ErrNotFound) {
						t.Errorf("the placeholder became a note: %v", err)
					}
					continue
				}
				note, err := notebook.Get(t.Context(), notes.Owner(), must(t, found, err).ID)
				must(t, note, err)
				ids[old.ID] = note.ID
				if options.Index != nil && note.ID != old.ID {
					t.Errorf("%s has the id %s, want %s", title, note.ID, old.ID)
				}
				if note.Kind != kinds[old.Family] || !note.Created.Equal(old.Created) || !note.Updated.Equal(old.Updated) || note.Hidden || note.Title != title {
					t.Errorf("%s: %+v", title, note.Summary)
				}
				_, body, _ := splitFrontMatter(vault.Files[old.Path])
				body = strings.TrimPrefix(body, "\n")
				if strings.ReplaceAll(body, "\r\n", "\n") != old.Body {
					t.Fatalf("%s: the test reads the file in another way than the Python version", title)
				}
				if title == "! Uses files" {
					body = "![Key2026+ A map.png](" + picture + ") and ![Key2026+ A map.png|large](" + picture + "), [[Key2026+ A map.png]], `![[Key2026+ A map.png]]`.\n"
				}
				if note.Body != body {
					t.Errorf("%s has the text %q, want %q", title, note.Body, body)
				}
				want := map[string]any{}
				for key, value := range old.Frontmatter {
					want[key] = value
				}
				if old.Source != "" {
					want["source"] = old.Source
				}
				if old.Kind != old.Family {
					want["kind"] = old.Kind
				}
				if key, isFile := want["attachment"].(string); isFile {
					want["attachment"] = "attachment:" + hashes[key]
				}
				if title == "Key2026= A Book" && options.Index == nil { // The file does not tell these from numbers, or had them as text only.
					want["version"], want["nested"] = 1.10, "{'a': [1, 2]}"
				}
				wanted, err := json.Marshal(want)
				if got := note.Properties; got != properties(t, strings.Replace(string(must(t, wanted, err)), `"version":1.1,`, `"version":1.10,`, 1)) {
					t.Errorf("%s has the properties %s, want %s", title, got, wanted)
				}
			}
			for _, old := range vault.Notes {
				for target, wanted := range old.Links {
					found, err := notebook.Resolve(t.Context(), notes.Owner(), target)
					switch {
					// The Python version leaves a link open if its target was there first, so an open link may lead to a note now.
					case ids[wanted] == "" && !errors.Is(err, notes.ErrNotFound) && (err != nil || foldTitle(found.Title) != foldTitle(target)):
						t.Errorf("[[%s]] leads to %v, %v", target, found, err)
					case ids[wanted] != "" && found.ID != ids[wanted]:
						t.Errorf("[[%s]] leads to %v, want %s", target, found, ids[wanted])
					}
				}
			}
			for _, old := range vault.Trash {
				note, err := notebook.Get(t.Context(), notes.Owner(), old.ID)
				if must(t, note, err); !note.InTrash() || note.Title != old.Filename || !note.Created.Equal(old.Created) || options.Index != nil && !note.Deleted.Equal(deletionDate) {
					t.Errorf("%+v", note)
				}
			}
			if !hasFinding(report.Changes, "note/- C# and | pipes.md", FindingTitle) || !hasFinding(report.Changes, "note/! Links to a placeholder.md", FindingLinkLost) {
				t.Errorf("changes: %+v", report.Changes)
			}
			if want := (LinkCounts{Found: 11, LedBefore: 10, LeadAfter: 9}); report.Links != want {
				t.Errorf("links: %+v, want %+v", report.Links, want)
			}
			if again := importFolder(t, notebook, folder, options); again.Notes.Added+again.Attachments.Added != 0 || !again.IsComplete() || again.Notes.Present != report.Notes.Verified {
				t.Errorf("the second import: %+v %+v", again.Notes, again.Different)
			}
			if !maps.Equal(contents(t, folder), vault.Files) {
				t.Error("the import changed the vault")
			}
			// And through an export of the new version.
			next, exported := newNotebook(t), t.TempDir()
			export(t, notebook, exported, ExportOptions{})
			importFolder(t, next, exported, ImportOptions{})
			want := allNotes(t, notebook)
			maps.DeleteFunc(want, func(_ string, note notes.Note) bool { return note.InTrash() })
			requireSameNotes(t, allNotes(t, next), want)
		})
	}
	// Without the index first, and then with it: the notes have other ids, but they are there.
	notebook := newNotebook(t)
	first := importFolder(t, notebook, folder, ImportOptions{SkipTrash: true})
	second := importFolder(t, notebook, folder, ImportOptions{SkipTrash: true, Index: index})
	if first.Notes.TrashLeftOut != 2 || first.Notes.InTrash != 0 || first.Notes.Added != len(vault.Notes)-1 {
		t.Errorf("without the trash: %+v", first.Notes)
	}
	if message := messageOf(second.Different, "literature/Key2026= A Book.md", FindingDifferent); second.Notes.Added != 0 || second.Notes.Different != first.Notes.Added || !strings.Contains(message, "new, empty database") {
		t.Errorf("with the index after an import without it: %+v", second.Notes)
	}
}

func TestImportOfAnyFolder(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	taken := create(t, notebook, "Taken", "another text")
	files := map[string]string{
		"Plain.md":               "# Title\n\nSee [[Plain|me]], [[sub/Other]], [[Nowhere]] and ![[picture.png|100]].\n",
		"sub/Other.md":           "---\ntags: [a]\nkind: recipe\naliases: [Another name, \"Third\"]\ncreated: 2020-05-06\n---\n\nText [pdf](../files/a%20b.pdf#page=2 \"x\") [note](../Plain.md)\n[ref]: <../files/a b.pdf>\n",
		"sub/Plain.md":           "The same name.\r\n",
		"Taken.md":               "text",
		"Broken.md":              "---\na: [1\n---\ntext",
		"Twice.md":               "---\na: {b: 1, b: 2}\n---\ntext",
		"Rule.md":                "---\n\nA line first.\n\n---\n",
		"Comment.md":             "---\n# comment\na: 1\n---\ntext",
		"Latin.md":               "caf\xe9",
		"Mark.md":                "\ufefftext",
		"Mark2.md":               "\ufeff---\na: 1\n---\ntext",
		"Bad aliases.md":         "---\naliases: [\"a#b\"]\n---\ntext",
		"With id.md":             "---\nid: 01a2af23-c32c-7cf9-ba30-a47149ff8998\n---\ntext",
		"With id 2.md":           "---\nid: 01a2af23-c32c-7cf9-ba30-a47149ff8998\n---\ntext",
		"UPPER.MD":               "text",
		"Missing.md":             "![[gone.png]] and attachment:" + strings.Repeat("0", 64),
		"Issue #12.md":           "text",
		"files/a b.pdf":          "pdf",
		"files/picture.png":      "png",
		"files/unused.zip":       "zip",
		".obsidian/config.md":    "config",
		"node/! Looks Python.md": "text",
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
		"Plain":          "# Title\n\nSee [[Plain|me]], [[sub/Other]], [[Nowhere]] and ![picture.png|100](attachment:" + png + ").\n",
		"Other":          "\nText [pdf](attachment:" + pdf + "#page=2 \"x\") [note](../Plain.md)\n[ref]: <attachment:" + pdf + ">\n",
		"Plain (sub)":    "The same name.\r\n",
		"Broken":         files["Broken.md"],
		"Twice":          files["Twice.md"],
		"Rule":           files["Rule.md"],
		"Mark":           "\ufefftext",
		"Mark2":          "text",
		"UPPER":          "text",
		"Issue -12":      "text",
		"! Looks Python": "text",
	} {
		if note := get(title); note.Body != body {
			t.Errorf("%s has the text %q, want %q", title, note.Body, body)
		}
	}
	other := get("Another name")
	if other.Title != "Other" || other.Kind != "recipe" || other.Properties != properties(t, `{"created":"2020-05-06","tags":["a"]}`) ||
		!slices.Equal(other.Aliases, []string{"Another name", "Third"}) || !other.Created.Equal(time.Date(2020, 5, 6, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%+v", other)
	}
	if plain := get("Plain"); !plain.Updated.Equal(old) || !plain.Created.Equal(old) || plain.Kind != "note" {
		t.Errorf("%+v", plain.Summary)
	}
	if note := get("! Looks Python"); note.Kind != "note" {
		t.Errorf("%+v", note.Summary)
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
	head := "---\nkind: permanent\nfamily: permanent\ntitle: x\n"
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
		"Kind.md":  "---\nknoten: 1\nid: " + indexID("01") + "\ntitle: Kind\nkind: My kind\n---\n",
		"Year.md":  "---\nknoten: 1\nid: " + indexID("02") + "\ntitle: Year\ncreated: 0000-01-01T00:00:00Z\n---\n",
	})
	planned := importFolder(t, notebook, folder, ImportOptions{DryRun: true})
	if list, err := notebook.List(t.Context(), notes.Owner(), notes.Filter{}, notes.Page{}); must(t, list, err).Total != 0 {
		t.Errorf("the dry run added %+v", list)
	}
	report := importFolder(t, notebook, folder, ImportOptions{})
	if planned.Notes.Added != report.Notes.Added || !slices.Equal(planned.NotImported, report.NotImported) || !slices.Equal(planned.Changes, report.Changes) || planned.Links != report.Links || planned.IsComplete() {
		t.Errorf("the dry run says\n%+v, and the import\n%+v", planned, report)
	}
	for _, name := range []string{"Kind.md", "Year.md"} {
		if !hasFinding(report.NotImported, name, FindingRefused) {
			t.Errorf("%s was not refused", name)
		}
	}
	if report.Notes.Added != 2 || report.Notes.NotImported != 4 || !hasFinding(report.NotImported, "Links.md", FindingRefused) || !hasFinding(report.NotImported, "Big.md", FindingRefused) {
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
