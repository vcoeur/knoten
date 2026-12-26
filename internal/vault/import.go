package vault

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// ImportOptions changes how a folder is imported.
type ImportOptions struct {
	// DryRun reads and reports, and writes nothing.
	DryRun bool
	// SkipTrash leaves out the notes in .trash.
	SkipTrash bool
	// Index is what the index of the Python version knows, or nil. It gives the true ids, titles and types of values.
	Index    *store.PythonIndex
	Progress ProgressFunc
}

// ImportReport says what an import did or, for a dry run, what it would do.
type ImportReport struct {
	Folder string `json:"folder"`
	DryRun bool   `json:"dry_run"`
	// PythonVault means that the Python version wrote the folder, and PythonIndex that its index was used. Without the index, the ids
	// are made from the paths, and stay for good.
	PythonVault bool `json:"python_vault"`
	PythonIndex bool `json:"python_index"`
	// Files counts every file that was found, notes or not.
	Files       int              `json:"files"`
	Notes       NoteCounts       `json:"notes"`
	Kinds       map[string]int   `json:"kinds"`
	Attachments AttachmentCounts `json:"attachments"`
	Links       LinkCounts       `json:"links"`
	// NotImported lists what is not in the database: files, notes and placeholders.
	NotImported []Finding `json:"not_imported"`
	// Different lists the notes that the database has with another content. They stay as they are.
	Different []Finding `json:"different"`
	// Changes lists what was imported in another form than in the folder.
	Changes []Finding `json:"changes"`
	// Warnings lists what is imported as it is, and still needs a look.
	Warnings []Finding `json:"warnings"`
}

// NoteCounts counts the files that hold a note.
type NoteCounts struct {
	Found int `json:"found"`
	// Added are the new notes, those in the trash included. For a dry run, it counts those that would be added.
	Added int `json:"added"`
	// Verified counts the added notes that were read again and are the same as their file.
	Verified  int `json:"verified"`
	Present   int `json:"present"`
	Different int `json:"different"`
	// NotImported includes the placeholders.
	NotImported  int `json:"not_imported"`
	Placeholders int `json:"placeholders"`
	// InTrash counts the found notes that were deleted, and TrashLeftOut those that SkipTrash left out, which are not found.
	InTrash      int `json:"in_trash"`
	TrashLeftOut int `json:"trash_left_out"`
	// MissingFiles are the notes that only the Python index knows. They are not found.
	MissingFiles int `json:"missing_files"`
}

// AttachmentCounts counts the different attachments that notes use.
type AttachmentCounts struct {
	Found   int `json:"found"`
	Added   int `json:"added"`
	Present int `json:"present"`
	Missing int `json:"missing"`
}

// LinkCounts counts the links between notes. Several links from one note to one title count once, and links from deleted notes
// do not count.
type LinkCounts struct {
	Found     int `json:"found"`
	LedBefore int `json:"led_before"`
	LeadAfter int `json:"lead_after"`
}

// Finding is one line of the report about one file.
type Finding struct {
	File string `json:"file"`
	// Kind is one of the Finding constants.
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// The kinds of findings.
const (
	// What is not imported.
	FindingPlaceholder = "placeholder"
	FindingUnreadable  = "unreadable"
	FindingRefused     = "refused"
	FindingUnusedFile  = "unused_file"
	FindingSkipped     = "skipped"
	FindingNoFile      = "not_a_file"   // Such as a symbolic link.
	FindingMissingFile = "missing_file" // The Python index knows it.
	// What differs.
	FindingDifferent    = "different"
	FindingNotIdentical = "not_identical"
	// What was changed.
	FindingTitle             = "title_changed"
	FindingAlias             = "alias_changed"
	FindingID                = "id_changed"
	FindingDate              = "date_changed"
	FindingProperties        = "properties_changed"
	FindingLinkToAttachment  = "link_to_attachment"
	FindingLinkLost          = "link_lost"
	FindingLinkKept          = "link_kept"
	FindingLinkAmbiguous     = "link_ambiguous"
	FindingAttachmentMissing = "attachment_missing"
	FindingAttachmentName    = "attachment_name_changed"
	FindingHidden            = "hidden"
	FindingValueType         = "value_type"
	FindingIndexDiffers      = "index_differs"
	FindingNotInIndex        = "not_in_index"
	// What to look at.
	FindingLinkTaken  = "link_taken_over"
	FindingPermission = "permission_lost"
	// FindingSeemsHidden is a note that agents can read although a line in its file says that it is hidden.
	FindingSeemsHidden = "seems_hidden"
	// FindingHiddenToBeSafe is a note that may be private, and FindingPrivateNote a private one whose text may be readable. Among the
	// changes, it is a note that is hidden and whose known text was not found. That alone does not make an import incomplete.
	FindingHiddenToBeSafe = "hidden_to_be_safe"
	FindingPrivateNote    = "private_note_not_found"
	FindingUnsent         = "unsent"
)

// IsRoutine tells whether a finding is expected in every import of its sort, so that nobody has to read it.
func (f Finding) IsRoutine() bool {
	return slices.Contains([]string{FindingPlaceholder, FindingSkipped, FindingLinkToAttachment, FindingHidden, FindingValueType}, f.Kind)
}

// IsComplete tells whether everything in the folder could be read, and every note is in the database as the folder has it. If not,
// the command should fail. So it should if a private note of the Python version may be readable under another name. Placeholders, files that nothing uses and hidden folders do not count: they are left out on purpose.
func (r ImportReport) IsComplete() bool {
	isLost := func(found Finding) bool {
		return slices.Contains([]string{FindingUnreadable, FindingRefused, FindingNoFile, FindingMissingFile}, found.Kind)
	}
	isPrivate := func(found Finding) bool { return found.Kind == FindingPrivateNote }
	return len(r.Different) == 0 && !slices.ContainsFunc(r.NotImported, isLost) && !slices.ContainsFunc(r.Warnings, isPrivate)
}

// ErrChangedMeanwhile means that a file changed while it was imported.
var ErrChangedMeanwhile = errors.New("a file changed during the import: run it again")

// ErrOtherIndex means that the Python index does not belong to the folder.
var ErrOtherIndex = errors.New("the index does not fit this folder: it is that of another vault, or too old")

// Import adds the notes of a folder to the notebook, and never changes the folder. It first reads everything and plans, then writes,
// then compares each new note with its file. Only the owner may do it.
//
// It can be stopped and run again: a note that is there already is not added a second time. After an error, the report tells what
// was done before it.
func Import(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer, folder string, options ImportOptions) (report ImportReport, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return ImportReport{}, err
	}
	if info, err := os.Stat(folder); err == nil && !info.IsDir() || errors.Is(err, fs.ErrNotExist) {
		return ImportReport{}, fmt.Errorf("%s: %w", folder, ErrNotFolder)
	}
	place, err := filepath.Abs(folder)
	if err == nil {
		place, err = filepath.EvalSymlinks(place)
	}
	if err != nil {
		return ImportReport{}, err
	}
	root, err := os.OpenRoot(place)
	if err != nil {
		return ImportReport{}, err
	}
	defer root.Close()
	run := newImporter(ctx, notebook, root, place, options)
	run.report.Folder = folder
	steps := []func() error{run.readIndex, run.scan, run.readFiles, run.matchIndex, run.readNotes, run.hidePrivateNotes, run.reportIndex, run.identify, run.compare, run.reportUnused}
	if options.DryRun {
		steps = append(steps, run.checkNotes, run.countLinks)
	} else {
		steps = append(steps, run.writeAttachments, run.writeNotes, run.verify, run.countLinks)
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return run.report, fmt.Errorf("import: %w", err)
		}
	}
	return run.report, nil
}

func newImporter(ctx context.Context, notebook *notes.Notebook, root *os.Root, place string, options ImportOptions) *importer {
	return &importer{ctx: ctx, notebook: notebook, root: root, place: place, options: options,
		others: map[string]bool{}, othersComposed: map[string][]string{}, othersByName: map[string][]string{}, exported: map[string]listedFile{}, exportedByHash: map[string]string{},
		index: map[string]store.PythonNote{}, isInFolder: map[string]bool{}, isLeftOut: map[string]bool{}, privateTexts: map[string]string{}, indexedAttachments: map[string]store.PythonAttachment{},
		isNote: map[string]bool{}, byName: map[string][]noteName{}, attachments: map[string]*sourceAttachment{}, attached: map[string]bool{},
		unreadable: map[string]bool{}, ids: map[string]bool{}, titles: map[string]*sourceFile{}, aliases: map[string]*sourceFile{},
		report: ImportReport{DryRun: options.DryRun, Kinds: map[string]int{},
			NotImported: []Finding{}, Different: []Finding{}, Changes: []Finding{}, Warnings: []Finding{}}}
}

func (i *importer) writeAttachments() error {
	names := slices.Sorted(maps.Keys(i.attachments))
	for position, name := range names {
		i.options.Progress.tell(StageAttachments, position, len(names))
		attachment := i.attachments[name]
		if attachment.isPresent {
			continue
		}
		file, err := i.root.Open(name)
		if err != nil {
			return err
		}
		added, err := i.notebook.AddAttachment(i.ctx, notes.Owner(), attachment.name, attachment.mediaType, file)
		err = errors.Join(err, file.Close())
		if isRefusal(err) {
			i.skip(name, FindingRefused, err.Error())
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if added.Hash != attachment.hash {
			return fmt.Errorf("%s: %w", name, ErrChangedMeanwhile)
		}
	}
	i.options.Progress.tell(StageAttachments, len(names), len(names))
	return nil
}

// checkNotes finds in a dry run what an import would refuse when it writes.
func (i *importer) checkNotes() error {
	for _, file := range i.files {
		if file.plan != planAdd {
			continue
		}
		note, err := i.load(file)
		if err == nil {
			err = i.notebook.CheckImport(i.ctx, notes.Owner(), note.Imported)
		}
		if isRefusal(err) {
			i.refuse(file, FindingRefused, err.Error())
			i.report.Notes.Added--
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
	}
	return nil
}

func (i *importer) writeNotes() error {
	planned := slices.DeleteFunc(slices.Clone(i.files), func(file *sourceFile) bool { return file.plan != planAdd })
	i.report.Notes.Added = 0 // Until now, it told how many are planned.
	for position, file := range planned {
		i.options.Progress.tell(StageWrite, position, len(planned))
		if err := i.writeNote(file); err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
	}
	i.options.Progress.tell(StageWrite, len(planned), len(planned))
	return nil
}

func (i *importer) writeNote(file *sourceFile) error {
	note, err := i.load(file)
	if err != nil {
		return err
	}
	_, err = i.notebook.Import(i.ctx, notes.Owner(), note.Imported)
	if isRefusal(err) {
		i.refuse(file, FindingRefused, err.Error())
		return nil
	}
	if err != nil {
		return err
	}
	i.report.Notes.Added++
	file.isWritten = true
	return nil
}

// isRefusal tells whether an error is about one note, so that the import can go on with the others.
func isRefusal(err error) bool {
	for _, refusal := range []error{notes.ErrTooLong, notes.ErrBadText, notes.ErrBadTitle, notes.ErrBadKind, notes.ErrTitleTaken,
		notes.ErrBadImport, notes.ErrBadProperties, notes.ErrBadAttachment} {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}

// verify reads each new note back, and compares it with its file and with the plan.
func (i *importer) verify() error {
	written := slices.DeleteFunc(slices.Clone(i.files), func(file *sourceFile) bool { return !file.isWritten })
	for position, file := range written {
		i.options.Progress.tell(StageVerify, position, len(written))
		differences, err := i.verifyNote(file)
		if err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
		if len(differences) > 0 {
			i.report.Different = append(i.report.Different, Finding{file.path, FindingNotIdentical,
				"the new note is not the same as its file: " + strings.Join(differences, ", ")})
			continue
		}
		i.report.Notes.Verified++
	}
	i.options.Progress.tell(StageVerify, len(written), len(written))
	return nil
}

// verifyNote does not make the text again as it was made for writing, which would repeat a mistake. It goes back from the stored
// text to that of the file.
func (i *importer) verifyNote(file *sourceFile) (differences []string, err error) {
	content, err := i.readAgain(file)
	if err != nil {
		return nil, err
	}
	stored, err := i.notebook.Get(i.ctx, notes.Owner(), file.note.ID)
	if err != nil {
		return nil, err
	}
	planned := file.note
	planned.Content.Body = stored.Body
	differences = planned.differences(stored)
	original, isComplete := withoutReplacements(stored.Body, file.replaced)
	if start, isEnd := strings.CutSuffix(content, original); !isComplete || !isEnd || !isFrontMatter(start) {
		differences = append(differences, "text")
	}
	for _, hash := range attachmentsOf(file.replaced) {
		if _, err := i.notebook.Attachment(i.ctx, notes.Owner(), hash); errors.Is(err, notes.ErrNotFound) {
			differences = append(differences, "attachment "+hash)
		} else if err != nil {
			return nil, err
		}
	}
	return differences, nil
}

func attachmentsOf(replaced []replacement) []string {
	texts := []string{}
	for _, link := range replaced {
		texts = append(texts, link.after)
	}
	return attachmentsIn(texts...)
}

// withoutReplacements puts the links back that were in a text before. It returns false if one of the new links is not there.
func withoutReplacements(body string, replaced []replacement) (original string, isComplete bool) {
	var text strings.Builder
	position := 0
	for _, link := range replaced {
		if link.start < position || link.start > len(body) || !strings.HasPrefix(body[link.start:], link.after) {
			return "", false
		}
		text.WriteString(body[position:link.start] + link.before)
		position = link.start + len(link.after)
	}
	text.WriteString(body[position:])
	return text.String(), true
}

// isFrontMatter tells whether what stands before a text is only the properties, or nothing.
func isFrontMatter(start string) bool {
	start = strings.TrimPrefix(start, "\ufeff")
	return start == "" || strings.HasPrefix(start, "---") && strings.HasSuffix(strings.TrimRight(start, "\r\n"), "\n---")
}

// countLinks compares where the links between the notes led in the folder with where they lead in the notebook. For a dry run, it
// works that out from the plan.
func (i *importer) countLinks() error {
	leadsTo := map[string]string{} // The id for each target that was looked up.
	for _, file := range i.files {
		if file.plan == planNothing || file.note.inTrash {
			continue
		}
		for _, link := range file.links {
			i.report.Links.Found++
			if len(link.to) > 0 {
				i.report.Links.LedBefore++
			}
			id, isKnown := leadsTo[link.target]
			if !isKnown {
				var err error
				if id, err = i.resolve(link.target); err != nil {
					return err
				}
				leadsTo[link.target] = id
			}
			if id != "" {
				i.report.Links.LeadAfter++
			}
			switch {
			case len(link.to) == 0:
			case id == "":
				i.change(file, FindingLinkLost, "[["+link.target+"]] led to "+pathsOf(link.to)+" and leads nowhere now")
			case len(link.to) > 1:
				i.change(file, FindingLinkAmbiguous, "[["+link.target+"]] can mean "+pathsOf(link.to)+", and leads to "+i.describe(id)+" now")
			case id != link.to[0].storedID():
				i.change(file, FindingLinkLost, "[["+link.target+"]] led to "+link.to[0].path+" and leads to "+i.describe(id)+" now")
			}
		}
	}
	return nil
}

// describe names a note by its file, if it has one.
func (i *importer) describe(id string) string {
	for _, file := range i.files {
		if file.storedID() == id {
			return file.path
		}
	}
	return "the note " + id
}

// resolve finds where a link leads, in the order of internal/notes: first a title, then an alias. A dry run also knows the notes
// that would be added.
func (i *importer) resolve(target string) (id string, err error) {
	key := foldTitle(target)
	found, err := i.notebook.Resolve(i.ctx, notes.Owner(), target)
	if isRefusal(err) {
		return "", nil
	}
	if err != nil && !errors.Is(err, notes.ErrNotFound) {
		return "", err
	}
	if !i.options.DryRun {
		return found.ID, nil
	}
	if file := i.titles[key]; file != nil && file.plan != planNothing {
		return file.storedID(), nil
	}
	if file := i.aliases[key]; file != nil && file.plan != planNothing && foldTitle(found.Title) != key {
		return file.storedID(), nil
	}
	return found.ID, nil
}
