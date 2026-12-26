package vault

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// importer reads a folder and plans what to do with each file. No body stays in memory: a file is read again when it is needed,
// and its hash shows whether it is still the same.
type importer struct {
	ctx      context.Context
	notebook *notes.Notebook
	root     *os.Root
	place    string // The folder, as an absolute path.
	options  ImportOptions
	report   ImportReport

	files []*sourceFile
	// others has the paths of the files that are not notes. The other two find them by their path in composed Unicode, which several
	// can share, and by their name alone.
	others         map[string]bool
	othersComposed map[string][]string
	othersByName   map[string][]string
	exported       map[string]listedFile // From the list of an export, by path.
	// exportedByHash has the files in the attachments folder of an export, by the hash in their name.
	exportedByHash map[string]string
	// index has the notes of the Python index by path, and indexedAttachments its attachments by the name of their file.
	index              map[string]store.PythonNote
	indexedAttachments map[string]store.PythonAttachment
	isInFolder         map[string]bool // The paths in the index whose note has a file, there or elsewhere.
	isLeftOut          map[string]bool // The paths of the files that SkipTrash leaves out.
	// privateTexts has the hashes of the texts that agents must not read, and where each one is in the folder.
	privateTexts map[string]string

	isNote      map[string]bool       // The paths of all Markdown files.
	byName      map[string][]noteName // The live notes, by the folded names that links in the folder use.
	attachments map[string]*sourceAttachment
	attached    map[string]bool // The hashes of the attachments.
	unreadable  map[string]bool // Files that could not be read as an attachment, and are reported.

	ids             map[string]bool        // Of every file, and of the notes in the notebook that a file turned out to be.
	titles, aliases map[string]*sourceFile // What will lead to each new or present live note.
}

type plan int

const (
	planNothing plan = iota // Not imported.
	planAdd
	planPresent
	planDifferent
)

// origin is what a file is. Only its own content tells, not its place.
type origin int

const (
	fromElsewhere  origin = iota
	fromExport            // `knoten export` wrote it.
	fromPythonFile        // The Python version wrote it.
)

type sourceFile struct {
	path   string
	origin origin
	// problem is why the file cannot be read, or nil.
	problem error
	matter  frontMatter
	// saysPlaceholder means that the text is that of a placeholder.
	saysPlaceholder bool
	// saysHidden means that a line of the properties says that the note is hidden, or any line if the properties cannot be read.
	saysHidden bool
	// seemsHidden means that a line anywhere in the file looks as if it says so. That only gives a warning.
	seemsHidden bool
	// hidingKind and hidingReason are the finding that tells why the note is hidden, or empty.
	hidingKind, hidingReason string
	// givenID is the id in the file or in its name, which can be any text, and textHashes are those of textHashes.
	givenID    string
	textHashes []string
	// name is the title that the file name gives, or that the Python index knows.
	name string
	// oldName is the title in the index if someone renamed the file.
	oldName   string
	known     *store.PythonNote // From the Python index, or nil.
	hash      string
	modified  time.Time
	bodyStart int
	// note has everything except the body.
	note noteFile
	// isExact means that knoten wrote the file, so nothing in the body may be replaced.
	isExact bool
	// hasOwnID means that the id is in the file or in its name.
	hasOwnID bool
	idSeed   string
	// attachment is the path of the content of a file note of the Python version.
	attachment string
	links      []noteLink
	replaced   []replacement

	plan      plan
	presentID string // Of the note that is there already, if it is not note.ID.
	isWritten bool
}

func (f *sourceFile) storedID() string { return cmp.Or(f.presentID, f.note.ID) }

type noteLink struct {
	target string
	to     []*sourceFile // Where it leads in the folder. More than one if that is not clear.
}

// replacement is a link to an attachment that was put in a body.
type replacement struct {
	start         int // In the new body.
	before, after string
}

type sourceAttachment struct {
	hash, name, mediaType string
	isPresent             bool
}

func (i *importer) change(file *sourceFile, kind, message string) {
	i.report.Changes = append(i.report.Changes, Finding{file.path, kind, message})
}

func (i *importer) warn(name, kind, message string) {
	i.report.Warnings = append(i.report.Warnings, Finding{name, kind, message})
}

func (i *importer) skip(name, kind, message string) {
	i.report.NotImported = append(i.report.NotImported, Finding{name, kind, message})
}

func (i *importer) refuse(file *sourceFile, kind, message string) {
	i.skip(file.path, kind, message)
	i.report.Notes.NotImported++
	file.plan = planNothing
}

var exportedAttachment = regexp.MustCompile(`^` + attachmentsFolder + `/[0-9a-f]{64} [^/]+$`)

// scan lists the files. It follows no symbolic link, because it could lead outside the folder.
func (i *importer) scan() error {
	return fs.WalkDir(i.root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		if err != nil {
			if name == "." {
				return err
			}
			i.skip(name, FindingUnreadable, err.Error())
			return nil
		}
		if entry.IsDir() {
			switch {
			case name == ownFolder:
				i.readExportList()
				return fs.SkipDir
			case strings.HasPrefix(entry.Name(), ".") && name != "." && name != trashFolder && name != pythonAttachmentsFolder:
				i.skip(name+"/", FindingSkipped, "folders with a dot at the start of their name are not read")
				return fs.SkipDir
			}
			return nil
		}
		i.report.Files++
		if !entry.Type().IsRegular() {
			i.skip(name, FindingNoFile, "it is a symbolic link or something else that is not a file")
			return nil
		}
		extension := path.Ext(name)
		if !isMarkdown(name) || strings.HasPrefix(name, pythonAttachmentsFolder+"/") || exportedAttachment.MatchString(name) {
			key := norm.NFC.String(name)
			i.others[name] = true
			i.othersComposed[key] = append(i.othersComposed[key], name)
			base := strings.ToLower(path.Base(key))
			i.othersByName[base] = append(i.othersByName[base], name)
			if exportedAttachment.MatchString(name) {
				hash, _, _ := strings.Cut(path.Base(name), " ")
				i.exportedByHash[hash] = name
			}
			return nil
		}
		i.isNote[name] = true
		isInTrash := strings.HasPrefix(name, trashFolder+"/")
		if isInTrash && i.options.SkipTrash {
			i.report.Notes.TrashLeftOut++
			i.isLeftOut[name] = true
			return nil
		}
		file := &sourceFile{path: name, name: strings.TrimSuffix(path.Base(name), extension)}
		file.note.inTrash = isInTrash
		if match := trashName.FindStringSubmatch(file.name); isInTrash && match != nil {
			file.name, file.note.ID, file.hasOwnID = match[1], match[2], true
		}
		i.files = append(i.files, file)
		return nil
	})
}

func isMarkdown(name string) bool {
	extension := path.Ext(name)
	return strings.EqualFold(extension, noteExtension) || strings.EqualFold(extension, ".markdown")
}

func (i *importer) readExportList() {
	list, err := readFileList(i.root)
	if err != nil {
		i.skip(listName, FindingUnreadable, "attachments get the names and types that their files show: "+err.Error())
		return
	}
	for _, file := range list {
		i.exported[file.Path] = file
	}
}

// readFiles reads each Markdown file and decides what it is, before anything else is looked at.
func (i *importer) readFiles() error {
	for position, file := range i.files {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		i.options.Progress.tell(StageRead, position, len(i.files))
		file.problem = i.readFile(file)
	}
	i.options.Progress.tell(StageRead, len(i.files), len(i.files))
	return nil
}

func (i *importer) readFile(file *sourceFile) error {
	file.givenID = file.note.ID
	info, err := i.root.Stat(file.path)
	if err != nil {
		return err
	}
	if info.Size() > notes.MaxBodySize+maxFrontMatter {
		return fmt.Errorf("it has %d bytes, which is too long for a note", info.Size())
	}
	bytes, err := i.root.ReadFile(file.path)
	if err != nil {
		return err
	}
	content := string(bytes)
	if !utf8.ValidString(content) {
		return notes.ErrBadText
	}
	file.hash, file.modified = hashOfText(content), info.ModTime()
	if i.report.PythonIndex {
		file.textHashes = textHashes(content)
	}
	file.seemsHidden = looseHiddenLine.MatchString(content)
	yamlText, body, hasMatter := splitFrontMatter(content)
	if hasMatter {
		if file.origin, file.matter, err = readFrontMatter(yamlText); err != nil {
			i.change(file, FindingProperties, "the properties at the start cannot be read, so they stay in the text: "+err.Error())
		}
	} else if damagedHeader.MatchString(content) {
		i.change(file, FindingProperties, "the properties at the start were not read, because they are not between two lines that are exactly ---. "+
			"They stay in the text, and the id, the title, the dates and all other properties in them are not used")
	}
	if !hasMatter || err != nil {
		file.saysHidden = hiddenLine.MatchString(content)
		return nil
	}
	file.saysHidden = hiddenLine.MatchString(yamlText) || saysHidden(file.matter)
	file.saysPlaceholder = strings.HasPrefix(withoutBlankLine(body), placeholderText)
	if file.origin != fromElsewhere {
		body = withoutBlankLine(body)
	}
	file.bodyStart = len(content) - len(body)
	given, _ := file.matter.find(idKey)
	file.givenID = cmp.Or(file.givenID, given.text)
	return nil
}

// readFrontMatter reads the properties at the start of a file, which also tell what the file is.
func readFrontMatter(yamlText string) (origin, frontMatter, error) {
	matter, err := readYAML(yamlText)
	if err != nil {
		repaired, repairErr := readPythonLines(yamlText)
		if repairErr != nil {
			return fromElsewhere, frontMatter{}, err
		}
		matter = repaired
	}
	switch isPython := isPythonFile(matter); {
	// A note of either version can have properties of its own with the names that the other one uses, but not before these.
	case isKnotenFile(matter) && (!isPython || matter.fields[0].key == formatKey):
		return fromExport, matter, nil
	case isPython:
		return fromPythonFile, matter, nil
	}
	return fromElsewhere, matter, nil
}

func originOf(content string) origin {
	yamlText, _, hasMatter := splitFrontMatter(content)
	if !hasMatter {
		return fromElsewhere
	}
	found, _, _ := readFrontMatter(yamlText)
	return found
}

// readNotes makes a note of each file, with what the index knows about it.
func (i *importer) readNotes() error {
	for _, file := range i.files {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		i.report.Notes.Found++
		if file.note.inTrash {
			i.report.Notes.InTrash++
		}
		i.useIndexEntry(file)
		file.plan = planAdd
		if err := i.readNote(file); err != nil {
			i.refuse(file, FindingUnreadable, err.Error())
		}
		file.matter = frontMatter{}
		i.addNames(file) // Also of a note that is refused, so that the links to it are reported.
	}
	return nil
}

func (i *importer) readNote(file *sourceFile) error {
	if file.problem != nil {
		return file.problem
	}
	matter := file.matter
	if isPlaceholder(file) || file.known != nil && file.known.IsPlaceholder {
		i.refusePlaceholder(file)
		return nil
	}
	if len(matter.lost) > 0 {
		i.change(file, FindingProperties, "the properties lose "+strings.Join(matter.lost, ", "))
	}
	switch file.origin {
	case fromExport:
		return i.readKnotenNote(file, matter)
	case fromPythonFile:
		i.report.PythonVault = true
		return i.readPythonNote(file, matter)
	}
	before := file.note
	if err := i.readPlainNote(file, matter); err != nil {
		i.change(file, FindingProperties, "the properties at the start cannot be kept, so they stay in the text: "+err.Error())
		file.note, file.bodyStart = before, 0
		return i.readPlainNote(file, frontMatter{})
	}
	return nil
}

func (i *importer) readKnotenNote(file *sourceFile, matter frontMatter) error {
	note, err := knotenNote(matter, "")
	if err != nil {
		return err
	}
	note.inTrash = file.note.inTrash
	file.note, file.isExact, file.hasOwnID = note, true, true
	return nil
}

func (i *importer) readPythonNote(file *sourceFile, matter frontMatter) (err error) {
	family, _ := matter.find(familyKey)
	file.note.Content.Kind = kindOfFamily[family.text]
	if file.known == nil {
		i.findSlashes(file, matter)
	}
	_, title := parsePythonName(file.name)
	properties := []field{}
	for _, found := range matter.fields {
		isText := found.text != ""
		switch key := found.key; {
		case key == familyKey,
			key == kindKey && found.text == family.text,
			key == titleKey && (found.text == title || found.text == file.name || found.isEmpty()):
			continue
		case key == createdKey || key == updatedKey:
			date := i.readDate(file, found)
			if key == createdKey {
				file.note.Created, file.idSeed = date, found.text
			} else {
				file.note.Updated = date
			}
			if !date.IsZero() || found.isEmpty() {
				continue
			}
		case (key == kindKey || key == titleKey || key == "source") && isText: // Always texts, even if they look like a number.
			found.json = jsonText(found.text)
		case key == attachmentKey && isText:
			name, _ := i.findOtherAt(path.Join(pythonAttachmentsFolder, found.text))
			if name == "" {
				i.missingAttachment(file, found.text)
				break
			}
			if hash := i.attach(name, attachmentNameOf(title, name)); hash != "" {
				file.attachment = name
				found.json = jsonText(attachmentPrefix + hash)
				i.change(file, FindingLinkToAttachment, "the property attachment: "+found.text+" → "+attachmentPrefix+hash)
			}
		}
		properties = append(properties, found)
	}
	file.note.Content.Properties, err = joinProperties(i.useIndexValues(file, matter, properties))
	return err
}

// attachmentNameOf makes the title of a file note a file name with the extension of the content.
func attachmentNameOf(title, content string) string {
	extension := path.Ext(content)
	if !strings.EqualFold(path.Ext(title), extension) {
		title += extension
	}
	return attachmentName(title)
}

func (i *importer) readDate(file *sourceFile, found field) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", time.DateOnly} {
		if date, err := time.Parse(layout, found.text); err == nil {
			return date.UTC()
		}
	}
	if !found.isEmpty() {
		i.change(file, FindingDate, fmt.Sprintf("the date %s: %s cannot be read and stays a property", found.key, found.json))
	}
	return time.Time{}
}

var (
	uuid      = regexp.MustCompile(`^[0-9a-f]{8}-([0-9a-f]{4}-){3}[0-9a-f]{12}$`)
	plainKind = regexp.MustCompile(`^[a-z0-9-]{1,100}$`)
)

// readPlainNote reads a file that no version of knoten wrote. Its properties stay as they are, except those that become a part of
// the note.
func (i *importer) readPlainNote(file *sourceFile, matter frontMatter) (err error) {
	properties := []field{}
	for _, found := range matter.fields {
		switch {
		case found.key == idKey && uuid.MatchString(found.text) && !file.hasOwnID:
			file.note.ID, file.hasOwnID = found.text, true
			continue
		case found.key == kindKey && plainKind.MatchString(found.text):
			file.note.Content.Kind = found.text
			continue
		case found.key == aliasesKey:
			if aliases, err := readAliases(found); err == nil && !slices.ContainsFunc(aliases, func(alias string) bool { return i.checkTitle(alias) != nil }) {
				file.note.Content.Aliases = aliases
				continue
			}
			i.change(file, FindingAlias, "the aliases cannot all be used, so they stay a property")
		case found.key == createdKey:
			file.note.Created = i.readDate(file, found)
		case found.key == updatedKey:
			file.note.Updated = i.readDate(file, found)
		}
		properties = append(properties, found)
	}
	file.note.Content.Properties, err = joinProperties(i.useIndexValues(file, matter, properties))
	return err
}

// load returns a note with its body, in which the links to attachments are replaced.
func (i *importer) load(file *sourceFile) (noteFile, error) {
	note, _, err := i.loadReporting(file, func(reference, resolution) {})
	return note, err
}

// loadReporting is load, and calls report for each link.
func (i *importer) loadReporting(file *sourceFile, report func(reference, resolution)) (note noteFile, replaced []replacement, err error) {
	content, err := i.readAgain(file)
	if err != nil {
		return noteFile{}, nil, err
	}
	note = file.note
	original := content[file.bodyStart:]
	var body strings.Builder
	position := 0
	for _, found := range findReferences(original) {
		resolved := i.resolveReference(file, found)
		report(found, resolved)
		if resolved.replacement != "" {
			body.WriteString(original[position:found.start])
			replaced = append(replaced, replacement{body.Len(), original[found.start:found.end], resolved.replacement})
			body.WriteString(resolved.replacement)
			position = found.end
		}
	}
	body.WriteString(original[position:])
	note.Content.Body = body.String()
	return note, replaced, nil
}

func (i *importer) readAgain(file *sourceFile) (string, error) {
	content, err := i.root.ReadFile(file.path)
	if err != nil {
		return "", err
	}
	if hashOfText(string(content)) != file.hash {
		return "", ErrChangedMeanwhile
	}
	return string(content), nil
}

func (i *importer) missingAttachment(file *sourceFile, name string) {
	i.report.Attachments.Missing++
	i.change(file, FindingAttachmentMissing, "the attachment "+name+" is not in the folder")
}

var fileExtension = regexp.MustCompile(`\.[a-zA-Z0-9]{1,5}$`)

// compare finds out which notes are there already, and reports what happens to the links.
func (i *importer) compare() error {
	for position, file := range i.files {
		if err := i.ctx.Err(); err != nil {
			return err
		}
		i.options.Progress.tell(StageCompare, position, len(i.files))
		seen := map[string]bool{}
		note, replaced, err := i.loadReporting(file, func(found reference, resolved resolution) {
			if resolved.isOfHiddenNote {
				i.change(file, FindingLinkKept, "![["+found.inner+"]] stays as it is and shows no file, because the file belongs to a note that is hidden from agents")
			}
			switch {
			case resolved.replacement != "":
				before := found.target
				if found.form != addressReference {
					before = "[[" + found.inner + "]]"
				}
				i.change(file, FindingLinkToAttachment, before+" → "+resolved.replacement)
				if resolved.sameNames > 1 {
					i.change(file, FindingLinkAmbiguous, fmt.Sprintf("%s can mean %d files with this name: the one with the shortest path was taken", before, resolved.sameNames))
				}
			case resolved.isMarkdown:
				i.change(file, FindingLinkKept, "the link to the file "+found.target+" stays as it is, and leads to no note")
			case found.form == addressReference:
			case len(resolved.notes) == 0 && found.form == embedReference && fileExtension.MatchString(found.target) && !file.isExact:
				i.missingAttachment(file, found.target)
			default:
				link := foldTitle(found.target) + "\x00" + pathsOf(resolved.notes)
				if !seen[link] {
					seen[link] = true
					file.links = append(file.links, noteLink{found.target, resolved.notes})
				}
			}
		})
		if err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
		file.replaced = replaced
		if err := i.findExportedAttachments(file, note); err != nil {
			return err
		}
		if err := i.compareNote(file, note); err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
		i.rememberPrivateText(file, note.Content.Body)
	}
	i.options.Progress.tell(StageCompare, len(i.files), len(i.files))
	if err := i.reportReadableCopies(); err != nil {
		return err
	}
	return i.compareAttachments()
}

func pathsOf(files []*sourceFile) string {
	paths := []string{}
	for _, file := range files {
		paths = append(paths, file.path)
	}
	return strings.Join(paths, " or ")
}

// compareAttachments finds out which attachments are there already. The same content is only kept once, under its first name.
func (i *importer) compareAttachments() error {
	kept := map[string]string{} // The name for each hash.
	for _, name := range slices.Sorted(maps.Keys(i.attachments)) {
		attachment := i.attachments[name]
		stored, err := i.notebook.Attachment(i.ctx, notes.Owner(), attachment.hash)
		if err != nil && !errors.Is(err, notes.ErrNotFound) {
			return err
		}
		attachment.isPresent = err == nil
		keptName := cmp.Or(stored.Name, kept[attachment.hash], attachment.name)
		kept[attachment.hash] = keptName
		if keptName != attachment.name {
			i.report.Changes = append(i.report.Changes, Finding{name, FindingAttachmentName,
				fmt.Sprintf("its name %q is not kept, because an attachment with the same content has the name %q", attachment.name, keptName)})
		}
	}
	i.countAttachments()
	return nil
}

func (i *importer) countAttachments() {
	isPresent := map[string]bool{} // By hash: two files can have the same content.
	for _, attachment := range i.attachments {
		isPresent[attachment.hash] = attachment.isPresent
	}
	for _, present := range isPresent {
		if present {
			i.report.Attachments.Present++
		} else {
			i.report.Attachments.Added++
		}
	}
	i.report.Attachments.Found = len(isPresent)
}

// findExportedAttachments looks for the files of the attachments that a note already mentions by their hash.
func (i *importer) findExportedAttachments(file *sourceFile, note noteFile) error {
	for _, hash := range attachmentsIn(note.Content.Body, note.Content.Properties.String()) {
		if name, isThere := i.exportedByHash[hash]; isThere {
			i.attach(name, "") // Its content can have another hash, if someone changed the file.
		}
		if i.attached[hash] {
			continue
		}
		_, err := i.notebook.Attachment(i.ctx, notes.Owner(), hash)
		if errors.Is(err, notes.ErrNotFound) {
			i.missingAttachment(file, attachmentPrefix+hash)
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (i *importer) compareNote(file *sourceFile, wanted noteFile) error {
	stored, err := i.stored(file.storedID())
	if err != nil {
		return err
	}
	i.reportHiding(file, stored)
	i.reportHiddenLine(file, stored)
	if stored == nil {
		i.report.Notes.Added++
		return i.reportTakenLinks(file)
	}
	differences := wanted.differences(*stored)
	hasOtherID := file.presentID != "" && file.known != nil && file.known.ID == file.note.ID
	if hasOtherID {
		differences = append(differences, fmt.Sprintf("id (%s here, %s in the index of the Python version)", file.presentID, file.note.ID))
	}
	if len(differences) == 0 {
		file.plan = planPresent
		i.report.Notes.Present++
		return nil
	}
	file.plan = planDifferent
	i.report.Notes.Different++
	message := "the note is there already and stays as it is. These differ: " + strings.Join(differences, ", ")
	if wanted.inTrash && !stored.InTrash() {
		message += ". It is deleted in the folder, and not here"
	}
	if wanted.Hidden && !stored.Hidden {
		message += ". AGENTS CAN READ IT here, although it is hidden or private in the folder: hide it if they must not"
		if file.hidingReason != "" {
			message += ". The reason: " + file.hidingReason
		}
	}
	if hasOtherID {
		message += ". An import does not change an id. To get the ids of the index, import the folder with it into a new, empty database"
	}
	i.report.Different = append(i.report.Different, Finding{file.path, FindingDifferent, message})
	return nil
}

// reportTakenLinks tells if a new note takes over links that led to another note by an alias.
func (i *importer) reportTakenLinks(file *sourceFile) error {
	if file.note.inTrash {
		return nil
	}
	for _, name := range append([]string{file.note.Content.Title}, file.note.Content.Aliases...) {
		found, err := i.notebook.Resolve(i.ctx, notes.Owner(), name)
		if errors.Is(err, notes.ErrNotFound) || err == nil && foldTitle(found.Title) == foldTitle(name) {
			continue
		}
		if err != nil {
			return err
		}
		i.warn(file.path, FindingLinkTaken, fmt.Sprintf("[[%s]] led to the note %q, which has this name as an alias, and leads to the imported note now", name, found.Title))
	}
	return nil
}

// reportUnused lists the files that no note uses.
func (i *importer) reportUnused() error {
	for name := range i.others {
		if i.attachments[name] == nil && !i.unreadable[name] {
			i.skip(name, FindingUnusedFile, "no link that knoten can read leads to this file")
		}
	}
	slices.SortStableFunc(i.report.NotImported, func(a, b Finding) int { return strings.Compare(a.File, b.File) })
	return nil
}
