package vault

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func indexID(number string) string { return "0199aaaa-0000-4000-8000-0000000000" + number }

func known(number, path, fileName string) store.PythonNote {
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return store.PythonNote{ID: indexID(number), Path: path, FileName: fileName, Frontmatter: "{}", Permissions: "ALL", Created: date, Updated: date}
}

func TestWhatOnlyTheIndexKnows(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	knotenKey := strings.Replace(pythonHead, "title: T", "title: T\nknoten: 1\nid: abc", 1)
	placeholder := pythonHead + placeholderText + "\n"
	writeFiles(t, folder, map[string]string{
		"note/! None.md": pythonHead, "note/! List.md": pythonHead, "note/! Read.md": pythonHead, "note/! Append.md": pythonHead, "note/! Write.md": knotenKey,
		"note/! Unsent.md": pythonHead, "note/! Refused.md": pythonHead, "note/! Closed.md": placeholder, "note/! Not closed.md": pythonHead + "a text",
		"note/! Slash/es.md": pythonHead, "note/! New.md": pythonHead, "note/! e\u0301.md": pythonHead, ".attachments/a.png": "png",
		".trash/note/! Gone." + indexID("20") + ".md": pythonHead + "gone\n",
		"note/! Picture.md":                           strings.Replace(pythonHead, "title: T", "title: T\nattachment: a.png", 1),
	})
	index := store.PythonIndex{Attachments: []store.PythonAttachment{{StoredName: "a.png", OriginalName: "a\tb.png", MediaType: "image/png"}, {StoredName: "gone.png", OriginalName: "Gone.png"}}}
	add := func(number, path, fileName string, change func(*store.PythonNote)) {
		note := known(number, path, fileName)
		if change != nil {
			change(&note)
		}
		index.Notes = append(index.Notes, note)
	}
	for number, permission := range map[string]string{"01": "None", "02": "List", "03": "Read", "04": "Append", "05": "Write"} {
		add(number, "note/! "+permission+".md", "! "+permission, func(note *store.PythonNote) { note.Permissions = strings.ToUpper(permission) })
	}
	add("06", "note/! Unsent.md", "! Unsent", func(note *store.PythonNote) { note.IsUnsent = true })
	add("07", "note/! Refused.md", "! Refused", func(note *store.PythonNote) { note.IsUnsent, note.IsRejected = true, true })
	add("08", "note/! Closed.md", "! Closed", func(note *store.PythonNote) { note.IsPlaceholder, note.Permissions = true, "LIST" })
	add("09", "note/! Not closed.md", "! Not closed", func(note *store.PythonNote) { note.IsPlaceholder = true })
	add("10", "note/! Slash/es.md", "! Slash/es", nil)
	add("11", "note/! \u00e9.md", "! \u00e9", nil)
	add("12", "note/! Lost.md", "! Lost", nil)
	add("13", "note/! Picture.md", "! Picture", func(note *store.PythonNote) { note.Frontmatter = `{"attachment":"a.png"}` })
	add("20", ".trash/note/! Gone."+indexID("20")+".md", "! Gone", func(note *store.PythonNote) { note.IsDeleted, note.Deleted = true, deletionDate })

	report := importTwice(t, notebook, folder, ImportOptions{Index: &index})
	for number, wantHidden := range map[string]bool{"01": true, "02": true, "03": false, "04": false, "05": false, "06": false, "07": false, "10": false, "11": false, "13": false} {
		note, err := notebook.Get(t.Context(), notes.Owner(), indexID(number))
		if must(t, note, err); note.Hidden != wantHidden {
			t.Errorf("%s: hidden is %v", note.Title, note.Hidden)
		}
	}
	gone, err := notebook.Get(t.Context(), notes.Owner(), indexID("20"))
	if must(t, gone, err); !gone.Deleted.Equal(deletionDate) {
		t.Errorf("deleted on %v", gone.Deleted)
	}
	if noteTitled(t, notebook, "! Write").Properties != properties(t, `{"id":"abc","knoten":1,"title":"T"}`) {
		t.Errorf("%s", noteTitled(t, notebook, "! Write").Properties)
	}
	if noteTitled(t, notebook, "! Slash/es").ID != indexID("10") {
		t.Error("the note with a slash has another id")
	}
	for _, want := range []struct {
		findings   []Finding
		file, kind string
	}{
		{report.Changes, "note/! None.md", FindingHidden}, {report.Changes, "note/! List.md", FindingHidden},
		{report.Warnings, "note/! Read.md", FindingPermission}, {report.Warnings, "note/! Append.md", FindingPermission},
		{report.Warnings, "note/! Unsent.md", FindingUnsent}, {report.Warnings, "note/! Refused.md", FindingUnsent},
		{report.NotImported, "note/! Closed.md", FindingPlaceholder}, {report.NotImported, "note/! Not closed.md", FindingRefused},
		{report.NotImported, "note/! Lost.md", FindingMissingFile}, {report.NotImported, ".attachments/gone.png", FindingMissingFile},
		{report.Changes, "note/! New.md", FindingNotInIndex}, {report.Changes, ".attachments/a.png", FindingAttachmentName},
	} {
		if !hasFinding(want.findings, want.file, want.kind) {
			t.Errorf("no finding %s for %s", want.kind, want.file)
		}
	}
	if len(report.Warnings) != 4 || hasFinding(report.Changes, "note/! Closed.md", FindingHidden) || report.Notes.MissingFiles != 1 || report.IsComplete() || !report.PythonIndex {
		t.Errorf("%+v", report)
	}
	if skipping := importFolder(t, newNotebook(t), folder, ImportOptions{Index: &index, SkipTrash: true}); skipping.Notes.InTrash != 0 || skipping.Notes.TrashLeftOut != 1 {
		t.Errorf("%+v", skipping.Notes)
	}
}

func TestUnsentMeansNothingWithoutAServer(t *testing.T) {
	folder := t.TempDir()
	writeFiles(t, folder, map[string]string{"note/! A.md": pythonHead})
	note := known("01", "note/! A.md", "! A")
	note.IsUnsent = true
	deleted := known("02", ".trash/note/! B."+indexID("02")+".md", "! B")
	deleted.IsDeleted = true
	writeFiles(t, folder, map[string]string{"files/2026-01-01+ a.png.md": pythonHead})
	uploaded := known("04", "files/2026-01-01+ a.png.md", "2026-01-01+ a.png") // The Python version marks it as sent in every vault.
	report := importFolder(t, newNotebook(t), folder, ImportOptions{Index: &store.PythonIndex{Notes: []store.PythonNote{note, deleted, uploaded}}})
	if len(report.Warnings) != 0 || !hasFinding(report.NotImported, deleted.Path, FindingMissingFile) {
		t.Errorf("%+v", report)
	}
	// Only a server gives placeholders.
	placeholder := known("03", "note/! C.md", "! C")
	placeholder.IsPlaceholder, placeholder.IsUnsent = true, true
	report = importFolder(t, newNotebook(t), folder, ImportOptions{Index: &store.PythonIndex{Notes: []store.PythonNote{note, placeholder}}})
	if len(report.Warnings) != 1 || !hasFinding(report.Warnings, ".", FindingUnsent) || !hasFinding(report.NotImported, "note/! C.md", FindingPlaceholder) || !report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestTheIndexGivesTheTypesOfValues(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	lines := "year: 2026\nalive: true\nempty: \nplain: text\nlist: [1, a]\nother: old\nonly_file: 1\nobject: \"{'a': None, 'b': [\\\"it's\\\", 1, True]}\"\nspaces: \"{'a': 'bc'}\"\n"
	writeFiles(t, folder, map[string]string{"note/! A.md": strings.Replace(pythonHead, "title: T\n", "title: A\n"+lines, 1), "note/! B.md": pythonHead})
	a, b := known("01", "note/! A.md", "! A"), known("02", "note/! B.md", "! B")
	a.Frontmatter = `{"year":"2026","alive":"true","empty":"","plain":"text","list":["1","a"],"other":"new","only_index":2,"object":{"a":null,"b":["it's",1,true]},"spaces":{"a":"b c"},"title":"mine"}`
	a.Updated = a.Updated.Add(time.Hour)
	b.Frontmatter = "damaged"
	report := importTwice(t, notebook, folder, ImportOptions{Index: &store.PythonIndex{Notes: []store.PythonNote{a, b}}})
	want := properties(t, `{"year":"2026","alive":"true","empty":"","plain":"text","list":["1","a"],"other":"old","only_file":1,"object":{"a":null,"b":["it's",1,true]},"spaces":"{'a': 'bc'}","title":"mine"}`)
	note := noteTitled(t, notebook, "! A")
	if note.Properties != want || !note.Updated.Equal(b.Updated) {
		t.Errorf("%s, %v", note.Properties, note.Updated)
	}
	if message := messageOf(report.Changes, "note/! A.md", FindingValueType); !strings.HasSuffix(message, ": alive, empty, list, object, year") {
		t.Errorf("%q", message)
	}
	differences := ""
	for _, change := range report.Changes {
		if change.Kind == FindingIndexDiffers {
			differences += change.File + " " + change.Message + "\n"
		}
	}
	for _, part := range []string{`A.md the property other: the file has "old", which is used, and the index "new"`, "A.md the property only_index is not in the file", "A.md the property spaces", "A.md the property title", "A.md updated is", "B.md the index has properties that cannot be read"} {
		if !strings.Contains(differences, part) {
			t.Errorf("%q is not in\n%s", part, differences)
		}
	}
	if strings.Count(differences, "\n") != 6 {
		t.Errorf("%s", differences)
	}
}

func TestAnIndexOfAnotherVaultIsRefused(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"note/! A.md": pythonHead})
	index := store.PythonIndex{Notes: []store.PythonNote{known("01", "note/! A.md", "! A"), known("02", "note/! B.md", "! B"), known("03", "../../outside.md", "x"), known("04", "note/! C.md", "! C")}}
	if _, err := Import(t.Context(), notebook, notes.Owner(), folder, ImportOptions{Index: &index}); !errors.Is(err, ErrOtherIndex) || !IsUserError(err) {
		t.Error(err)
	}
}

func TestANoteThatWasDeletedAfterItsImportStaysLive(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	live, trashed := "note/! A.md", ".trash/note/! A."+indexID("01")+".md"
	writeFiles(t, folder, map[string]string{live: pythonHead + "x\n"})
	importFolder(t, notebook, folder, ImportOptions{Index: &store.PythonIndex{Notes: []store.PythonNote{known("01", live, "! A")}}})
	writeFiles(t, folder, map[string]string{trashed: pythonHead + "x\n"})
	if err := os.Remove(filepath.Join(folder, live)); err != nil {
		t.Fatal(err)
	}
	report := importFolder(t, notebook, folder, ImportOptions{})
	if note := noteTitled(t, notebook, "! A"); note.InTrash() || !strings.Contains(messageOf(report.Different, trashed, FindingDifferent), "It is deleted in the folder, and not here") || report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestADeletionDateThatCannotBeTrue(t *testing.T) {
	folder := t.TempDir()
	path := ".trash/note/! A." + indexID("01") + ".md"
	writeFiles(t, folder, map[string]string{path: pythonHead + "x\n", "note/! B.md": pythonHead})
	for _, date := range []time.Time{time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)} {
		note := known("01", path, "! A")
		note.IsDeleted, note.Deleted = true, date
		report := importTwice(t, newNotebook(t), folder, ImportOptions{Index: &store.PythonIndex{Notes: []store.PythonNote{note, known("02", "note/! B.md", "! B")}}})
		if !hasFinding(report.Changes, path, FindingDate) || report.Notes.InTrash != 1 || !report.IsComplete() {
			t.Errorf("%+v", report)
		}
	}
}

func TestTwoNotesWhoseNamesDifferOnlyInHowAccentsAreStored(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS takes these names for one")
	}
	notebook, folder := newNotebook(t), t.TempDir()
	composed, decomposed := "note/! \u00e9.md", "note/! e\u0301.md"
	writeFiles(t, folder, map[string]string{composed: pythonHead + "one", decomposed: pythonHead + "two"})
	index := store.PythonIndex{Notes: []store.PythonNote{known("02", decomposed, "! e\u0301"), known("01", composed, "! \u00e9")}}
	importTwice(t, notebook, folder, ImportOptions{Index: &index})
	for number, body := range map[string]string{"01": "one", "02": "two"} {
		note, err := notebook.Get(t.Context(), notes.Owner(), indexID(number))
		if must(t, note, err).Body != body {
			t.Errorf("%+v", note)
		}
	}
	if err := os.Remove(filepath.Join(folder, decomposed)); err != nil {
		t.Fatal(err)
	}
	if report := importFolder(t, newNotebook(t), folder, ImportOptions{Index: &index}); !hasFinding(report.NotImported, decomposed, FindingMissingFile) {
		t.Errorf("%+v", report)
	}
}

// withText is a note in the index whose file has a text.
func withText(note store.PythonNote, text string) store.PythonNote {
	note.TextHash = hashOfText(text)
	return note
}

func TestAnIndexIsKnownByItsTexts(t *testing.T) {
	folder := t.TempDir()
	files := map[string]string{"note/! Mine.md": pythonHead + "mine\n", "note/! Windows.md": strings.ReplaceAll(pythonHead+"two\nlines\n", "\n", "\r\n")}
	other, own := store.PythonIndex{}, store.PythonIndex{}
	for _, day := range []string{"01", "02", "03", "04"} { // Every vault has notes for the same days, and some are empty.
		path := "journal/2026-01/2026-01-" + day + ".md"
		files[path] = pythonHead + "my day " + day + "\n"
		if day == "04" {
			files[path] = pythonHead + "\n"
		}
		_, text, _ := strings.Cut(files[path], pythonHead)
		own.Notes = append(own.Notes, withText(known(day, path, "2026-01-"+day), text))
		if day != "04" {
			text = "another day " + day + "\n"
		}
		other.Notes = append(other.Notes, withText(known("1"+day[1:], path, "2026-01-"+day), text))
	}
	writeFiles(t, folder, files)
	own.Notes = append(own.Notes, withText(known("05", "note/! Windows.md", "! Windows"), "two\nlines\n"), withText(known("06", "gone/! A.md", "! A"), "a"), withText(known("07", "gone/! B.md", "! B"), "b"), withText(known("08", "gone/! C.md", "! C"), "c"), withText(known("09", "gone/! D.md", "! D"), "d"))
	_, err := Import(t.Context(), newNotebook(t), notes.Owner(), folder, ImportOptions{Index: &other})
	if !errors.Is(err, ErrOtherIndex) || !strings.Contains(err.Error(), "3 different texts that it knows, 0 are here") {
		t.Errorf("another vault: %v", err)
	}
	if err := CheckIndex(t.Context(), folder, own); err != nil { // 4 of 8 texts, one of them with other line ends.
		t.Error(err)
	}
	own.Notes = append(own.Notes, withText(known("10", "gone/! E.md", "! E"), "e"))
	if err := CheckIndex(t.Context(), folder, own); !errors.Is(err, ErrOtherIndex) {
		t.Errorf("4 of 9 texts: %v", err)
	} else if !strings.Contains(err.Error(), "`knoten reindex`") || !strings.Contains(err.Error(), "removes the entries of moved files") {
		t.Errorf("the message does not say what to do: %v", err)
	}
	if err := CheckIndex(t.Context(), folder, store.PythonIndex{}); !errors.Is(err, ErrOtherIndex) {
		t.Errorf("an empty index: %v", err)
	}
}

// The id comes from the index if the file is surely that of the note. privacy_test.go tests who can read it.
func TestTheFileOfANoteWasMoved(t *testing.T) {
	idLine := func(number string) string { return "---\nid: " + indexID(number) + "\n---\n" }
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"note/! Open.md":          pythonHead + "open\n",
		"note/old/! Moved.md":     pythonHead + "secret\n",
		"note/! New name.md":      pythonHead + "renamed\n",
		"note/old/! HTTP/2.md":    pythonHead + "slash\n",
		"note/old/! By id.md":     idLine("05") + "all new",
		"note/old/! Changed.md":   pythonHead + "changed and moved\n",
		"note/! Copied.md":        pythonHead + "copied\n",
		"note/old/! Copied 2.md":  pythonHead + "copied\n",
		"note/old/! Twin a.md":    pythonHead + "twin\n",
		"note/old/! Twin b.md":    pythonHead + "twin\n",
		"note/old/! Empty.md":     pythonHead + "\n",
		"note/old/! Read only.md": pythonHead + "read only\n",
	})
	index := store.PythonIndex{Notes: []store.PythonNote{withText(known("01", "note/! Open.md", "! Open"), "open\n")}}
	add := func(number, name, text string) {
		note := withText(known(number, "note/"+name+".md", name), text)
		note.Permissions = "NONE"
		index.Notes = append(index.Notes, note)
	}
	add("02", "! Moved", "secret\n")
	add("03", "! Old name", "renamed\n")
	add("04", "! HTTP/2", "slash\n")
	add("05", "! By id", "old text\n")
	add("06", "! Changed", "before\n")
	add("07", "! Copied", "copied\n")
	add("08", "! Twin", "twin\n")
	add("09", "! Empty", "\n")
	add("10", "! Read only", "read only\n")
	index.Notes[len(index.Notes)-1].Permissions = "READ"
	report := importTwice(t, notebook, folder, ImportOptions{Index: &index})
	for title, number := range map[string]string{"! Moved": "02", "! New name": "03", "! HTTP/2": "04", "! By id": "05", "! Copied": "07"} {
		if note := noteTitled(t, notebook, title); !note.Hidden || note.ID != indexID(number) {
			t.Errorf("%s: %+v", title, note.Summary)
		}
	}
	for _, name := range []string{"note/! Changed.md", "note/! Twin.md", "note/! Empty.md"} {
		if !strings.Contains(messageOf(report.NotImported, name, FindingMissingFile), "the permission NONE") {
			t.Errorf("%s: %+v", name, report.NotImported)
		}
	}
	if !hasFinding(report.Warnings, "note/! Changed.md", FindingPrivateNote) || !hasFinding(report.Warnings, "note/old/! Read only.md", FindingPermission) || len(report.Warnings) != 2 || report.IsComplete() || report.Notes.MissingFiles != 3 {
		t.Errorf("%+v", report)
	}
	if !hasFinding(report.Changes, "note/old/! Moved.md", FindingIndexDiffers) {
		t.Errorf("%+v", report.Changes)
	}
}

func TestAnImportWithoutTheIndexAndThenWithIt(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"note/! Same.md": pythonHead + "same\n", "note/! Changed.md": pythonHead + "before\n"})
	importFolder(t, notebook, folder, ImportOptions{})
	ids := []string{noteTitled(t, notebook, "! Same").ID, noteTitled(t, notebook, "! Changed").ID}
	writeFiles(t, folder, map[string]string{"note/! Changed.md": pythonHead + "after\n"})
	index := store.PythonIndex{Notes: []store.PythonNote{withText(known("01", "note/! Same.md", "! Same"), "same\n"), withText(known("02", "note/! Changed.md", "! Changed"), "before\n")}}
	index.Notes[0].Permissions = "NONE"
	report := importFolder(t, notebook, folder, ImportOptions{Index: &index})
	if message := messageOf(report.Different, "note/! Same.md", FindingDifferent); !strings.Contains(message, "AGENTS CAN READ IT here") {
		t.Errorf("a private note that is there already: %q", message)
	}
	for position, name := range []string{"note/! Same.md", "note/! Changed.md"} {
		message := messageOf(report.Different, name, FindingDifferent)
		if !strings.Contains(message, ids[position]+" here, "+indexID("0"+string(rune('1'+position)))) || !strings.Contains(message, "new, empty database") {
			t.Errorf("%s: %q", name, message)
		}
	}
	if report.Notes.Added != 0 || report.Notes.Different != 2 || report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestAComposedNameLeavesTheEntryOfAnotherFile(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS takes these names for one")
	}
	notebook, folder := newNotebook(t), t.TempDir()
	composed, decomposed := "note/! \u00e9.md", "note/! e\u0301.md"
	writeFiles(t, folder, map[string]string{composed: pythonHead + "one\n", decomposed: pythonHead + "two\n"})
	index := store.PythonIndex{Notes: []store.PythonNote{withText(known("01", composed, "! \u00e9"), "one\n")}}
	report := importTwice(t, notebook, folder, ImportOptions{Index: &index})
	note, err := notebook.Get(t.Context(), notes.Owner(), indexID("01"))
	if must(t, note, err).Body != "one\n" || !hasFinding(report.Changes, decomposed, FindingNotInIndex) || hasFinding(report.Changes, decomposed, FindingID) {
		t.Errorf("%+v, %+v", note, report.Changes)
	}
}

// An export has the texts of the Python vault that it came from, but its files say all about their notes.
func TestTheIndexLeavesTheFilesOfAnExportAlone(t *testing.T) {
	exported := func(number, title, text string) string {
		return "---\nknoten: 1\nid: " + indexID(number) + "\ntitle: " + title + "\nkind: person\n---\n\n" + text
	}
	folder := t.TempDir()
	writeFiles(t, folder, map[string]string{"One.md": exported("01", "One", "one\n"), "Two.md": exported("12", "Two", "two\n")})
	index := store.PythonIndex{Notes: []store.PythonNote{withText(known("01", "note/! One.md", "! One"), "one\n"), withText(known("02", "note/! Two.md", "! Two"), "two\n")}}
	if err := CheckIndex(t.Context(), folder, index); !errors.Is(err, ErrOtherIndex) {
		t.Errorf("an export: %v", err)
	}
	// Beside files of the Python version, the index is used, but not for them.
	index.Notes = append(index.Notes, withText(known("03", "note/! Three.md", "! Three"), "three\n"), withText(known("04", "note/! Four.md", "! Four"), "four\n"))
	writeFiles(t, folder, map[string]string{"note/! Three.md": pythonHead + "three\n", "note/! Four.md": pythonHead + "four\n"})
	notebook := newNotebook(t)
	importFolder(t, notebook, folder, ImportOptions{Index: &index})
	for title, number := range map[string]string{"One": "01", "Two": "12", "! Three": "03"} {
		if note := noteTitled(t, notebook, title); note.ID != indexID(number) || title != "! Three" && (note.Kind != "person" || note.Properties.String() != "{}") {
			t.Errorf("%s: %+v", title, note)
		}
	}
}
