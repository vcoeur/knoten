package vault

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
)

// exportedFile is a file as `knoten export` writes it.
func exportedFile(number, title, more, text string) string {
	return "---\nknoten: 1\nid: " + testID(number) + "\ntitle: \"" + title + "\"\nkind: note\n" + more + "---\n\n" + text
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
		"a value without its end":   func(file string) string { return strings.Replace(file, "kind: note\n", "kind: note\nbroken: [\n", 1) },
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
			"Plain.md":  "---\n" + line + "\n---\ntext",
			"Export.md": exportedFile("01", "Export", line+"\n", "text"),
		})
		report := importTwice(t, notebook, folder, ImportOptions{})
		for file, title := range map[string]string{"Plain.md": "Plain", "Export.md": "Export"} {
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
	const hiddenHead = "---\nhidden: true\n---\n"
	texts := map[string]string{"Old": "secret ![[a.png]]\n", "Trashed": "thrown away\n", "Open": "open\n"}
	writeFiles(t, folder, map[string]string{"Old.md": texts["Old"], "Trashed.md": texts["Trashed"], "Open.md": texts["Open"], "a.png": "png"})
	importFolder(t, notebook, folder, ImportOptions{})
	old := map[string]notes.Note{}
	for title := range texts {
		old[title] = noteTitled(t, notebook, title)
	}
	remove(t, notebook, old["Trashed"].ID)
	rename("Old.md", "New.md")
	rename("Trashed.md", "Trashed too.md")
	writeFiles(t, folder, map[string]string{"New.md": hiddenHead + texts["Old"], "Trashed too.md": hiddenHead + texts["Trashed"]})
	for _, isDryRun := range []bool{true, false} {
		report := importFolder(t, notebook, folder, ImportOptions{DryRun: isDryRun})
		for file, title := range map[string]string{"New.md": "Old", "Trashed too.md": "Trashed"} {
			if message := messageOf(report.Warnings, file, FindingPrivateNote); !strings.Contains(message, old[title].ID) {
				t.Errorf("%s is not named: %+v", title, report.Warnings)
			}
		}
		if len(report.Warnings) != 2 || report.IsComplete() {
			t.Errorf("%+v", report)
		}
	}
	if !noteTitled(t, notebook, "New").Hidden {
		t.Error("the renamed note is not hidden")
	}
}

func TestAReadableCopyWithOtherLineEndsIsNamed(t *testing.T) {
	for name, test := range map[string]struct{ private, copied string }{
		"Windows in the database":                     {"one\ntwo\n", "one\r\ntwo\r\n"},
		"Windows in the database, without a last end": {"one\ntwo\n", "one\r\ntwo"},
		"Windows in the folder":                       {"one\r\ntwo\r\n", "one\ntwo\n"},
		"Windows in the folder, without a last end":   {"one\r\ntwo", "one\ntwo\n"},
		"an empty line at the start":                  {"one\n", "\none\n"},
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
}

func TestAReadableNoteIsNotCalledHidden(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"A.md": "text"})
	importFolder(t, notebook, folder, ImportOptions{})
	writeFiles(t, folder, map[string]string{"A.md": "---\nhidden: true\n---\ntext"})
	for range 2 {
		report := importFolder(t, notebook, folder, ImportOptions{})
		if message := messageOf(report.Different, "A.md", FindingDifferent); !strings.Contains(message, "AGENTS CAN READ IT here") || !strings.Contains(message, "says that it is hidden") {
			t.Errorf("%q", message)
		}
		if len(report.Changes)+len(report.Warnings) != 0 {
			t.Errorf("a second line in %+v %+v", report.Changes, report.Warnings)
		}
	}
}

func TestAPrivateNoteAloneMakesAnImportIncomplete(t *testing.T) {
	report := ImportReport{Warnings: []Finding{{Kind: FindingLinkTaken}}}
	if !report.IsComplete() {
		t.Error("a link that is taken over")
	}
	report.Warnings = append(report.Warnings, Finding{Kind: FindingPrivateNote})
	if report.IsComplete() {
		t.Error("the text of a hidden note that agents can read")
	}
}

// Agents see an attachment if a note that they can read has it.
func TestAttachmentsOfHiddenNotes(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"a.pdf": "hidden", "b.pdf": "shared",
		"Hidden.md": "---\nhidden: true\n---\n![[a.pdf]] ![[b.pdf]]\n",
		"Reader.md": "![[Hidden]] ![[b.pdf]]\n",
	})
	importTwice(t, notebook, folder, ImportOptions{})
	for content, isVisible := range map[string]bool{"hidden": false, "shared": true} {
		if _, err := notebook.Attachment(t.Context(), notes.Agent("scribe", notes.ReadAccess), hashOfText(content)); (err == nil) != isVisible {
			t.Errorf("%s: %v", content, err)
		}
	}
	if body := noteTitled(t, notebook, "Reader").Body; !strings.HasPrefix(body, "![[Hidden]] ![b.pdf](attachment:") {
		t.Errorf("%q", body)
	}
}

// Only the content of a file tells whether knoten wrote it.
func TestWhichFilesAreFromAnExport(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	for content, want := range map[string]bool{
		"text": false, "---\na: 1\n---\n": false, "---\nknoten: 1\n---\n": false, "---\nknoten: one\nid: a\ntitle: T\n---\n": false, "---\na: [\n---\n": false,
		exportedFile("01", "A", "", "text"):                 true,
		exportedFile("01", "A", "family: person\n", "text"): true,
	} {
		writeFiles(t, folder, map[string]string{"File.md": content})
		opened, err := os.OpenRoot(folder)
		must(t, opened, err)
		run := newImporter(t.Context(), notebook, opened, folder, ImportOptions{})
		if err := errors.Join(run.scan(), run.readFiles(), opened.Close()); err != nil {
			t.Fatal(err)
		}
		if got := run.files[0].isFromExport; got != want {
			t.Errorf("%q: %v, want %v", content, got, want)
		}
	}
}
