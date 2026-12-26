package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/store"
	markdown "github.com/vcoeur/knoten/internal/vault"
)

const notEncryptedWarning = "Warning: these files are not encrypted. Every program and person that can read the folder can read the notes.\n"

type exportDocument struct {
	Complete  bool `json:"complete"`
	Encrypted bool `json:"encrypted"` // Always false: Markdown files are plain text.
	markdown.ExportReport
}

func (p *program) exportCommand() *cobra.Command {
	var watches, includesHidden bool
	command := p.notesCommand("export FOLDER", "Write the notes as Markdown files, or bring an earlier export up to date",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			if includesHidden {
				if err := v.viewer.RequireOwner(); err != nil {
					return result{}, fmt.Errorf("%w: only the owner of the notes can use --include-hidden", err)
				}
			}
			folder, err := filepath.Abs(arguments[0])
			if err != nil {
				return result{}, err
			}
			options := markdown.ExportOptions{IncludeHidden: includesHidden}
			if watches {
				return v.watch(ctx, folder, options)
			}
			report, err := markdown.Export(ctx, v.notes, v.viewer, folder, options)
			if err != nil {
				return result{}, markdownFailure(err)
			}
			outcome := result{data: exportDocument{report.IsComplete(), false, report}, text: notEncryptedWarning + describeExport(report)}
			if !report.IsComplete() {
				outcome.code = exitUserError
			}
			return outcome, nil
		})
	command.Flags().BoolVar(&watches, "watch", false, "keep the folder up to date until Ctrl+C. With --json, print one document per line")
	command.Flags().BoolVar(&includesHidden, "include-hidden", false, "also write the hidden notes, which every program can then read")
	return command
}

// watch prints a report after each export that did something, and ends when the command is stopped.
func (v *vault) watch(ctx context.Context, folder string, options markdown.ExportOptions) (result, error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	isReady, unwritable := false, error(nil)
	tell := func(document any, text string) {
		var err error
		if v.program.json {
			err = writeJSON(v.program.output, document)
		} else {
			_, err = io.WriteString(v.program.output, printable(text))
		}
		if err != nil { // Nobody would learn of a problem any more.
			unwritable = fmt.Errorf("the report cannot be written: %w", err)
			stop(unwritable)
		}
	}
	err := markdown.Follow(ctx, v.notes, v.viewer, folder, markdown.FollowOptions{
		ExportOptions: options,
		Report: func(report markdown.ExportReport) {
			text := describeExport(report)
			if !isReady {
				isReady = true
				text = notEncryptedWarning + text + "The folder is kept up to date now. Ctrl+C ends this\n"
			}
			tell(exportDocument{report.IsComplete(), false, report}, text)
		},
		Problem: func(err error) {
			err = markdownFailure(err)
			tell(v.program.errorDocument(ctx, err), "Error, which may pass: "+v.program.message(err)+"\n")
		},
	})
	switch {
	case unwritable != nil:
		return result{}, unwritable
	case err != nil:
		return result{}, markdownFailure(err)
	case !isReady:
		return result{}, context.Cause(ctx)
	}
	return result{data: map[string]bool{"stopped": true}, text: "Stopped. The files stay as they are\n"}, nil
}

func describeExport(report markdown.ExportReport) string {
	var text strings.Builder
	fmt.Fprintf(&text, "%d notes and %d attachments are in %s: %d files written, %d removed\n",
		report.Notes, report.Attachments, report.Folder, report.Written, report.Removed)
	if report.HiddenLeftOut > 0 {
		fmt.Fprintf(&text, "%d hidden notes are left out. --include-hidden adds them\n", report.HiddenLeftOut)
	}
	for _, file := range report.Recreated {
		fmt.Fprintf(&text, "Written again after someone deleted it: %s\n", file)
	}
	reasons := map[string]string{
		markdown.FileChanged: "someone changed it",
		markdown.FileAdded:   "knoten did not write it",
		markdown.FileHidden:  "someone changed it, and its note is HIDDEN now. Remove the file yourself if nobody should read it",
	}
	for _, file := range report.Untouched {
		fmt.Fprintf(&text, "Left alone: %s: %s\n", file.File, reasons[file.Reason])
	}
	for _, note := range report.NotWritten {
		fmt.Fprintf(&text, "Not written: %q, %s: %s\n", note.Title, note.NoteID, note.Reason)
	}
	for _, missing := range report.MissingAttachments {
		reason := "does not exist"
		if missing.IsDamaged {
			reason = "is damaged"
		}
		fmt.Fprintf(&text, "The attachment %s, which the note %s mentions, %s\n", missing.Hash, missing.NoteID, reason)
	}
	return text.String()
}

// markdownFailure gives the errors of internal/vault their kind.
func markdownFailure(err error) error {
	kind := ""
	switch {
	case errors.Is(err, markdown.ErrNotExport):
		kind = kindExists
	case errors.Is(err, markdown.ErrInUse):
		kind = kindInUse
	case errors.Is(err, markdown.ErrNotFolder), errors.Is(err, markdown.ErrBadList), errors.Is(err, markdown.ErrChangedMeanwhile), errors.Is(err, markdown.ErrOtherIndex):
		kind = kindFile
	default:
		return err
	}
	return &failure{kind: kind, cause: err}
}

type importDocument struct {
	Complete  bool    `json:"complete"`
	Notice    *string `json:"notice"`            // What to know before anything else, or nil.
	IndexPath *string `json:"python_index_path"` // Nil if none was used.
	markdown.ImportReport
}

func (p *program) importCommand() *cobra.Command {
	var isDryRun, skipsTrash bool
	var indexPath, reportPath optional
	command := forOwner(p.notesCommand("import FOLDER", "Add the notes of a folder of Markdown files, such as a vault of the Python version",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			folder, err := filepath.Abs(arguments[0])
			if err != nil {
				return result{}, err
			}
			if err := checkReportPath(folder, reportPath); err != nil {
				return result{}, err
			}
			index, err := findPythonIndex(ctx, folder, indexPath)
			if err != nil {
				return result{}, err
			}
			report, err := markdown.Import(ctx, v.notes, v.viewer, folder, markdown.ImportOptions{DryRun: isDryRun, SkipTrash: skipsTrash, Index: index.content})
			if err != nil {
				return result{}, extend(markdownFailure(err), "Run the import again: a note that is there already is not added twice", nil)
			}
			notice := ""
			if report.PythonVault && !report.PythonIndex {
				notice = index.explainMissing()
			}
			document := importDocument{report.IsComplete(), exchange.NilIfEmpty(notice), exchange.NilIfEmpty(index.path), report}
			outcome := result{data: document, text: describeImport(document, shownPerKind)}
			if !report.IsComplete() {
				outcome.code = exitUserError
			}
			if reportPath.isSet {
				if err := writeReport(reportPath.value, describeImport(document, everything)); err != nil {
					return result{}, extend(err, "The import itself has ended. Run it again with another --report: it adds nothing twice", nil)
				}
				outcome.text += "The complete report is in " + reportPath.value + "\n"
			}
			return outcome, nil
		}))
	flags := command.Flags()
	flags.BoolVar(&isDryRun, "dry-run", false, "only report what would happen")
	flags.BoolVar(&skipsTrash, "skip-trash", false, "leave out the deleted notes of a Python vault")
	flags.Var(&indexPath, "python-index", "use the index.sqlite of the Python version at `PATH` instead of looking for it")
	flags.Var(&reportPath, "report", "write everything, also what is not shown, to a new file at `PATH`")
	return command
}

// checkReportPath finds what is wrong with the path before the import rather than after it.
func checkReportPath(folder string, report optional) error {
	if !report.isSet {
		return nil
	}
	path, err := filepath.Abs(report.value)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return failed(kindExists, "there is already a file at %s", path)
	}
	place, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		folder = real
	}
	if relative, err := filepath.Rel(folder, place); err == nil && filepath.IsLocal(relative) {
		return usageError("--report is in the folder to import, which an import never changes: choose another place")
	}
	return nil
}

func writeReport(path, text string) error {
	return writeWhole(path, false, 0o600, func(target io.Writer) error {
		_, err := io.WriteString(target, printable(text))
		return err
	})
}

const pythonIndexName = "index.sqlite"

// foundIndex is the index of a Python vault, or why there is none.
type foundIndex struct {
	path     string
	content  *store.PythonIndex
	problems []string
}

func (f foundIndex) explainMissing() string {
	usual := pythonIndexName
	if place := usualIndexPlace(); place != "" {
		usual = place
	}
	text := "THE PYTHON INDEX WAS NOT USED. The ids of the notes are made from their paths, and stay like that for good. Exact titles, " +
		"types of properties, permissions and unsent changes are not known either. The index is usually at " + usual +
		": give it with --python-index, before the first real import"
	for _, problem := range f.problems {
		text += ". " + problem
	}
	return text
}

// findPythonIndex reads the index that was given, or looks for the one of the folder. An index that is found must also fit the
// folder: the usual place has that of only one vault.
func findPythonIndex(ctx context.Context, folder string, given optional) (foundIndex, error) {
	if given.isSet {
		index, err := store.ReadPythonIndex(ctx, given.value)
		if err != nil {
			return foundIndex{}, indexFailure(err)
		}
		if err := markdown.CheckIndex(ctx, folder, index); err != nil {
			return foundIndex{}, markdownFailure(fmt.Errorf("%s: %w", given.value, err))
		}
		return foundIndex{path: given.value, content: &index}, nil
	}
	found := foundIndex{}
	for _, path := range []string{filepath.Join(folder, "..", ".dev-state", "cache", pythonIndexName), usualIndexPlace()} {
		if _, err := os.Stat(path); err != nil {
			if !errors.Is(err, fs.ErrNotExist) && path != "" {
				found.problems = append(found.problems, "It cannot be read: "+err.Error())
			}
			continue
		}
		index, err := store.ReadPythonIndex(ctx, path)
		if err == nil {
			err = markdown.CheckIndex(ctx, folder, index)
		}
		switch {
		case errors.Is(err, store.ErrInUse) || ctx.Err() != nil: // Going on would give the notes other ids for good.
			return foundIndex{}, indexFailure(err)
		case err != nil:
			found.problems = append(found.problems, path+" cannot be used: "+err.Error())
		default:
			return foundIndex{path: path, content: &index}, nil
		}
	}
	return found, nil
}

func indexFailure(err error) error {
	if errors.Is(err, store.ErrInUse) {
		return extend(&failure{kind: kindInUse, cause: err}, "Close the Python version and try again", nil)
	}
	if errors.Is(err, store.ErrMissing) { // It would mean the database.
		return &failure{kind: kindFile, cause: err}
	}
	return err
}

// usualIndexPlace is where the Python version keeps its index, or "" if that is unknown.
func usualIndexPlace() string {
	if folder := os.Getenv("KNOTEN_CACHE_DIR"); folder != "" {
		return filepath.Join(folder, pythonIndexName)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(cache, "knoten", "Cache", pythonIndexName)
	}
	return filepath.Join(cache, "knoten", pythonIndexName)
}

const (
	shownPerKind = 10
	everything   = -1
)

// findingTitles is in the order in which people should read them.
var findingTitles = []struct{ kind, title string }{
	{markdown.FindingNotIdentical, "NOT THE SAME after the import"},
	{markdown.FindingPrivateNote, "PRIVATE notes that were not found. Agents may be able to read their texts elsewhere"},
	{markdown.FindingSeemsHidden, "AGENTS CAN READ these notes, although a line in their files says that they are hidden"},
	{markdown.FindingHiddenToBeSafe, "Hidden from agents to be safe. Use `knoten unhide` if they may read them"},
	{markdown.FindingUnreadable, "Could not be read, so not imported"},
	{markdown.FindingRefused, "Cannot be stored, so not imported"},
	{markdown.FindingMissingFile, "In the Python index, but without a file"},
	{markdown.FindingNoFile, "Not a file, so not imported"},
	{markdown.FindingDifferent, "There already with another content, so not imported"},
	{markdown.FindingUnsent, "Changes that the server never got"},
	{markdown.FindingPermission, "Permissions that cannot be kept"},
	{markdown.FindingLinkTaken, "Links of your notes that lead to an imported note now"},
	{markdown.FindingAttachmentMissing, "Attachments that are not there"},
	{markdown.FindingIndexDiffers, "The Python index and the file differ"},
	{markdown.FindingNotInIndex, "Not in the Python index"},
	{markdown.FindingProperties, "Properties that could not all be kept"},
	{markdown.FindingID, "Other ids"},
	{markdown.FindingDate, "Other dates"},
	{markdown.FindingTitle, "Other titles"},
	{markdown.FindingAlias, "Aliases that could not be kept"},
	{markdown.FindingLinkLost, "Links that lead elsewhere or nowhere"},
	{markdown.FindingLinkAmbiguous, "Links that can mean several notes or files"},
	{markdown.FindingLinkKept, "Links to files that knoten does not follow"},
	{markdown.FindingAttachmentName, "Other names of attachments"},
	{markdown.FindingUnusedFile, "Files that no note uses, so not imported"},

	{markdown.FindingLinkToAttachment, "Links to files, which lead to attachments now"},
	{markdown.FindingValueType, "Notes with types of properties from the index"},
	{markdown.FindingHidden, "Notes that are hidden from agents, as before"},
	{markdown.FindingPlaceholder, "Placeholders for notes that the vault could not read, not imported"},
	{markdown.FindingSkipped, "Hidden folders, not read"},
}

// describeImport shows at most some findings of each kind. Routine ones are only counted, unless everything is asked for.
func describeImport(document importDocument, shown int) string {
	var text strings.Builder
	if document.Notice != nil {
		fmt.Fprintf(&text, "%s\n\n", *document.Notice)
	}
	describeCounts(&text, document)
	byKind := map[string][]markdown.Finding{}
	for _, found := range slices.Concat(document.NotImported, document.Different, document.Warnings, document.Changes) {
		byKind[found.Kind] = append(byKind[found.Kind], found)
	}
	var attention, routine strings.Builder
	isCut := false
	for _, kind := range findingTitles {
		findings := byKind[kind.kind]
		if len(findings) == 0 {
			continue
		}
		target, limit := &attention, shown
		if findings[0].IsRoutine() {
			target, limit = &routine, min(shown, 0)
		}
		fmt.Fprintf(target, "  %s: %d\n", kind.title, len(findings))
		if limit == everything {
			limit = len(findings)
		}
		for _, found := range findings[:min(limit, len(findings))] {
			fmt.Fprintf(target, "    %s: %s\n", oneLine(found.File), oneLine(found.Message))
		}
		if left := len(findings) - limit; left > 0 {
			isCut = true
			if limit > 0 {
				fmt.Fprintf(target, "    and %d more\n", left)
			}
		}
	}
	if attention.Len() > 0 {
		text.WriteString("\nTo look at\n" + attention.String())
	}
	if routine.Len() > 0 {
		text.WriteString("\nAs expected\n" + routine.String())
	}
	if isCut {
		text.WriteString("\nNot everything is shown. --report PATH writes all of it to a file\n")
	}
	return text.String()
}

// oneLine keeps a file name with a line break from looking like a line of the report.
func oneLine(text string) string { return strings.ReplaceAll(text, "\n", `\n`) }

func describeCounts(text *strings.Builder, document importDocument) {
	found, added := document.Notes, "added"
	switch {
	case document.DryRun:
		added = "to add"
		fmt.Fprintf(text, "Nothing was changed. An import of %s would do this:\n", document.Folder)
	case document.Complete:
		fmt.Fprintf(text, "Imported %s\n", document.Folder)
	default:
		fmt.Fprintf(text, "NOT EVERYTHING was imported from %s\n", document.Folder)
	}
	if document.DryRun && !document.Complete {
		text.WriteString("NOT EVERYTHING would be imported\n")
	}
	fmt.Fprintf(text, "  notes        %d found: %d %s, %d there already, %d there with another content, %d not imported\n",
		found.Found, found.Added, added, found.Present, found.Different, found.NotImported)
	if found.MissingFiles > 0 {
		fmt.Fprintf(text, "  missing      %d more are only in the Python index, without their file\n", found.MissingFiles)
	}
	if !document.DryRun {
		exception := ""
		if len(document.Changes) > 0 {
			exception = ", except for what is listed below"
		}
		fmt.Fprintf(text, "  compared     %d of the %d added notes are the same as their files%s\n", found.Verified, found.Added, exception)
	}
	if found.InTrash > 0 {
		fmt.Fprintf(text, "  trash        %d of the notes found were deleted. Their last change gets the date of the deletion\n", found.InTrash)
	}
	if found.TrashLeftOut > 0 {
		fmt.Fprintf(text, "  trash        %d deleted notes are left out\n", found.TrashLeftOut)
	}
	fmt.Fprintf(text, "  attachments  %d used: %d %s, %d there already, %d missing\n",
		document.Attachments.Found, document.Attachments.Added, added, document.Attachments.Present, document.Attachments.Missing)
	fmt.Fprintf(text, "  links        %d between notes: %d led to a note in the folder, %d do now\n",
		document.Links.Found, document.Links.LedBefore, document.Links.LeadAfter)
	kinds := []string{}
	for _, kind := range slices.Sorted(maps.Keys(document.Kinds)) {
		kinds = append(kinds, fmt.Sprintf("%d %s", document.Kinds[kind], kind))
	}
	if len(kinds) > 0 {
		fmt.Fprintf(text, "  kinds        %s\n", strings.Join(kinds, ", "))
	}
	if document.IndexPath != nil {
		fmt.Fprintf(text, "  index        %s\n", *document.IndexPath)
	}
}
