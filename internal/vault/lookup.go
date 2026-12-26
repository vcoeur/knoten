package vault

import (
	"cmp"
	"fmt"
	"mime"
	"path"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/vcoeur/knoten/internal/notes"
)

// This file finds out what the links in a folder mean.

// noteName is a name by which links in the folder can mean a note.
type noteName struct {
	name string
	sort nameSort
	file *sourceFile
}

// nameSort is in the order in which names count: a link means the note with this title before one with this alias.
type nameSort int

const (
	nameTitle nameSort = iota
	nameAlias
	// nameOfFile is that of a file whose note has another title. Only other programs use it in links.
	nameOfFile
)

func (i *importer) addNames(file *sourceFile) {
	if file.note.inTrash {
		return
	}
	add := func(name string, sort nameSort) {
		i.byName[foldTitle(name)] = append(i.byName[foldTitle(name)], noteName{norm.NFC.String(strings.TrimSpace(name)), sort, file})
	}
	if !file.isExact {
		add(file.name, nameTitle)
		if file.oldName != "" {
			add(file.oldName, nameAlias)
		}
		return
	}
	add(file.note.Content.Title, nameTitle)
	for _, alias := range file.note.Content.Aliases {
		add(alias, nameAlias)
	}
	add(file.name, nameOfFile)
}

// findNotes returns the notes that a link in a file can mean: none, one, or several if the folder does not tell which.
func (i *importer) findNotes(from *sourceFile, target string) []*sourceFile {
	if found := i.notesNamed(from, target, func(string) bool { return true }); len(found) > 0 {
		return found
	}
	// Other programs also write a path, or the extension.
	folder, name := path.Split(target)
	if extension := path.Ext(name); strings.EqualFold(extension, noteExtension) {
		name = strings.TrimSuffix(name, extension)
	}
	if name == target {
		return nil
	}
	steps := strings.Split(folder, "/")
	if slices.Contains(steps, ".") || slices.Contains(steps, "..") { // Such as ../Note, which starts at the folder of the note.
		wanted := path.Join(path.Dir(from.path), folder)
		return i.notesNamed(from, name, func(place string) bool { return place == wanted })
	}
	folder = strings.Trim(folder, "/")
	return i.notesNamed(from, name, func(place string) bool { return folder == "" || strings.HasSuffix("/"+place, "/"+folder) })
}

// notesNamed returns the notes with a name in the folders that isWanted accepts.
func (i *importer) notesNamed(from *sourceFile, name string, isWanted func(folder string) bool) (files []*sourceFile) {
	found := slices.Clone(i.byName[foldTitle(name)])
	found = slices.DeleteFunc(found, func(candidate noteName) bool {
		return from.isExact && candidate.sort == nameOfFile || !isWanted(path.Dir(candidate.file.path))
	})
	prefer := func(isBetter func(noteName) bool) {
		if slices.ContainsFunc(found, isBetter) {
			found = slices.DeleteFunc(found, func(candidate noteName) bool { return !isBetter(candidate) })
		}
	}
	prefer(func(candidate noteName) bool { return candidate.sort != nameOfFile })
	prefer(func(candidate noteName) bool { return candidate.sort == nameTitle })
	prefer(func(candidate noteName) bool { return candidate.name == norm.NFC.String(name) })
	prefer(func(candidate noteName) bool { return path.Dir(candidate.file.path) == path.Dir(from.path) })
	for _, candidate := range found {
		if !slices.Contains(files, candidate.file) {
			files = append(files, candidate.file)
		}
	}
	return files
}

// resolution is what a reference means in the folder.
type resolution struct {
	replacement string        // Empty if the text stays.
	notes       []*sourceFile // More than one if it is not clear which.
	isMarkdown  bool          // The address of another Markdown file.
	// isOfHiddenNote means that the file belongs to a hidden note, and the link is in one that agents can read.
	isOfHiddenNote bool
	// sameNames counts the files that the reference can mean, if there are several.
	sameNames int
}

func (i *importer) resolveReference(file *sourceFile, found reference) resolution {
	if found.form == addressReference {
		if file.isExact {
			return resolution{}
		}
		name, rest := pathOf(file.path, found.target)
		if name == "" {
			return resolution{}
		}
		if real, sameNames := i.findOtherAt(name); real != "" {
			if hash := i.attach(real, ""); hash != "" {
				return resolution{replacement: attachmentPrefix + hash + rest, sameNames: sameNames}
			}
		}
		return resolution{isMarkdown: i.isNote[name]}
	}
	meant := resolution{notes: i.findNotes(file, found.target)}
	if file.isExact {
		return meant
	}
	content := ""
	if len(meant.notes) == 0 {
		content, meant.sameNames = i.findOther(file, found.target)
	} else if found.form == embedReference {
		content = meant.notes[0].attachment
		meant.isOfHiddenNote = content != "" && meant.notes[0].note.Hidden && !file.note.Hidden
	}
	if meant.isOfHiddenNote {
		return meant
	}
	if content != "" {
		if hash := i.attach(content, ""); hash != "" {
			return resolution{replacement: markdownImage(found.form, found.inner, hash), sameNames: meant.sameNames}
		}
	}
	return meant
}

// findOther looks for a file that is not a note by its path in the folder, then beside the note, then by its name alone. It also
// tells how many files have this name, if that was all it had.
func (i *importer) findOther(file *sourceFile, target string) (name string, sameNames int) {
	for _, name := range []string{path.Clean(target), path.Join(path.Dir(file.path), target)} {
		if real, sameNames := i.findOtherAt(name); real != "" {
			return real, sameNames
		}
	}
	named := i.othersByName[strings.ToLower(norm.NFC.String(target))]
	hasExactName := func(name string) bool { return path.Base(name) == target }
	if slices.ContainsFunc(named, hasExactName) {
		named = slices.DeleteFunc(slices.Clone(named), func(name string) bool { return !hasExactName(name) })
	}
	return firstOf(named)
}

// findOtherAt looks for a file that is not a note at a path. Some systems store é as two characters, so two files can have the same
// name for a person: then the one with exactly this name counts.
func (i *importer) findOtherAt(name string) (real string, sameNames int) {
	if i.others[name] {
		return name, 0
	}
	return firstOf(i.othersComposed[norm.NFC.String(name)])
}

// firstOf returns the shortest path and, if there are others, how many there are.
func firstOf(named []string) (name string, sameNames int) {
	if len(named) == 0 {
		return "", 0
	}
	return slices.MinFunc(named, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) }), len(named)
}

// attach plans to import a file as an attachment, and returns its hash. It returns "" and reports the file if it cannot be read.
func (i *importer) attach(name, preferredName string) string {
	if known := i.attachments[name]; known != nil {
		return known.hash
	}
	if i.unreadable[name] {
		return ""
	}
	hash, err := hashFile(i.root, name)
	if err != nil {
		i.unreadable[name] = true
		i.skip(name, FindingUnreadable, err.Error())
		return ""
	}
	added := &sourceAttachment{hash: hash, name: cmp.Or(preferredName, path.Base(name))}
	if exportedAttachment.MatchString(name) {
		_, added.name, _ = strings.Cut(added.name, " ")
	}
	if listed, isListed := i.exported[name]; isListed && listed.SHA256 == hash && listed.Name != "" {
		added.name, added.mediaType = listed.Name, listed.MediaType
	}
	stored := strings.TrimPrefix(name, pythonAttachmentsFolder+"/")
	known, isKnown := i.indexedAttachments[stored]
	if !isKnown {
		known, isKnown = i.indexedAttachments[norm.NFC.String(stored)]
	}
	if isKnown {
		added.name, added.mediaType = cmp.Or(known.OriginalName, added.name), known.MediaType
	}
	if accepted := attachmentName(added.name); accepted != added.name {
		i.report.Changes = append(i.report.Changes, Finding{name, FindingAttachmentName,
			fmt.Sprintf("%q cannot be the name of an attachment and became %q", added.name, accepted)})
		added.name = accepted
	}
	if _, _, err := mime.ParseMediaType(added.mediaType); err != nil || len(added.mediaType) > notes.MaxNameSize {
		added.mediaType = mime.TypeByExtension(path.Ext(added.name)) // "" if it is unknown.
	}
	i.attachments[name], i.attached[hash] = added, true
	return hash
}
