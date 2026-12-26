package vault

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// exportedFile is a file as `knoten export` writes it.
func exportedFile(number, title, more, text string) string {
	return "---\nknoten: 1\nid: " + indexID(number) + "\ntitle: \"" + title + "\"\nkind: note\n" + more + "---\n\n" + text
}

// A note that agents could not read must not become readable without a word, whatever happened to its file.
func TestWhatAgentsCannotReadAfterAnImport(t *testing.T) {
	const secret, secretFile = "secret\n", pythonHead + "secret\n"
	private := withText(known("01", "note/! Private.md", "! Private"), secret)
	private.Permissions = "NONE"
	public := withText(known("02", "note/! Public.md", "! Public"), "open\n")
	twin := withText(known("03", "note/! Twin.md", "! Twin"), secret)
	twin.Permissions = "LIST"
	sameText := withText(known("04", "note/! Same.md", "! Same"), secret)
	inTrash := private
	inTrash.Path, inTrash.IsDeleted, inTrash.Deleted = ".trash/note/! Private."+private.ID+".md", true, deletionDate
	blank := withText(private, "\n")
	withMark := withText(private, "\ufeff"+secretFile)
	withEmptyLine, withEmptyLines := withText(private, "\nsecret\n"), withText(private, "\n\n\nsecret\n")
	idLine := "---\nid: " + private.ID + "\n---\n"

	for name, test := range map[string]struct {
		files            map[string]string
		index            []store.PythonNote
		skipTrash        bool
		hidden, readable string            // Titles, with commas.
		findings         map[string]string // The kind that must be there for a file.
		isIncomplete     bool
	}{
		"in its place": {files: map[string]string{"note/! Private.md": secretFile, "note/! Public.md": pythonHead + "open\n"}, index: []store.PythonNote{private, public},
			hidden: "! Private", readable: "! Public", findings: map[string]string{"note/! Private.md": FindingHidden}},
		"edited": {files: map[string]string{"note/! Private.md": pythonHead + "edited\n"}, index: []store.PythonNote{private},
			hidden: "! Private", findings: map[string]string{"note/! Private.md": FindingPrivateNote}},
		"moved": {files: map[string]string{"note/old/! Private.md": secretFile}, index: []store.PythonNote{private},
			hidden: "! Private", findings: map[string]string{"note/old/! Private.md": FindingHidden}},
		"moved over another note": {files: map[string]string{"note/! Public.md": secretFile}, index: []store.PythonNote{private, public},
			hidden: "! Public", findings: map[string]string{"note/! Public.md": FindingHiddenToBeSafe}, isIncomplete: true},
		"copied": {files: map[string]string{"note/! Private.md": secretFile, "note/! Copy.md": secretFile}, index: []store.PythonNote{private},
			hidden: "! Private,! Copy", findings: map[string]string{"note/! Copy.md": FindingHiddenToBeSafe}},
		"copied as plain text": {files: map[string]string{"note/! Private.md": secretFile, "Copy.md": "\ufeffsecret", "Copy 2.md": "---\na: 1\n---\r\nsecret\r\n"}, index: []store.PythonNote{private},
			hidden: "! Private,Copy,Copy 2", findings: map[string]string{"Copy.md": FindingHiddenToBeSafe, "Copy 2.md": FindingHiddenToBeSafe}},
		"copied over another note": {files: map[string]string{"note/! Private.md": secretFile, "note/! Public.md": secretFile}, index: []store.PythonNote{private, public},
			hidden: "! Private,! Public", findings: map[string]string{"note/! Public.md": FindingHiddenToBeSafe}},
		"exchanged with another note": {files: map[string]string{"note/! Private.md": pythonHead + "open\n", "note/! Public.md": secretFile}, index: []store.PythonNote{private, public},
			hidden: "! Private,! Public", findings: map[string]string{"note/! Private.md": FindingHidden, "note/! Public.md": FindingHiddenToBeSafe}},
		"exchanged and edited": {files: map[string]string{"note/! Private.md": pythonHead + "open\n", "note/! Public.md": pythonHead + "secret, edited\n"}, index: []store.PythonNote{private, public},
			hidden: "! Private", readable: "! Public", findings: map[string]string{"note/! Private.md": FindingPrivateNote}},
		"moved and edited": {files: map[string]string{"note/old/! Private.md": pythonHead + "secret, edited\n"}, index: []store.PythonNote{private},
			readable: "! Private", findings: map[string]string{"note/! Private.md": FindingPrivateNote}, isIncomplete: true},
		"deleted": {index: []store.PythonNote{private}, findings: map[string]string{"note/! Private.md": FindingPrivateNote}, isIncomplete: true},
		"in the trash": {files: map[string]string{inTrash.Path: secretFile}, index: []store.PythonNote{inTrash},
			hidden: "! Private", findings: map[string]string{inTrash.Path: FindingHidden}},
		"taken out of the trash":               {files: map[string]string{"note/! Private.md": secretFile}, index: []store.PythonNote{inTrash}, hidden: "! Private"},
		"only in the trash, which is left out": {files: map[string]string{inTrash.Path: secretFile}, index: []store.PythonNote{inTrash}, skipTrash: true},
		"copied out of the trash, which is left out": {files: map[string]string{inTrash.Path: secretFile, "note/! Copy.md": secretFile}, index: []store.PythonNote{inTrash}, skipTrash: true,
			hidden: "! Copy", findings: map[string]string{"note/! Copy.md": FindingHiddenToBeSafe}},
		"taken out of the trash and edited": {files: map[string]string{"note/! Private.md": pythonHead + "edited\n"}, index: []store.PythonNote{inTrash}, skipTrash: true,
			readable: "! Private", findings: map[string]string{inTrash.Path: FindingPrivateNote}, isIncomplete: true},
		"moved to the trash, which is left out": {files: map[string]string{inTrash.Path: secretFile}, index: []store.PythonNote{private}, skipTrash: true,
			findings: map[string]string{"note/! Private.md": FindingPrivateNote}, isIncomplete: true},
		"exported, and put in its old place":                                 {files: map[string]string{"note/! Private.md": exportedFile("01", "! Private", "hidden: true\n", "changed since\n")}, index: []store.PythonNote{private}, hidden: "! Private"},
		"hidden since then, exported, and put in the place of a public note": {files: map[string]string{"note/! Public.md": exportedFile("02", "! Public", "hidden: true\n", "open\n")}, index: []store.PythonNote{public}, hidden: "! Public"},
		"exported with another id": {files: map[string]string{"note/! Private.md": exportedFile("50", "! Private", "", secret)}, index: []store.PythonNote{private},
			hidden: "! Private", findings: map[string]string{"note/! Private.md": FindingHiddenToBeSafe}, isIncomplete: true},
		"exported when it was readable": {files: map[string]string{"! Private.md": exportedFile("01", "! Private", "", "changed since\n")}, index: []store.PythonNote{private},
			hidden: "! Private", findings: map[string]string{"! Private.md": FindingHiddenToBeSafe}},
		"exported, and damaged by hand": {files: map[string]string{"note/! Private.md": secretFile, "Copy.md": exportedFile("01", "! Private", "hidden: true\nbroken: [\n", "changed since\n")}, index: []store.PythonNote{private},
			hidden: "! Private,Copy", findings: map[string]string{"Copy.md": FindingHiddenToBeSafe}},
		"two private notes with one text": {files: map[string]string{"note/! Private.md": secretFile, "note/! Twin.md": secretFile}, index: []store.PythonNote{private, twin}, hidden: "! Private,! Twin"},
		"two private notes with one text, both moved": {files: map[string]string{"note/old/! Private.md": secretFile, "note/old/! Twin.md": secretFile}, index: []store.PythonNote{private, twin},
			hidden: "! Private,! Twin", findings: map[string]string{"note/old/! Private.md": FindingHiddenToBeSafe, "note/old/! Twin.md": FindingHiddenToBeSafe}, isIncomplete: true},
		"a public note with the same text": {files: map[string]string{"note/! Private.md": secretFile, "note/! Same.md": secretFile}, index: []store.PythonNote{private, sameText},
			hidden: "! Private,! Same", findings: map[string]string{"note/! Same.md": FindingHiddenToBeSafe}},
		"two files with its id": {files: map[string]string{"note/a/! One.md": idLine + "one", "note/! Two.md": idLine + "two"}, index: []store.PythonNote{private}, hidden: "! One,! Two"},
		"without a text": {files: map[string]string{"note/! Private.md": pythonHead + "\n", "note/! Public.md": pythonHead + "\n", "Empty.md": " \n"}, index: []store.PythonNote{blank, withText(public, "\n")},
			hidden: "! Private", readable: "! Public,Empty"},
		"copied with its byte order mark": {files: map[string]string{"note/! Private.md": "\ufeff" + secretFile, "note/! Copy.md": "\ufeff" + secretFile, "Windows.md": strings.ReplaceAll("\ufeff"+secretFile, "\n", "\r\n"), "Mark.md": "\ufeff"}, index: []store.PythonNote{withMark},
			hidden: "! Private,! Copy,Windows", readable: "Mark", findings: map[string]string{"note/! Copy.md": FindingHiddenToBeSafe, "Windows.md": FindingHiddenToBeSafe}},
		"copied without the empty line at its start": {files: map[string]string{"note/! Private.md": pythonHead + "\nsecret\n", "Copy.md": "---\na: 1\n---\n\nsecret\n", "Copy 2.md": "secret", "Copy 3.md": "\n\n\nsecret\n"}, index: []store.PythonNote{withEmptyLine},
			hidden: "! Private,Copy,Copy 2", readable: "Copy 3", findings: map[string]string{"Copy.md": FindingHiddenToBeSafe, "Copy 2.md": FindingHiddenToBeSafe}},
		"copied without one of the empty lines at its start": {files: map[string]string{"note/! Private.md": pythonHead + "\n\n\nsecret\n", "Copy.md": "---\na: 1\n---\n\n\n\nsecret\n"}, index: []store.PythonNote{withEmptyLines},
			hidden: "! Private,Copy", findings: map[string]string{"Copy.md": FindingHiddenToBeSafe}},
	} {
		t.Run(name, func(t *testing.T) {
			notebook, folder := newNotebook(t), t.TempDir()
			index := store.PythonIndex{Notes: slices.Clone(test.index)}
			for _, number := range []string{"91", "92", "93"} { // They show that the index fits.
				writeFiles(t, folder, map[string]string{"note/! " + number + ".md": pythonHead + number + "\n"})
				index.Notes = append(index.Notes, withText(known(number, "note/! "+number+".md", "! "+number), number+"\n"))
			}
			writeFiles(t, folder, test.files)
			report := importTwice(t, notebook, folder, ImportOptions{Index: &index, SkipTrash: test.skipTrash})
			byTitle := map[string]notes.Note{}
			for _, note := range allNotes(t, notebook) {
				byTitle[note.Title] = note
			}
			if len(byTitle) != 3+len(titlesIn(test.hidden))+len(titlesIn(test.readable)) {
				t.Errorf("%d notes", len(byTitle))
			}
			agent := notes.Agent("scribe", notes.WriteAccess)
			for _, title := range titlesIn(test.hidden) {
				if _, err := notebook.Get(t.Context(), agent, byTitle[title].ID); !byTitle[title].Hidden || !errors.Is(err, notes.ErrNotFound) {
					t.Errorf("agents can read %s: %v", title, err)
				}
			}
			for _, title := range titlesIn(test.readable) {
				if _, err := notebook.Get(t.Context(), agent, byTitle[title].ID); err != nil {
					t.Errorf("agents cannot read %s: %v", title, err)
				}
			}
			for file, kind := range test.findings {
				if !hasFinding(slices.Concat(report.Changes, report.Warnings), file, kind) {
					t.Errorf("no finding %s for %s in %+v %+v", kind, file, report.Changes, report.Warnings)
				}
			}
			if report.IsComplete() == test.isIncomplete {
				t.Errorf("complete is %v: %+v", report.IsComplete(), report)
			}
		})
	}
}

// A note stays hidden if someone damaged the lines around its properties, and the report says that they were not read.
func TestAHiddenNoteWithADamagedHeader(t *testing.T) {
	hidden := exportedFile("01", "Real title", "hidden: true\n", "secret\n")
	readable := exportedFile("01", "Real title", "", "open\n")
	for name, damage := range map[string]func(string) string{
		"an empty line before it":   func(file string) string { return "\n" + file },
		"a space after the first":   func(file string) string { return strings.Replace(file, "---\n", "--- \n", 1) },
		"a space after the second":  func(file string) string { return strings.Replace(file, "\n---\n", "\n--- \n", 1) },
		"a space, and a later line": func(file string) string { return strings.Replace(file, "\n---\n", "\n--- \n", 1) + "\n---\nmore\n" },
		"no second one":             func(file string) string { return strings.Replace(file, "\n---\n", "\n", 1) },
		"no first one":              func(file string) string { return strings.TrimPrefix(file, "---\n") },
		"one more before it":        func(file string) string { return "---\n" + file },
		"Windows, and no second one": func(file string) string {
			return strings.ReplaceAll(strings.Replace(file, "\n---\n", "\n", 1), "\n", "\r\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			notebook, folder := newNotebook(t), t.TempDir()
			writeFiles(t, folder, map[string]string{"Hidden.md": damage(hidden), "Readable.md": damage(readable)})
			report := importTwice(t, notebook, folder, ImportOptions{})
			for title, content := range map[string]string{"Hidden": damage(hidden), "Readable": damage(readable)} {
				note := noteTitled(t, notebook, title)
				if note.Hidden != (title == "Hidden") || note.Body != content {
					t.Errorf("%s: hidden is %v, and the text %q", title, note.Hidden, note.Body)
				}
				if count := countFindings(report.Changes, title+".md", FindingProperties); count != 1 {
					t.Errorf("%d lines about the properties of %s in %+v", count, title, report.Changes)
				}
			}
			if !hasFinding(report.Changes, "Hidden.md", FindingHiddenToBeSafe) || hasFinding(report.Changes, "Readable.md", FindingHiddenToBeSafe) {
				t.Errorf("%+v", report.Changes)
			}
		})
	}
}

func TestATextThatLooksLikeADamagedHeader(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"Rule.md": "---\n\nWarning: a rule above\n", "Title.md": "Plan: a title\n---\ntext", "Word.md": "It was hidden: true story"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	for _, note := range allNotes(t, notebook) {
		if note.Hidden {
			t.Errorf("%s is hidden", note.Title)
		}
	}
	if len(report.Changes) != 0 {
		t.Errorf("%+v", report.Changes)
	}
}

// A header can be damaged in more ways than anyone can list. A line in the file of a readable note that says that it is hidden gives a
// warning, and does not hide the note, which may only explain such lines.
func TestAReadableNoteWithALineThatSaysHidden(t *testing.T) {
	exported := exportedFile("01", "Diary", "hidden: true\n", "secret\n")
	for name, content := range map[string]string{
		"the second --- one line up":     strings.Replace(exported, "hidden: true\n---\n", "---\nhidden: true\n", 1),
		"one more --- inside the header": strings.Replace(exported, "hidden: true\n", "---\nhidden: true\n", 1),
		"another header on top":          "---\ntags: [x]\n---\n" + exported,
		"front matter in a code block":   exportedFile("01", "Diary", "", "Write this:\n\n```yaml\n---\nhidden: true\n---\n```\n"),
		"every line indented":            "    " + strings.ReplaceAll(exported, "\n", "\n    "),
		"every line quoted":              "> " + strings.ReplaceAll(exported, "\n", "\n> "),
		"non-breaking spaces":            "a\n\u00a0hidden\u00a0:\u00a0true\n",
		"quotes":                         "a\n “Hidden” : 'yes'\n",
		"a rare line end":                "a\u2028hidden: on\u2028b",
		"a tag of YAML, and Windows":     "a\r\nhidden: !!bool true\r\nb",

		"a header with a non-breaking space before the colon": strings.Replace(exported, "hidden: true", "hidden\u00a0: true", 1),
		"a header with a non-breaking space before the word":  strings.Replace(exported, "hidden: true", "\u00a0hidden: true", 1),
		"a header with curly quotes":                          strings.Replace(exported, "hidden: true", "“hidden”: true", 1),
		"a header with curly quotes around the value":         strings.Replace(exported, "hidden: true", "‘Hidden’: “yes”", 1),
		"a header of another program":                         "---\ntags: [x]\nhidden\u00a0: true\n---\nsecret\n",
	} {
		t.Run(name, func(t *testing.T) {
			notebook, folder := newNotebook(t), t.TempDir()
			writeFiles(t, folder, map[string]string{"Diary.md": content})
			report := importTwice(t, notebook, folder, ImportOptions{})
			note := noteTitled(t, notebook, "Diary")
			if note.Hidden || !report.IsComplete() || hasFinding(report.Changes, "Diary.md", FindingHiddenToBeSafe) {
				t.Errorf("hidden is %v: %+v", note.Hidden, report)
			}
			again := importFolder(t, notebook, folder, ImportOptions{})
			for _, report := range []ImportReport{report, again} {
				if len(report.Warnings) != 1 || !strings.Contains(messageOf(report.Warnings, "Diary.md", FindingSeemsHidden), "AGENTS CAN READ") {
					t.Errorf("%+v", report.Warnings)
				}
			}
			edit(t, notebook, note.ID, notes.Change{Hidden: pointer(true)})
			if after := importFolder(t, notebook, folder, ImportOptions{}); len(after.Warnings) != 0 {
				t.Errorf("after it was hidden: %+v", after.Warnings)
			}
		})
	}
	for name, content := range map[string]string{
		"already hidden": exportedFile("01", "Diary", "hidden: true\n", "hidden: true\n"), "another value": "hidden: false\nhidden: 10\nhidden: on the hill\n", "in a sentence": "It was hidden: true story",
	} {
		notebook, folder := newNotebook(t), t.TempDir()
		writeFiles(t, folder, map[string]string{"Diary.md": content})
		if report := importTwice(t, notebook, folder, ImportOptions{}); len(report.Warnings) != 0 {
			t.Errorf("%s: %+v", name, report.Warnings)
		}
	}
}

func countFindings(findings []Finding, file, kind string) (count int) {
	for _, found := range findings {
		if found.File == file && found.Kind == kind {
			count++
		}
	}
	return count
}

func TestSpellingsOfHidden(t *testing.T) {
	for line, isHidden := range map[string]bool{
		"hidden: true": true, "Hidden: true": true, "HIDDEN: True": true, "hidden: yes": true, "hidden: on": true, "hidden: On # x": true, "hidden: 1": true,
		`hidden: "true"`: true, `"hidden": '1'`: true, "hidden: !!bool true": true,
		"hidden: false": false, "Hidden: off": false, "Hidden: 0": false, "Hidden: 10": false, "Hidden: on the hill": false, "note: {hidden: true}": false,
	} {
		notebook, folder := newNotebook(t), t.TempDir()
		writeFiles(t, folder, map[string]string{
			"Plain.md":         "---\n" + line + "\n---\ntext",
			"note/! Python.md": strings.Replace(pythonHead, "title: T\n", "title: T\n"+line+"\n", 1) + "text",
			"Export.md":        exportedFile("01", "Export", line+"\n", "text"),
		})
		report := importTwice(t, notebook, folder, ImportOptions{})
		for file, title := range map[string]string{"Plain.md": "Plain", "note/! Python.md": "! Python", "Export.md": "Export"} {
			if note := noteTitled(t, notebook, title); note.Hidden != isHidden {
				t.Errorf("%s in %s: hidden is %v", line, file, note.Hidden)
			}
			isUsual := file == "Export.md" && (line == "hidden: true" || line == "hidden: !!bool true")
			if hasFinding(report.Changes, file, FindingHiddenToBeSafe) != (isHidden && !isUsual) {
				t.Errorf("%s in %s: %+v", line, file, report.Changes)
			}
		}
	}
}

// Nothing connects an old note with a file that was renamed since, except its text.
func TestAReadableCopyThatWasThereBeforeIsNamed(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	rename := func(from, to string) {
		t.Helper()
		if err := os.Rename(filepath.Join(folder, from), filepath.Join(folder, to)); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, folder, map[string]string{
		"note/! Old.md": pythonHead + "secret ![[a.png]]\n", "note/! Trashed.md": pythonHead + "thrown away\n", "note/! Open.md": pythonHead + "open\n", "a.png": "png",
		"note/! Gone.md": pythonHead + "gone\n",
	})
	index := store.PythonIndex{Notes: []store.PythonNote{
		withText(known("01", "note/! Old.md", "! Old"), "secret ![[a.png]]\n"), withText(known("02", "note/! Trashed.md", "! Trashed"), "thrown away\n"),
		withText(known("03", "note/! Open.md", "! Open"), "open\n"), withText(known("04", "note/! Gone.md", "! Gone"), "gone\n"),
	}}
	importFolder(t, notebook, folder, ImportOptions{})
	old := map[string]notes.Note{}
	for _, title := range []string{"! Old", "! Trashed", "! Gone", "! Open"} {
		old[title] = noteTitled(t, notebook, title)
	}
	remove(t, notebook, old["! Trashed"].ID)
	rename("note/! Old.md", "note/! New.md")
	rename("note/! Trashed.md", "note/! Trashed too.md")
	if err := os.Remove(filepath.Join(folder, "note/! Gone.md")); err != nil {
		t.Fatal(err)
	}
	for _, position := range []int{0, 1, 3} {
		index.Notes[position].Permissions = "NONE"
	}
	for _, isDryRun := range []bool{true, false} {
		report := importFolder(t, notebook, folder, ImportOptions{Index: &index, DryRun: isDryRun})
		for file, title := range map[string]string{"note/! New.md": "! Old", "note/! Trashed too.md": "! Trashed", "note/! Gone.md": "! Gone"} {
			if !slices.ContainsFunc(report.Warnings, func(found Finding) bool {
				return found.File == file && found.Kind == FindingPrivateNote && strings.Contains(found.Message, old[title].ID)
			}) {
				t.Errorf("%s is not named: %+v", title, report.Warnings)
			}
		}
		if text := fmt.Sprint(report.Warnings); strings.Contains(text, old["! Open"].ID) || report.IsComplete() {
			t.Errorf("%+v", report)
		}
	}
	if !noteTitled(t, notebook, "! New").Hidden {
		t.Error("the renamed note is not hidden")
	}
}

func TestAReadableCopyWithOtherLineEndsIsNamed(t *testing.T) {
	for name, test := range map[string]struct{ private, copied string }{
		"Windows in the database":                     {"one\ntwo\n", "one\r\ntwo\r\n"},
		"Windows in the database, without a last end": {"one\ntwo\n", "one\r\ntwo"},
		"Windows in the folder":                       {"one\r\ntwo\r\n", "one\ntwo\n"},
		"Windows in the folder, without a last end":   {"one\r\ntwo", "one\ntwo\n"},
	} {
		t.Run(name, func(t *testing.T) {
			notebook, folder := newNotebook(t), t.TempDir()
			old := create(t, notebook, "Old", test.copied)
			create(t, notebook, "Other", "one\nthree\n")
			writeFiles(t, folder, map[string]string{"New.md": "---\nhidden: true\n---\n" + test.private})
			report := importFolder(t, notebook, folder, ImportOptions{})
			if message := messageOf(report.Warnings, "New.md", FindingPrivateNote); len(report.Warnings) != 1 || !strings.Contains(message, old.ID) || report.IsComplete() {
				t.Errorf("%+v", report.Warnings)
			}
		})
	}
	// The file is gone, so only the index knows the text.
	notebook, folder := newNotebook(t), t.TempDir()
	old := create(t, notebook, "Old", "one\r\ntwo")
	writeFiles(t, folder, map[string]string{"note/! Open.md": pythonHead + "open\n"})
	index := store.PythonIndex{Notes: []store.PythonNote{withText(known("01", "note/! Gone.md", "! Gone"), "one\ntwo\n"), withText(known("02", "note/! Open.md", "! Open"), "open\n")}}
	index.Notes[0].Permissions = "NONE"
	report := importFolder(t, notebook, folder, ImportOptions{Index: &index})
	if !slices.ContainsFunc(report.Warnings, func(found Finding) bool { return strings.Contains(found.Message, old.ID) }) {
		t.Errorf("%+v", report.Warnings)
	}
}

func TestAReadableNoteIsNotCalledHidden(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"note/! A.md": pythonHead + "secret\n", "note/! B.md": pythonHead + "secret\n", "C.md": "text"})
	index := store.PythonIndex{Notes: []store.PythonNote{withText(known("01", "note/! A.md", "! A"), "secret\n")}}
	importFolder(t, notebook, folder, ImportOptions{Index: &index})
	index.Notes[0].Permissions = "NONE"
	writeFiles(t, folder, map[string]string{"C.md": "---\nhidden: true\n---\ntext"})
	for range 2 {
		report := importFolder(t, notebook, folder, ImportOptions{Index: &index})
		for file, reason := range map[string]string{"note/! A.md": "permission NONE", "note/! B.md": "has the text of", "C.md": "says that it is hidden"} {
			if message := messageOf(report.Different, file, FindingDifferent); !strings.Contains(message, "AGENTS CAN READ IT here") || !strings.Contains(message, reason) {
				t.Errorf("%s: %q", file, message)
			}
			if hasFinding(report.Changes, file, FindingHidden) || hasFinding(report.Changes, file, FindingHiddenToBeSafe) || hasFinding(report.Warnings, file, FindingPrivateNote) {
				t.Errorf("%s: a second line in %+v %+v", file, report.Changes, report.Warnings)
			}
		}
	}
}

// A private file note that cannot be imported must not show its file through another note.
func TestTheAttachmentOfAPrivateNoteThatIsRefused(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		".attachments/a.pdf":           "private",
		"files/2026-01-01+ Private.md": strings.Replace(pythonHead, "title: T\n", "title: T\nattachment: a.pdf\n", 1) + "one\n",
		"note/! Reader.md":             pythonHead + "![[2026-01-01+ Private]]\n",
	})
	index := store.PythonIndex{Notes: []store.PythonNote{
		withText(known("01", "files/2026-01-01+ Private.md", "2026-01-01+ Private"), "one\n"), withText(known("02", "note/! Reader.md", "! Reader"), "![[2026-01-01+ Private]]\n"),
	}}
	index.Notes[0].Permissions = "NONE"
	index.Notes[0].Frontmatter = `{"created":"half of a character: \ud800"}` // The note takes it from the index, and cannot have it.
	report := importFolder(t, notebook, folder, ImportOptions{Index: &index})
	if !hasFinding(report.NotImported, "files/2026-01-01+ Private.md", FindingUnreadable) || !hasFinding(report.Warnings, "files/2026-01-01+ Private.md", FindingPrivateNote) {
		t.Fatalf("the note was not refused: %+v %+v", report.NotImported, report.Warnings)
	}
	if _, err := notebook.Attachment(t.Context(), notes.Agent("scribe", notes.ReadAccess), hashOfText("private")); !errors.Is(err, notes.ErrNotFound) {
		t.Errorf("agents can read the file: %v", err)
	}
	if body := noteTitled(t, notebook, "! Reader").Body; body != "![[2026-01-01+ Private]]\n" || !hasFinding(report.Changes, "note/! Reader.md", FindingLinkKept) {
		t.Errorf("%q %+v", body, report.Changes)
	}
}

func titlesIn(list string) []string {
	return strings.FieldsFunc(list, func(character rune) bool { return character == ',' })
}

func TestAPrivateNoteAloneMakesAnImportIncomplete(t *testing.T) {
	report := ImportReport{Warnings: []Finding{{Kind: FindingPermission}}}
	if !report.IsComplete() {
		t.Error("a permission that is lost")
	}
	report.Warnings = append(report.Warnings, Finding{Kind: FindingPrivateNote})
	if report.IsComplete() {
		t.Error("a private note that was not found")
	}
}

// Agents see an attachment if a note that they can read has it.
func TestAttachmentsOfPrivateNotes(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	fileNote := func(attachment string) string {
		return strings.Replace(pythonHead, "title: T", "title: T\nattachment: "+attachment, 1)
	}
	writeFiles(t, folder, map[string]string{
		".attachments/a.pdf": "private", ".attachments/b.pdf": "shared", ".attachments/c.pdf": "public", ".attachments/d.pdf": "copied",
		"files/2026-01-01+ Private.md": fileNote("a.pdf") + "one\n",
		"files/2026-01-01+ Shared.md":  fileNote("b.pdf") + "two\n",
		"files/2026-01-01+ Public.md":  fileNote("c.pdf") + "three\n",
		"files/2026-01-01+ Copy.md":    fileNote("d.pdf") + "one\n",
		"note/! Reader.md":             pythonHead + "![[2026-01-01+ Private]] ![[2026-01-01+ Public]] ![[b.pdf]]\n",
	})
	index := store.PythonIndex{Notes: []store.PythonNote{
		withText(known("01", "files/2026-01-01+ Private.md", "2026-01-01+ Private"), "one\n"),
		withText(known("02", "files/2026-01-01+ Shared.md", "2026-01-01+ Shared"), "two\n"),
	}}
	index.Notes[0].Permissions, index.Notes[1].Permissions = "NONE", "LIST"
	report := importTwice(t, notebook, folder, ImportOptions{Index: &index})
	for content, isVisible := range map[string]bool{"private": false, "copied": false, "shared": true, "public": true} {
		if _, err := notebook.Attachment(t.Context(), notes.Agent("scribe", notes.ReadAccess), hashOfText(content)); (err == nil) != isVisible {
			t.Errorf("%s: %v", content, err)
		}
	}
	if body := noteTitled(t, notebook, "! Reader").Body; !strings.HasPrefix(body, "![[2026-01-01+ Private]] ![2026-01-01+ Public](attachment:") || !hasFinding(report.Changes, "note/! Reader.md", FindingLinkKept) {
		t.Errorf("%q %+v", body, report.Changes)
	}
}

// Only the content of a file tells what it is.
func TestWhatAFileIs(t *testing.T) {
	for content, want := range map[string]origin{
		"text": fromElsewhere, "---\na: 1\n---\n": fromElsewhere, "---\nknoten: 1\n---\n": fromElsewhere, "---\na: [\n---\n": fromElsewhere,
		pythonHead: fromPythonFile,
		strings.Replace(pythonHead, "title: T", "title: - T", 1):                   fromPythonFile, // Not valid YAML.
		strings.Replace(pythonHead, "title: T", "title: T\nknoten: 1\nid: abc", 1): fromPythonFile,
		exportedFile("01", "A", "", "text"):                                        fromExport,
		exportedFile("01", "A", "family: person\n", "text"):                        fromExport,
	} {
		if got := originOf(content); got != want {
			t.Errorf("%q is %d, want %d", content, got, want)
		}
	}
}

func TestARenamedNoteKeepsItsOldName(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	createFull(t, notebook, notes.Content{Title: "Mine", Aliases: []string{"! Taken here"}}, false)
	writeFiles(t, folder, map[string]string{
		"note/! New.md":       pythonHead + "one\n",
		"note/! By id.md":     "---\nid: " + indexID("02") + "\n---\nchanged",
		"note/! X.md":         pythonHead + "x\n",
		"other/! Y.md":        pythonHead + "new\n",
		"note/! New here.md":  pythonHead + "two\n",
		"note/! New sharp.md": pythonHead + "three\n",
		"note/! Links.md":     pythonHead + "[[! Old]] [[! Old id]] [[! Y]]\n",
	})
	index := store.PythonIndex{Notes: []store.PythonNote{
		withText(known("01", "note/! Old.md", "! Old"), "one\n"), withText(known("02", "note/! Old id.md", "! Old id"), "before\n"),
		withText(known("03", "note/! Y.md", "! Y"), "x\n"),
		withText(known("05", "note/! Taken here.md", "! Taken here"), "two\n"), withText(known("06", "note/! C#.md", "! C#"), "three\n"),
	}}
	report := importTwice(t, notebook, folder, ImportOptions{Index: &index})
	for title, want := range map[string]string{"! New": "! Old", "! By id": "! Old id", "! X": "", "! Y": "", "! New here": "", "! New sharp": ""} {
		if got := strings.Join(noteTitled(t, notebook, title).Aliases, ","); got != want {
			t.Errorf("%s has the aliases %q, want %q", title, got, want)
		}
	}
	for link, number := range map[string]string{"! Old": "01", "! Old id": "02"} {
		if id := noteTitled(t, notebook, link).ID; id != indexID(number) {
			t.Errorf("[[%s]] leads to %s", link, id)
		}
	}
	for file, part := range map[string]string{"note/! New.md": "is an alias now", "note/! X.md": "Another note has its old name", "note/! New here.md": "Another note has its old name", "note/! New sharp.md": "cannot be an alias"} {
		count := 0
		for _, change := range report.Changes {
			if change.File == file && strings.Contains(change.Message, part) {
				count++
			}
		}
		if count != 1 {
			t.Errorf("%s: %d findings with %q in %+v", file, count, part, report.Changes)
		}
	}
}
