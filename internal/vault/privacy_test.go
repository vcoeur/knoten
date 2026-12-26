package vault

import (
	"errors"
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
			hidden: "! Private", findings: map[string]string{"note/! Private.md": FindingIndexDiffers}},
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
			hidden: "! Private", readable: "! Public", findings: map[string]string{"note/! Private.md": FindingIndexDiffers}},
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
