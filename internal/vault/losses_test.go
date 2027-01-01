package vault

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// Each test here is a way in which an import or an export could lose or change something without a word.

// importTwice also runs an import before that changes nothing and has to say the same, and one after it that has nothing to do.
func importTwice(t *testing.T, notebook *notes.Notebook, folder string, options ImportOptions) ImportReport {
	t.Helper()
	dry := options
	dry.DryRun = true
	planned := importFolder(t, notebook, folder, dry)
	report := importFolder(t, notebook, folder, options)
	if !slices.Equal(planned.Changes, report.Changes) || !slices.Equal(planned.NotImported, report.NotImported) || !slices.Equal(planned.Different, report.Different) || planned.Notes.Added != report.Notes.Added {
		t.Errorf("the dry run says\n%+v\nand the import\n%+v", planned, report)
	}
	if again := importFolder(t, notebook, folder, options); again.Notes.Added+again.Attachments.Added != 0 || again.Notes.Present != report.Notes.Present+report.Notes.Added {
		t.Errorf("the second import: %+v %+v", again.Notes, again.Different)
	}
	return report
}

func messageOf(findings []Finding, file, kind string) string {
	for _, found := range findings {
		if found.File == file && found.Kind == kind {
			return found.Message
		}
	}
	return ""
}

func noteTitled(t *testing.T, notebook *notes.Notebook, title string) notes.Note {
	t.Helper()
	found, err := notebook.Resolve(t.Context(), notes.Owner(), title)
	note, err := notebook.Get(t.Context(), notes.Owner(), must(t, found, err).ID)
	return must(t, note, err)
}

func TestAnAttachmentWithABadNameIsImported(t *testing.T) {
	for name, want := range map[string]string{`a\b.png`: "a-b.png", "a\tb.png": "a-b.png", "a\x7fb.png": "a-b.png"} {
		notebook, folder := newNotebook(t), t.TempDir()
		writeFiles(t, folder, map[string]string{"img/" + name: "x", "Good.md": "one", "Note.md": "![[" + name + "]]"})
		report := importTwice(t, notebook, folder, ImportOptions{})
		if !report.IsComplete() || report.Notes.Added != 2 || !hasFinding(report.Changes, "img/"+name, FindingAttachmentName) {
			t.Errorf("%q: %+v", name, report)
		}
		attachment, err := notebook.Attachment(t.Context(), notes.Owner(), hashOfText("x"))
		if must(t, attachment, err).Name != want {
			t.Errorf("%q became %q", name, attachment.Name)
		}
	}
	long := attachmentName(strings.Repeat("é", 600) + ".pdf")
	if len(long) > notes.MaxNameSize || !strings.HasSuffix(long, "é.pdf") || attachmentName("..") != "_.." || attachmentName("caf\xe9") != "caf-" {
		t.Errorf("%q", long)
	}
}

func TestAnAttachmentWithTwoNames(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	attach(t, notebook, "first.png", "same")
	writeFiles(t, folder, map[string]string{"a.png": "same", "b.txt": "twice", "c.txt": "twice", "N.md": "![[a.png]] ![[b.txt]] ![[c.txt]]"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	if !hasFinding(report.Changes, "a.png", FindingAttachmentName) || !hasFinding(report.Changes, "c.txt", FindingAttachmentName) || hasFinding(report.Changes, "b.txt", FindingAttachmentName) {
		t.Errorf("%+v", report.Changes)
	}
}

func TestALongTitleThatIsTaken(t *testing.T) {
	for _, title := range []string{strings.Repeat("a", 990), strings.Repeat("ΐ", 160)} { // The second one is longer when it is compared.
		source, notebook, folder := newNotebook(t), newNotebook(t), t.TempDir()
		create(t, source, title, "from the export")
		create(t, source, "Other", "x")
		export(t, source, folder, ExportOptions{})
		create(t, notebook, title, "already there")
		report := importTwice(t, notebook, folder, ImportOptions{})
		if !report.IsComplete() || report.Notes.Added != 2 {
			t.Errorf("%+v", report)
		}
	}
}

func TestAKnownNoteWithMoreInItsFileIsNotAddedTwice(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	create(t, notebook, "X", "body")
	writeFiles(t, folder, map[string]string{"X.md": "---\naliases: [Other name]\nrating: 5\n---\nbody"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	message := messageOf(report.Different, "X.md", FindingDifferent)
	if report.Notes.Added != 0 || report.Notes.Different != 1 || !strings.Contains(message, "aliases") || !strings.Contains(message, "properties") || report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestALinkMeansATitleBeforeAnAlias(t *testing.T) {
	source, notebook, folder := newNotebook(t), newNotebook(t), t.TempDir()
	createFull(t, source, notes.Content{Title: "A", Aliases: []string{"B"}}, false)
	create(t, source, "B", "b")
	create(t, source, "L", "[[B]]")
	export(t, source, folder, ExportOptions{})
	if report := importTwice(t, notebook, folder, ImportOptions{}); len(report.Changes) > 0 || report.Links != (LinkCounts{1, 1, 1}) {
		t.Errorf("%+v", report)
	}
}

func TestLinksBetweenNotesWithOneName(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		"Upper/Case.md": "1", "lower/case.md": "2", "Exact.md": "[[case]]", "Neither.md": "[[CASE]]", "Upper/Near.md": "[[CASE]]", "Path.md": "[[lower/case]] [[Upper/Case.md]]",
	})
	report := importTwice(t, notebook, folder, ImportOptions{})
	ambiguous := messageOf(report.Changes, "Neither.md", FindingLinkAmbiguous)
	if !strings.Contains(ambiguous, "Upper/Case.md") || !strings.Contains(ambiguous, "lower/case.md") {
		t.Errorf("%+v", report.Changes)
	}
	// The titles are Case and case (lower) now, and [[case]] leads to the first one.
	lost := messageOf(report.Changes, "Exact.md", FindingLinkLost)
	if !strings.Contains(lost, "led to lower/case.md and leads to Upper/Case.md now") {
		t.Errorf("%q in %+v", lost, report.Changes)
	}
	if hasFinding(report.Changes, "Upper/Near.md", FindingLinkLost) || hasFinding(report.Changes, "Upper/Near.md", FindingLinkAmbiguous) {
		t.Errorf("the note beside it: %+v", report.Changes)
	}
	if path := messageOf(report.Changes, "Path.md", FindingLinkLost); !strings.Contains(path, "leads nowhere now") {
		t.Errorf("a link with a path: %q", path)
	}
}

func TestAnExportDoesNotShowTheNameThatAHiddenNoteGave(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	hash := attach(t, notebook, "secret plan.pdf", "content")
	visible := create(t, notebook, "Visible", "attachment:"+hash)
	export(t, notebook, folder, ExportOptions{})
	// The export has the old name. Now only a hidden note has the attachment, until an agent adds the same content again.
	edit(t, notebook, visible.ID, notes.Change{Hidden: pointer(true)})
	agent := notes.Agent("scribe", notes.WriteAccess)
	added, err := notebook.AddAttachment(t.Context(), agent, "file.pdf", "application/pdf", strings.NewReader("content"))
	must(t, added, err)
	note, err := notebook.Create(t.Context(), agent, notes.Content{Title: "Other", Body: "attachment:" + hash}, false)
	must(t, note, err)
	report := export(t, notebook, folder, ExportOptions{})
	list, err := os.ReadFile(filepath.Join(folder, listName))
	files := fileNames(contents(t, folder))
	if strings.Contains(string(must(t, list, err)), "secret") || strings.Contains(strings.Join(files, " "), "secret") || !report.IsComplete() || len(files) != 2 {
		t.Errorf("%q, %+v", files, report)
	}
	if again := export(t, notebook, folder, ExportOptions{}); again.Written+again.Removed != 0 || again.Attachments != 1 {
		t.Errorf("%+v", again)
	}
}

func TestAnImportIsNotCompleteIfAnythingWasNotRead(t *testing.T) {
	for name, prepare := range map[string]func(folder string) error{
		"a folder without permission": func(folder string) error { return os.Mkdir(filepath.Join(folder, "closed"), 0) },
		"a link":                      func(folder string) error { return os.Symlink("Good.md", filepath.Join(folder, "Link.md")) },
		"an attachment without permission": func(folder string) error {
			return errors.Join(os.WriteFile(filepath.Join(folder, "secret.png"), nil, 0), os.WriteFile(filepath.Join(folder, "Uses.md"), []byte("![[secret.png]]"), 0o600))
		},
		"a bad list of an export": func(folder string) error {
			return errors.Join(os.Mkdir(filepath.Join(folder, ownFolder), 0o700), os.WriteFile(filepath.Join(folder, listName), []byte("{"), 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			if os.PathSeparator == '\\' || os.Getuid() == 0 && strings.Contains(name, "permission") {
				t.Skip("this user can read everything")
			}
			notebook, folder := newNotebook(t), t.TempDir()
			writeFiles(t, folder, map[string]string{"Good.md": "text"})
			if err := prepare(folder); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(filepath.Join(folder, "closed"), 0o700) })
			report := importFolder(t, notebook, folder, ImportOptions{})
			if report.IsComplete() || len(report.NotImported) == 0 || noteTitled(t, notebook, "Good").Body != "text" {
				t.Errorf("%+v", report)
			}
		})
	}
}

func TestFilesWhoseNamesDifferOnlyInHowAccentsAreStored(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS takes these names for one")
	}
	composed, decomposed := "\u00e9t\u00e9", "e\u0301te\u0301"
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{
		composed + ".png": "one", decomposed + ".png": "two", "a/" + composed + ".gif": "three", "a/" + decomposed + ".gif": "four",
		composed + ".pdf": "unused", decomposed + ".pdf": "unused too", ".attachments/" + composed + ".jpg": "five", ".attachments/" + decomposed + ".jpg": "six",
		"One.md": "![[" + composed + ".png]]", "Two.md": "![[" + decomposed + ".png]]", "Address.md": "![x](" + decomposed + ".png)",
		"Three.md": "![[" + composed + ".gif]]", "Four.md": "![[" + decomposed + ".gif]]", "Mixed.md": "![[\u00e9te\u0301.png]]",
		"Five.md": "![x](.attachments/" + composed + ".jpg)", "Six.md": "![x](.attachments/" + decomposed + ".jpg)",
	})
	report := importTwice(t, notebook, folder, ImportOptions{})
	for title, content := range map[string]string{"One": "one", "Two": "two", "Address": "two", "Three": "three", "Four": "four", "Five": "five", "Six": "six"} {
		if note := noteTitled(t, notebook, title); !strings.Contains(note.Body+note.Properties.String(), hashOfText(content)) {
			t.Errorf("%s has %q %s, want %q", title, note.Body, note.Properties, content)
		}
	}
	if !hasFinding(report.NotImported, composed+".pdf", FindingUnusedFile) || !hasFinding(report.NotImported, decomposed+".pdf", FindingUnusedFile) ||
		len(report.NotImported) != 2 || report.Attachments.Added != 6 || !hasFinding(report.Changes, "Mixed.md", FindingLinkAmbiguous) || hasFinding(report.Changes, "Four.md", FindingLinkAmbiguous) {
		t.Errorf("%+v", report)
	}
}

func TestLinksWithDotsInTheirPath(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"Note.md": "", "a/Note.md": "", "a/b/Note.md": "",
		"a/b/L.md": "[[../Note]] ![[../../Note.md|text]] [[./Note]] [[../../../Note]] [[../None]]"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	lost := []string{}
	for _, change := range report.Changes {
		if change.Kind == FindingLinkLost && change.File == "a/b/L.md" {
			lost = append(lost, change.Message)
		}
	}
	want := []string{"[[../Note]] led to a/Note.md and leads nowhere now", "[[../../Note.md]] led to Note.md and leads nowhere now", "[[./Note]] led to a/b/Note.md and leads nowhere now"}
	if !slices.Equal(lost, want) || report.Links != (LinkCounts{5, 3, 0}) {
		t.Errorf("%+v %q", report.Links, lost)
	}
}

func TestLinksInPropertiesAreReportedLikeThoseInTheText(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	create(t, notebook, "Taken", "of the user")
	links := []string{"[[sub/B]]", "[[B]]", "[[b|again]]", "[[Twin]]", "[[Taken]]", "[[Nowhere]]"}
	files := map[string]string{"sub/B.md": "", "one/Twin.md": "1", "two/Twin.md": "2", "Taken.md": "of the folder", "paper.pdf": "pdf",
		"InText.md":     strings.Join(links, " "),
		"InProperty.md": "---\nup: \"" + links[0] + "\"\nrelated:\n  - \"" + strings.Join(links[1:3], " ") + "\"\n  - {deep: \"" + strings.Join(links[3:], " ") + "\"}\n---\n",
		"InBoth.md":     "---\nup: \"[[sub/B]]\"\n---\n[[sub/B]]",
		"File.md":       "---\npdf: \"[[paper.pdf]]\"\n---\n"}
	writeFiles(t, folder, files)
	report := importTwice(t, notebook, folder, ImportOptions{})
	reported := map[string][]string{}
	for _, change := range report.Changes {
		reported[change.File] = append(reported[change.File], change.Kind+": "+change.Message)
	}
	for _, changes := range reported { // The links of properties come in the order of the names.
		slices.Sort(changes)
	}
	if len(reported["InText.md"]) != 3 || !slices.Equal(reported["InProperty.md"], reported["InText.md"]) {
		t.Errorf("in the text\n%q\nand in properties\n%q", reported["InText.md"], reported["InProperty.md"])
	}
	if want := []string{FindingLinkLost + ": [[sub/B]] led to sub/B.md and leads nowhere now"}; !slices.Equal(reported["InBoth.md"], want) {
		t.Errorf("one link in both: %q", reported["InBoth.md"])
	}
	if want := (LinkCounts{Found: 11, LedBefore: 9, LeadAfter: 6}); report.Links != want {
		t.Errorf("%+v, want %+v", report.Links, want)
	}
	if !hasFinding(report.Changes, "File.md", FindingLinkKept) || !hasFinding(report.NotImported, "paper.pdf", FindingUnusedFile) || report.Attachments.Found != 0 {
		t.Errorf("a file: %+v", report)
	}
	if note := noteTitled(t, notebook, "File"); note.Properties != properties(t, `{"pdf":"[[paper.pdf]]"}`) || note.Body != "" {
		t.Errorf("a property was changed: %s %q", note.Properties, note.Body)
	}
}

// Safeguards.

func TestARefusedAttachmentDoesNotStopTheImport(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"a.png": "one", "b.png": "two", "Note.md": "![[a.png]] ![[b.png]]"})
	opened, err := os.OpenRoot(folder)
	must(t, opened, err)
	run := newImporter(t.Context(), notebook, opened, folder, ImportOptions{})
	for _, step := range []func() error{run.scan, run.readFiles, run.readNotes, run.identify, run.compare} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	run.attachments["a.png"].name = "refused/a.png" // attachmentName allows no such name.
	if err := errors.Join(run.writeAttachments(), run.writeNotes(), run.verify(), opened.Close()); err != nil {
		t.Fatal(err)
	}
	stored, err := notebook.Attachment(t.Context(), notes.Owner(), hashOfText("two"))
	must(t, stored, err)
	if !hasFinding(run.report.NotImported, "a.png", FindingRefused) || !hasFinding(run.report.Different, "Note.md", FindingNotIdentical) || run.report.IsComplete() || run.report.Notes.Added != 1 {
		t.Errorf("%+v", run.report)
	}
}

func TestAFileThatAppearsDuringAWriteIsNotReplaced(t *testing.T) {
	notebook, name := newNotebook(t), t.TempDir()
	create(t, notebook, "Known", "text")
	export(t, notebook, name, ExportOptions{})
	folder, err := openExport(name)
	must(t, folder, err)
	defer folder.close()
	for _, file := range []listedFile{folder.files["Known.md"], {Path: "New.md", Note: "x"}} {
		target := filepath.Join(name, file.Path)
		err := folder.put(file, func(writer io.Writer) error {
			_, err := io.WriteString(writer, "of knoten")
			return errors.Join(err, os.WriteFile(target, []byte("of a person"), 0o600))
		})
		content, readErr := os.ReadFile(target)
		if !errors.Is(err, errForeign) || string(must(t, content, readErr)) != "of a person" {
			t.Errorf("%s: %v, %q", file.Path, err, content)
		}
	}
}

func TestTheComparisonAfterAnImportFindsADifference(t *testing.T) {
	picture := hashOfText("png")
	for name, change := range map[string]notes.Change{
		"nothing":    {},
		"text":       {Body: pointer("![a.png](attachment:" + picture + ") text!")},
		"attachment": {Body: pointer("![a.png](attachment:" + strings.Repeat("0", 64) + ") text")},
		"title":      {Title: pointer("Another")},
		"properties": {Properties: pointer(properties(t, `{"a":2}`))},
		"hidden":     {Hidden: pointer(true)},
	} {
		notebook, folder := newNotebook(t), t.TempDir()
		writeFiles(t, folder, map[string]string{"Note.md": "---\na: 1\n---\n![[a.png]] text", "a.png": "png"})
		opened, err := os.OpenRoot(folder)
		must(t, opened, err)
		run := newImporter(t.Context(), notebook, opened, folder, ImportOptions{})
		for _, step := range []func() error{run.scan, run.readFiles, run.readNotes, run.identify, run.compare, run.writeAttachments, run.writeNotes} {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
		if name != "nothing" {
			edit(t, notebook, run.files[0].note.ID, change)
		}
		if err := errors.Join(run.verify(), opened.Close()); err != nil {
			t.Fatal(err)
		}
		if isFound := hasFinding(run.report.Different, "Note.md", FindingNotIdentical); isFound == (name == "nothing") || run.report.IsComplete() == isFound {
			t.Errorf("%s: %+v", name, run.report)
		}
	}
}

func TestAFileThatChangesDuringAnImport(t *testing.T) {
	for _, stage := range []string{StageCompare, StageWrite, StageVerify} {
		notebook, folder := newNotebook(t), t.TempDir()
		writeFiles(t, folder, map[string]string{"Note.md": "text"})
		_, err := Import(t.Context(), notebook, notes.Owner(), folder, ImportOptions{Progress: func(now Progress) {
			if now.Stage == stage && now.Done == 0 {
				writeFiles(t, folder, map[string]string{"Note.md": "new text"})
			}
		}})
		if !errors.Is(err, ErrChangedMeanwhile) {
			t.Errorf("%v: %v", stage, err)
		}
	}
}

func TestLinksThatLeadElsewhereAfterAnImport(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	create(t, notebook, "Taken", "of the user")
	writeFiles(t, folder, map[string]string{"Taken.md": "of the folder", "Links.md": "[[Taken]] [[Taken.md]]"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	messages := []string{}
	for _, change := range report.Changes {
		if change.Kind == FindingLinkLost {
			messages = append(messages, change.Message)
		}
	}
	if len(messages) != 2 || !strings.Contains(messages[0], "leads to the note ") || !strings.Contains(messages[1], "leads nowhere now") {
		t.Errorf("%q", messages)
	}
}

// The smaller ones.

func TestAnImportedTitleThatTakesOverALinkIsReported(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	createFull(t, notebook, notes.Content{Title: "Old", Aliases: []string{"Summer"}}, false)
	create(t, notebook, "Reader", "[[Summer]]")
	writeFiles(t, folder, map[string]string{"Summer.md": "new"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	if message := messageOf(report.Warnings, "Summer.md", FindingLinkTaken); !strings.Contains(message, `"Old"`) {
		t.Errorf("%+v", report.Warnings)
	}
}

func TestValuesOfAnotherSortAreKept(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"Odd.md": "---\nid: [1]\nkind: Two words\ntitle: [a]\ncreated: {b: 1}\n---\n"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	if note := noteTitled(t, notebook, "Odd"); note.Kind != notes.KindInbox || note.Properties != properties(t, `{"id":[1],"kind":"Two words","title":["a"],"created":{"b":1}}`) || !hasFinding(report.Changes, "Odd.md", FindingDate) {
		t.Errorf("%s, %+v", note.Properties, report.Changes)
	}
}

func TestAKnotenFileWithAValueThatIsNoText(t *testing.T) {
	source, notebook, folder := newNotebook(t), newNotebook(t), t.TempDir()
	create(t, source, "One", "text")
	export(t, source, folder, ExportOptions{})
	text := contents(t, folder)["One.md"]
	writeFiles(t, folder, map[string]string{"One.md": strings.Replace(text, "title: One", "title: [One]", 1)})
	if report := importFolder(t, notebook, folder, ImportOptions{}); !hasFinding(report.NotImported, "One.md", FindingUnreadable) || report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestLinksWithBracketsAndBackslashesAreRead(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	writeFiles(t, folder, map[string]string{"Plan [draft] b.md": "", "End\\.md": "", "Plain.md": "", "Links.md": "[[Plan [draft] b]] [[End\\]] | [[Plain\\|label]] |"})
	report := importTwice(t, notebook, folder, ImportOptions{})
	if message := messageOf(report.Changes, "Links.md", FindingLinkLost); report.Links != (LinkCounts{3, 3, 2}) || !strings.HasPrefix(message, "[[End\\]] led to End\\.md") {
		t.Errorf("%+v %+v", report.Links, report.Changes)
	}
}

func TestAnExportLeavesHiddenFoldersAlone(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	create(t, notebook, "One", "text")
	export(t, notebook, folder, ExportOptions{})
	writeFiles(t, folder, map[string]string{".obsidian/app.json": "{}", ".git/HEAD": "ref"})
	report := export(t, notebook, folder, ExportOptions{})
	if files := contents(t, folder); !report.IsComplete() || files[".obsidian/app.json"] != "{}" || files[".git/HEAD"] != "ref" {
		t.Errorf("%+v %q", report, fileNames(files))
	}
}

func TestAChangedFileWhoseNoteIsHiddenNow(t *testing.T) {
	notebook, folder := newNotebook(t), t.TempDir()
	note := create(t, notebook, "Soon hidden", "text")
	export(t, notebook, folder, ExportOptions{})
	writeFiles(t, folder, map[string]string{"Soon hidden.md": "mine"})
	edit(t, notebook, note.ID, notes.Change{Hidden: pointer(true)})
	report := export(t, notebook, folder, ExportOptions{})
	if !slices.Equal(report.Untouched, []UntouchedFile{{"Soon hidden.md", FileHidden}}) || report.IsComplete() {
		t.Errorf("%+v", report)
	}
}

func TestManyKeysAreReadQuickly(t *testing.T) {
	const count = 100_000 // With a search through all earlier keys for each one, this takes about 25 seconds.
	var text strings.Builder
	for number := range count {
		fmt.Fprintf(&text, "k%d: 1\n", number)
	}
	start := time.Now()
	found, err := readYAML(text.String())
	if len(must(t, found, err).fields) != count || time.Since(start) > 10*time.Second {
		t.Errorf("%d keys in %v", len(found.fields), time.Since(start))
	}
}

func TestFollowGoesOnAfterAnErrorThatMayPass(t *testing.T) {
	if os.PathSeparator == '\\' || os.Getuid() == 0 {
		t.Skip("this user can write everywhere")
	}
	notebook, folder := newNotebook(t), t.TempDir()
	note := create(t, notebook, "One", "1")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	ready, problems, done := make(chan bool, 1), make(chan error, 100), make(chan error, 1)
	go func() {
		done <- Follow(ctx, notebook, notes.Owner(), folder, FollowOptions{Interval: 1e6,
			Report: func(ExportReport) {
				select {
				case ready <- true:
				default:
				}
			},
			Problem: func(err error) { problems <- err }})
	}()
	<-ready
	own := filepath.Join(folder, ownFolder)
	if err := os.Chmod(own, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(own, 0o700)
	edit(t, notebook, note.ID, notes.Change{Body: pointer("2")})
	select {
	case err := <-problems:
		if !errors.Is(err, os.ErrPermission) {
			t.Error(err)
		}
	case err := <-done:
		t.Fatalf("it ended: %v", err)
	}
	time.Sleep(200 * time.Millisecond) // It tries again many times, and says the same once.
	if again := len(problems); again > 0 {
		t.Errorf("the same problem was told %d more times: %v", again, <-problems)
	}
	if err := os.Chmod(own, 0o700); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the change is there", func() bool { return strings.HasSuffix(changingContents(t, folder)["One.md"], "2") })
	stop()
	if err := <-done; err != nil || len(problems) > 5 {
		t.Errorf("%v, %d more problems", err, len(problems))
	}
}
