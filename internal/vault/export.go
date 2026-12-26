package vault

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// ExportOptions changes what an export holds.
type ExportOptions struct {
	// IncludeHidden also writes the hidden notes. Every program that can read the folder can then read them.
	IncludeHidden bool
	Progress      ProgressFunc
}

// ExportReport says what an export did.
type ExportReport struct {
	Folder string `json:"folder"`
	// Notes and Attachments count what the folder should hold after the export.
	Notes       int `json:"notes"`
	Attachments int `json:"attachments"`
	// Written and Removed count files.
	Written int `json:"written"`
	Removed int `json:"removed"`
	// HiddenLeftOut counts the hidden notes that are not in the folder.
	HiddenLeftOut int `json:"hidden_left_out"`
	// Recreated lists the files that someone had deleted and that are there again.
	Recreated []string `json:"recreated"`
	// Untouched lists the files that knoten found and left alone.
	Untouched []UntouchedFile `json:"untouched"`
	// NotWritten lists the notes whose current text is not in the folder.
	NotWritten []NotWritten `json:"not_written"`
	// MissingAttachments lists the attachments that a note mentions and that cannot be written.
	MissingAttachments []MissingAttachment `json:"missing_attachments"`
}

// UntouchedFile is a file in the folder that is not as knoten wrote it.
type UntouchedFile struct {
	File string `json:"file"`
	// Reason is FileChanged, FileAdded or FileHidden.
	Reason string `json:"reason"`
}

// Reasons why an export leaves a file alone.
const (
	FileChanged = "changed"
	FileAdded   = "added"
	// FileHidden is a changed file whose note is hidden now. It should not be in the folder, but only a person can remove it.
	FileHidden = "changed_and_hidden"
)

// NotWritten is a note that an export could not write.
type NotWritten struct {
	NoteID string `json:"note_id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// MissingAttachment is an attachment that a note mentions, and that does not exist or is damaged.
type MissingAttachment struct {
	Hash   string `json:"hash"`
	NoteID string `json:"note_id"`
	// IsDamaged means that the database has the attachment, but not its right content.
	IsDamaged bool `json:"is_damaged"`
}

// IsComplete tells whether the folder now holds what it should and nothing else. If not, the command should fail.
//
// An attachment that does not exist is not counted: the text attachment:<hash> can also be an example.
func (r ExportReport) IsComplete() bool {
	isDamaged := func(missing MissingAttachment) bool { return missing.IsDamaged }
	return len(r.Untouched) == 0 && len(r.NotWritten) == 0 && !slices.ContainsFunc(r.MissingAttachments, isDamaged)
}

// Export writes every live note that the viewer may see to a folder of Markdown files, and brings an earlier export up to date.
// The folder must be missing, empty or an earlier export. Files that someone changed or added stay as they are.
//
// It can be stopped at any moment and run again. After an error, the report tells what was done before it.
func Export(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer, folder string, options ExportOptions) (report ExportReport, err error) {
	export, err := startExport(ctx, notebook, viewer, folder, options)
	if err != nil {
		return ExportReport{}, err
	}
	defer func() { err = errors.Join(err, export.folder.close()) }()
	return export.pass(ctx, false)
}

type exporter struct {
	notebook *notes.Notebook
	viewer   notes.Viewer
	folder   *exportFolder
	name     string
	options  ExportOptions

	// These are for one pass.
	report ExportReport
	used   map[string]string // The path that has each name key.
	byNote map[string][]string
	needed map[string]string // For each attachment, a note that mentions it.
	hidden map[string]bool   // The ids of the notes that are left out.
}

func startExport(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer, name string, options ExportOptions) (*exporter, error) {
	if _, err := notebook.List(ctx, viewer, notes.Filter{}, notes.Page{Limit: 1}); err != nil {
		return nil, err // Before a folder is made for a viewer or a database that does not work.
	}
	folder, err := openExport(name)
	if err != nil {
		return nil, fmt.Errorf("export: %w", err)
	}
	return &exporter{notebook: notebook, viewer: viewer, folder: folder, name: name, options: options}, nil
}

// pass brings the folder up to date once. If it trusts the dates, it reads only the notes whose date has changed.
func (e *exporter) pass(ctx context.Context, trustsDates bool) (ExportReport, error) {
	e.report = ExportReport{Folder: e.name, Recreated: []string{}, Untouched: []UntouchedFile{}, NotWritten: []NotWritten{},
		MissingAttachments: []MissingAttachment{}}
	e.needed, e.byNote, e.hidden = map[string]string{}, map[string][]string{}, map[string]bool{}
	all, err := listNotes(ctx, e.notebook, e.viewer)
	if err != nil {
		return e.report, err
	}
	var foreign []string
	if e.used, foreign, err = e.folder.scan(); err != nil {
		return e.report, err
	}
	for name, file := range e.folder.files {
		if file.Note != "" {
			e.byNote[file.Note] = append(e.byNote[file.Note], name)
		}
	}
	wanted := map[string]notes.Summary{}
	for _, note := range all {
		if note.Hidden && !e.options.IncludeHidden {
			e.report.HiddenLeftOut++
			e.hidden[note.ID] = true
			continue
		}
		wanted[note.ID] = note
	}
	// First, so that a new note can have the file name of one that is gone.
	for _, id := range slices.Sorted(maps.Keys(e.byNote)) {
		if _, isWanted := wanted[id]; !isWanted {
			if err := e.removeFiles(e.byNote[id]); err != nil {
				return e.report, err
			}
		}
	}
	ordered := slices.SortedFunc(maps.Values(wanted), func(a, b notes.Summary) int {
		return cmp.Or(a.Created.Compare(b.Created), strings.Compare(a.ID, b.ID))
	})
	for position, note := range ordered {
		if err := ctx.Err(); err != nil {
			return e.report, err
		}
		e.options.Progress.tell(StageExport, position, len(ordered))
		if err := e.exportNote(ctx, note, trustsDates); err != nil {
			return e.report, fmt.Errorf("export note %s: %w", note.ID, err)
		}
	}
	e.options.Progress.tell(StageExport, len(ordered), len(ordered))
	if err := e.exportAttachments(ctx); err != nil {
		return e.report, err
	}
	for _, name := range foreign {
		if _, isAdopted := e.folder.files[name]; !isAdopted {
			e.leave(name, FileAdded)
		}
	}
	slices.SortFunc(e.report.Untouched, func(a, b UntouchedFile) int { return strings.Compare(a.File, b.File) })
	return e.report, e.folder.saveIfChanged()
}

// listNotes returns every live note. A list comes in pages, so it starts again if a change may have moved a note from one page
// to another meanwhile: a note that is missed here would lose its file.
func listNotes(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer) (map[string]notes.Summary, error) {
	const attempts, pageSize = 10, 500
	for range attempts {
		found := map[string]notes.Summary{}
		first, err := notebook.List(ctx, viewer, notes.Filter{}, notes.Page{Limit: pageSize})
		if err != nil {
			return nil, err
		}
		page, isSteady := first, true
		for offset := pageSize; isSteady; offset += pageSize {
			for _, note := range page.Notes {
				found[note.ID] = note
			}
			if offset >= first.Total {
				break
			}
			if page, err = notebook.List(ctx, viewer, notes.Filter{}, notes.Page{Offset: offset, Limit: pageSize}); err != nil {
				return nil, err
			}
			isSteady = page.Total == first.Total
		}
		if isSteady && len(found) == first.Total {
			return found, nil
		}
	}
	return nil, errRestless
}

func (e *exporter) leave(name, reason string) {
	e.report.Untouched = append(e.report.Untouched, UntouchedFile{name, reason})
}

func (e *exporter) removeFiles(names []string) error {
	for _, name := range names {
		err := e.folder.remove(name)
		if errors.Is(err, errForeign) {
			reason := FileChanged
			if e.hidden[e.folder.files[name].Note] {
				reason = FileHidden
			}
			e.leave(name, reason)
			continue
		}
		if err != nil {
			return err
		}
		delete(e.used, nameKey(name))
		e.report.Removed++
	}
	return nil
}

func (e *exporter) exportNote(ctx context.Context, summary notes.Summary, trustsDates bool) error {
	current := e.byNote[summary.ID]
	slices.Sort(current)
	isMissing := false
	for _, name := range current {
		state, err := e.folder.state(name)
		if err != nil {
			return err
		}
		switch state {
		case fileChanged:
			return e.keepChanged(ctx, summary, name)
		case fileMissing:
			isMissing = true
		}
	}
	names := noteFileNames(summary.Title, summary.ID)
	if trustsDates && len(current) == 1 && !isMissing && slices.Contains(names, current[0]) {
		if file := e.folder.files[current[0]]; file.Updated.Equal(summary.Updated) {
			e.need(file.Attachments, summary.ID)
			e.report.Notes++
			return nil
		}
	}
	note, err := e.notebook.Get(ctx, e.viewer, summary.ID)
	if errors.Is(err, notes.ErrNotFound) || err == nil && (note.InTrash() || note.Hidden && !e.options.IncludeHidden) {
		e.hidden[summary.ID] = err == nil && note.Hidden
		return e.removeFiles(current) // Since the list was made.
	}
	if errors.Is(err, store.ErrDamaged) {
		e.report.Notes++
		e.notWritten(summary, err.Error())
		for _, name := range current {
			e.need(e.folder.files[name].Attachments, summary.ID)
		}
		return nil
	}
	if err != nil {
		return err
	}
	e.report.Notes++
	text, err := renderNote(note)
	if err != nil {
		e.notWritten(summary, err.Error())
		return nil
	}
	file := listedFile{Note: note.ID, Updated: note.Updated, Attachments: attachmentsIn(note.Body, note.Properties.String())}
	e.need(file.Attachments, note.ID)
	file.Path = e.chooseName(noteFileNames(note.Title, note.ID), note.ID, hashOfText(text))
	if file.Path == "" {
		e.notWritten(summary, "every file name for it is taken")
		return nil
	}
	isWritten, err := e.write(file, hashOfText(text), func(target io.Writer) error {
		_, err := io.WriteString(target, text)
		return err
	})
	if err != nil {
		return err
	}
	if !isWritten {
		e.notWritten(summary, "a file that knoten did not write is in the way: "+file.Path)
		return nil
	}
	if isMissing {
		e.report.Recreated = append(e.report.Recreated, file.Path)
	}
	return e.removeFiles(slices.DeleteFunc(current, func(name string) bool { return name == file.Path }))
}

func (e *exporter) notWritten(note notes.Summary, reason string) {
	e.report.NotWritten = append(e.report.NotWritten, NotWritten{note.ID, note.Title, reason})
}

// keepChanged leaves a note alone whose file was changed by hand. It is a problem to report even if the note is still the same.
func (e *exporter) keepChanged(ctx context.Context, summary notes.Summary, name string) error {
	e.leave(name, FileChanged)
	note, err := e.notebook.Get(ctx, e.viewer, summary.ID)
	if err != nil {
		if errors.Is(err, notes.ErrNotFound) {
			return nil
		}
		return err
	}
	e.report.Notes++
	e.need(attachmentsIn(note.Body, note.Properties.String()), note.ID)
	if text, err := renderNote(note); err == nil {
		file := e.folder.files[name]
		found, err := e.folder.hashOf(name)
		if err != nil {
			return err
		}
		if found == hashOfText(text) { // Someone made the change that the note had, or a power cut lost the end of the list.
			e.report.Untouched = e.report.Untouched[:len(e.report.Untouched)-1]
			file.Updated, file.Attachments = note.Updated, attachmentsIn(note.Body, note.Properties.String())
			return e.adopt(file, found)
		}
	}
	e.notWritten(note.Summary, "its file was changed by hand: "+name)
	return nil
}

func (e *exporter) need(hashes []string, noteID string) {
	for _, hash := range hashes {
		if _, isKnown := e.needed[hash]; !isKnown {
			e.needed[hash] = noteID
		}
	}
}

// chooseName keeps the present name of a note if its title still allows it. Otherwise it takes the first name that is free, or
// that has the same content already. It returns "" if there is none.
func (e *exporter) chooseName(names []string, id, contentHash string) string {
	keys := map[string]bool{}
	for _, name := range names {
		keys[nameKey(name)] = true
	}
	for _, name := range e.byNote[id] {
		if keys[nameKey(name)] {
			return name
		}
	}
	for _, name := range names {
		user, isUsed := e.used[nameKey(name)]
		if !isUsed {
			return name
		}
		if _, isListed := e.folder.files[user]; !isListed && user == name {
			if found, _ := e.folder.hashOf(name); found == contentHash {
				return name
			}
		}
	}
	return ""
}

// write puts a file in its place unless it has this content already. It returns false if another file is in the way.
func (e *exporter) write(file listedFile, contentHash string, write func(io.Writer) error) (isWritten bool, err error) {
	found, err := e.folder.hashOf(file.Path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	e.used[nameKey(file.Path)] = file.Path
	if err == nil && found == contentHash {
		return true, e.adopt(file, contentHash)
	}
	err = e.folder.put(file, write)
	if errors.Is(err, errForeign) {
		e.leave(file.Path, FileChanged)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	e.report.Written++
	return true, nil
}

// adopt puts a file in the list that has the right content already.
func (e *exporter) adopt(file listedFile, contentHash string) error {
	info, err := e.folder.root.Lstat(file.Path)
	if err != nil {
		return err
	}
	file.SHA256, file.Size, file.Modified = contentHash, info.Size(), info.ModTime().UnixNano()
	previous, isListed := e.folder.files[file.Path]
	isSame := isListed && previous.SHA256 == file.SHA256 && previous.Modified == file.Modified && previous.Updated.Equal(file.Updated) &&
		slices.Equal(previous.Attachments, file.Attachments) && previous.Name == file.Name && previous.MediaType == file.MediaType
	if !isSame {
		e.folder.files[file.Path] = file
		e.folder.isChanged = true
	}
	return nil
}

func (e *exporter) exportAttachments(ctx context.Context) error {
	present := map[string][]string{} // The paths of each attachment in the list.
	for name, file := range e.folder.files {
		if file.Note == "" {
			present[file.SHA256] = append(present[file.SHA256], name)
		}
	}
	hashes := slices.Sorted(maps.Keys(e.needed))
	for position, hash := range hashes {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.options.Progress.tell(StageAttachments, position, len(hashes))
		if err := e.exportAttachment(ctx, hash, present[hash]); err != nil {
			return fmt.Errorf("export attachment %s: %w", hash, err)
		}
	}
	e.options.Progress.tell(StageAttachments, len(hashes), len(hashes))
	for hash, names := range present {
		if _, isNeeded := e.needed[hash]; !isNeeded {
			if err := e.removeFiles(names); err != nil {
				return err
			}
		}
	}
	e.folder.root.Remove(attachmentsFolder) // Fails if it still has files, which is right.
	return nil
}

// nameViewer sees the names of attachments that the folder may show. A hidden note can have given one its first name.
func (e *exporter) nameViewer() notes.Viewer {
	if e.options.IncludeHidden {
		return e.viewer
	}
	return notes.Agent("export", notes.ReadAccess)
}

func (e *exporter) exportAttachment(ctx context.Context, hash string, present []string) error {
	slices.Sort(present)
	same, isMissing := []string{}, false
	for _, name := range present {
		state, err := e.folder.state(name)
		if err != nil {
			return err
		}
		switch state {
		case fileSame:
			same = append(same, name)
		case fileChanged:
			e.leave(name, FileChanged)
			return nil
		case fileMissing:
			isMissing = true
		}
	}
	attachment, err := e.notebook.Attachment(ctx, e.nameViewer(), hash)
	if errors.Is(err, notes.ErrNotFound) {
		if len(same) > 0 {
			e.report.Attachments++
			return nil
		}
		e.report.MissingAttachments = append(e.report.MissingAttachments, MissingAttachment{hash, e.needed[hash], false})
		return nil
	}
	if err != nil {
		return err
	}
	file := listedFile{Path: path.Join(attachmentsFolder, attachmentFileName(hash, attachment.Name)), Name: attachment.Name, MediaType: attachment.MediaType}
	others := slices.DeleteFunc(slices.Clone(present), func(name string) bool { return name == file.Path })
	if slices.Contains(same, file.Path) {
		e.report.Attachments++
		if err := e.adopt(file, hash); err != nil {
			return err
		}
		return e.removeFiles(others)
	}
	if err := e.folder.root.Mkdir(attachmentsFolder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	isWritten, err := e.write(file, hash, func(target io.Writer) error {
		_, err := e.notebook.ReadAttachment(ctx, e.viewer, hash, target)
		return err
	})
	if errors.Is(err, store.ErrDamaged) {
		e.report.MissingAttachments = append(e.report.MissingAttachments, MissingAttachment{hash, e.needed[hash], true})
		return nil
	}
	if err != nil || !isWritten {
		return err
	}
	e.report.Attachments++
	if isMissing && len(same) == 0 {
		e.report.Recreated = append(e.report.Recreated, file.Path)
	}
	return e.removeFiles(others)
}

// attachmentPattern finds what internal/notes takes for a mention of an attachment.
var attachmentPattern = regexp.MustCompile(`(?i)attachment:([0-9a-f]{64})`)

func attachmentsIn(texts ...string) (hashes []string) {
	for _, text := range texts {
		for _, match := range attachmentPattern.FindAllStringSubmatch(text, -1) {
			hashes = append(hashes, strings.ToLower(match[1]))
		}
	}
	slices.Sort(hashes)
	return slices.Compact(hashes)
}

// FollowOptions changes how a folder is kept up to date.
type FollowOptions struct {
	ExportOptions
	// Interval is the time between two looks at the notes. Zero means one second.
	Interval time.Duration
	// FullInterval is the time between two complete comparisons, which find what a look can miss. Zero means a minute.
	FullInterval time.Duration
	// Report gets the report of the first export, and then of each one that changed a file or found something new to report.
	Report func(ExportReport)
	// Problem gets an error that may pass, such as a full disk, once until it changes. The next look tries again.
	Problem func(error)
}

// Follow exports the notes and then keeps the folder up to date, until the context ends. It then returns nil. No other export
// can use the folder meanwhile.
func Follow(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer, folder string, options FollowOptions) (err error) {
	export, err := startExport(ctx, notebook, viewer, folder, options.ExportOptions)
	if err != nil {
		return err
	}
	defer func() {
		if ctx.Err() != nil {
			err = nil
		}
		err = errors.Join(err, export.folder.close())
	}()
	ticker := time.NewTicker(cmp.Or(options.Interval, time.Second))
	defer ticker.Stop()
	fullInterval := cmp.Or(options.FullInterval, time.Minute)
	var seen glance
	var lastFull time.Time
	var previous ExportReport
	update := func() error {
		now, err := look(ctx, notebook, viewer)
		if err != nil {
			return err
		}
		isFull := time.Since(lastFull) >= fullInterval
		if !isFull && now == seen {
			return nil
		}
		report, err := export.pass(ctx, !isFull)
		if err != nil {
			return err
		}
		seen = now
		isFirst := lastFull.IsZero()
		if isFull {
			lastFull = time.Now()
		}
		if options.Report != nil && (isFirst || report.isNews(previous)) {
			options.Report(report)
		}
		previous = report
		return nil
	}
	lastProblem := ""
	for {
		err := update()
		switch {
		case err == nil:
			lastProblem = ""
		case errors.Is(err, errRestless):
		case lastFull.IsZero() || !mayPass(err): // A person still looks at the first export.
			return err
		case problemOf(err) != lastProblem:
			lastProblem = problemOf(err)
			if options.Problem != nil {
				options.Problem(err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// problemOf is what an error says without the names of files, because a file that is being written has another name each time.
func problemOf(err error) string {
	var pathError *fs.PathError
	var linkError *os.LinkError
	switch {
	case errors.As(err, &pathError):
		return pathError.Op + ": " + pathError.Err.Error()
	case errors.As(err, &linkError):
		return linkError.Op + ": " + linkError.Err.Error()
	}
	return err.Error()
}

func mayPass(err error) bool {
	var pathError *fs.PathError
	var linkError *os.LinkError
	return errors.As(err, &pathError) || errors.As(err, &linkError) || errors.Is(err, store.ErrInUse)
}

func (r ExportReport) isNews(previous ExportReport) bool {
	return r.Written+r.Removed > 0 || !slices.Equal(r.Untouched, previous.Untouched) || !slices.Equal(r.NotWritten, previous.NotWritten) ||
		!slices.Equal(r.MissingAttachments, previous.MissingAttachments)
}

// glance is what changes with almost every change to the notes, and is quick to read. It misses a change that has an earlier
// date than another note, as after the clock was set back.
type glance struct {
	live, trashed       int
	latest, lastTrashed notes.Summary
}

func look(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer) (seen glance, err error) {
	page := notes.Page{Limit: 1}
	live, err := notebook.List(ctx, viewer, notes.Filter{}, page)
	if err != nil {
		return glance{}, err
	}
	trash, err := notebook.Trash(ctx, viewer, page)
	if err != nil {
		return glance{}, err
	}
	seen.live, seen.trashed = live.Total, trash.Total
	if len(live.Notes) > 0 {
		seen.latest = live.Notes[0]
	}
	if len(trash.Notes) > 0 {
		seen.lastTrashed = trash.Notes[0].Summary
	}
	return seen, nil
}
