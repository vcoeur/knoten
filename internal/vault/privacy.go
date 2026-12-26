package vault

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

var (
	// hiddenLine finds a line that says that a note is hidden, also if it is not among valid properties.
	hiddenLine = regexp.MustCompile(`(?im)(?:^|\r)\x{feff}?["']?hidden["']?[ \t]*:[ \t]*["']?(?:(?:true|yes)\b|(?:on|y|1)["']?[ \t]*(?:[\r#]|$))`)
	// looseHiddenLine finds such a line also if there are quotes, a > or any kind of space around its parts. It only warns.
	looseHiddenLine = regexp.MustCompile(strings.NewReplacer("BLANK", `[\t\pZ\p{Cf}"'“”‘’«»>]`, "END", `\r\x{85}\x{2028}\x{2029}`).Replace(
		`(?im)(?:^|[END])BLANK*hiddenBLANK*:BLANK*(?:!\S*BLANK+)?(?:(?:true|yes)\b|(?:on|y|1)BLANK*(?:[#END]|$))`))
	hiddenValue = regexp.MustCompile(`(?i)^"?(true|yes|on|y|1)"?$`)
	// damagedHeader finds the start of properties, for a text in which they are not between two lines ---.
	damagedHeader = regexp.MustCompile(`^\x{feff}?\s*(?:--+[ \t]*\r?\n["']?[\pL\pN_-]+["']?[ \t]*:(?:\s|$)|knoten: ?[0-9]|kind: ?\S+\s+family:)`)
)

// saysHidden tells whether one of the properties says that a note is hidden, in any spelling.
func saysHidden(matter frontMatter) bool {
	return slices.ContainsFunc(matter.fields, func(found field) bool {
		return strings.EqualFold(found.key, hiddenKey) && hiddenValue.MatchString(found.json)
	})
}

// isPrivate tells whether agents could not read a note of the Python version. A placeholder has no text to protect.
func isPrivate(note store.PythonNote) bool {
	return !note.IsPlaceholder && (note.Permissions == "NONE" || note.Permissions == "LIST")
}

// hidePrivateNotes is the only place that decides which notes agents must not read. It looks at every note in the same way, wherever
// its file is and however it was matched with the index. A note is hidden if its file says so, if its entry in the index is private,
// or if it has the text or the id of any private entry. A private entry of which no note has the text or the id is reported.
// It also decides for a note that is not imported, whose attachment another note could show.
func (i *importer) hidePrivateNotes() error {
	private := []store.PythonNote{}
	if i.report.PythonIndex {
		private = slices.DeleteFunc(slices.Clone(i.options.Index.Notes), func(note store.PythonNote) bool { return !isPrivate(note) })
	}
	byID, byText := map[string]store.PythonNote{}, map[string]store.PythonNote{}
	for _, note := range private {
		byID[note.ID] = note
		if hasText(note) {
			byText[note.TextHash] = note
			i.privateTexts[note.TextHash] = note.Path
		}
	}
	withID, withText := map[string]*sourceFile{}, map[string]*sourceFile{}
	for _, file := range i.files {
		isImported := file.plan != planNothing
		if isImported {
			withID[file.givenID] = file
			if file.known != nil {
				withID[file.known.ID] = file
			}
		}
		sameID, hasSameID := byID[file.givenID]
		sameText, hasSameText := store.PythonNote{}, false
		for _, hash := range file.textHashes {
			if isImported {
				withText[hash] = file
			}
			if note, isFound := byText[hash]; isFound {
				sameText, hasSameText = note, true
			}
		}
		switch {
		case file.note.Hidden: // An export says so.
		case file.known != nil && isPrivate(*file.known):
			file.hidingKind, file.hidingReason = FindingHidden, "agents could not read it (permission "+file.known.Permissions+")"
		case hasSameText:
			file.hidingKind, file.hidingReason = FindingHiddenToBeSafe, fmt.Sprintf("it has the text of the note %q, which agents could not read (permission %s)", sameText.FileName, sameText.Permissions)
		case hasSameID:
			file.hidingKind, file.hidingReason = FindingHiddenToBeSafe, fmt.Sprintf("it gives the id of the note %q, which agents could not read (permission %s)", sameID.FileName, sameID.Permissions)
		case file.saysHidden:
			file.hidingKind, file.hidingReason = FindingHiddenToBeSafe, "a line in its file says that it is hidden"
		default:
			if isImported && file.known != nil && !slices.Contains([]string{"WRITE", "ALL", ""}, file.known.Permissions) {
				i.warn(file.path, FindingPermission, "its permission "+file.known.Permissions+" cannot be kept: agents will be able to read and change it. Hide it if they must not")
			}
			continue
		}
		file.note.Hidden = true
	}
	for _, note := range private {
		if !hasText(note) || withText[note.TextHash] != nil || note.IsDeleted && i.isLeftOut[note.Path] {
			continue
		}
		if file := withID[note.ID]; file != nil {
			i.change(file, FindingPrivateNote, fmt.Sprintf("the text that the index has for the private note %q is in no file. If you changed it here, all is well. If you moved it to another file and changed it there, hide that note",
				note.FileName))
			continue
		}
		i.warn(note.Path, FindingPrivateNote, fmt.Sprintf("agents could not read %q (permission %s), and no imported note has its id or its text. If its text is in another file now, agents can read it there: look for it and hide that note",
			note.FileName, note.Permissions))
	}
	return nil
}

// reportHiding tells why an imported note is hidden, unless the notebook has it and agents can read it there.
func (i *importer) reportHiding(file *sourceFile, stored *notes.Note) {
	if file.hidingReason != "" && (stored == nil || stored.Hidden) {
		i.change(file, file.hidingKind, file.hidingReason+", so it is hidden from agents")
	}
}

// reportHiddenLine warns about a note that agents can read although a line in its file says that it is hidden. Its header can be
// damaged in more ways than anyone can list, or the note only explains such headers, so the owner has to decide.
func (i *importer) reportHiddenLine(file *sourceFile, stored *notes.Note) {
	if !file.note.Hidden && (stored == nil || !stored.Hidden) && file.seemsHidden {
		i.warn(file.path, FindingSeemsHidden, "AGENTS CAN READ this note, although a line in its file says that it is hidden, such as hidden: true. If it was meant to be hidden, use `knoten hide`")
	}
}

// rememberPrivateText keeps the text of a hidden note as the notebook would have it, with its own line ends and with \n. The file of an export gives the id of its note,
// so its text is not needed to find that note.
func (i *importer) rememberPrivateText(file *sourceFile, body string) {
	if file.note.Hidden && !file.isExact && !isBlank(body) {
		i.privateTexts[hashOfText(body)] = file.path
		i.privateTexts[hashOfText(lineEnds.Replace(body))] = file.path
	}
}

// reportReadableCopies names the notes that were there before, that agents can read, and that have the text of a private note. The
// file of such a note can have another name now, so that nothing else connects the two.
func (i *importer) reportReadableCopies() error {
	if len(i.privateTexts) == 0 {
		return nil
	}
	isReported := map[string]bool{}
	for _, file := range i.files {
		isReported[file.storedID()] = file.plan == planDifferent && file.note.Hidden
	}
	agent := notes.Agent("import", notes.ReadAccess)
	live, err := listNotes(i.ctx, i.notebook, agent)
	if err != nil {
		return err
	}
	readable := slices.Collect(maps.Keys(live))
	const pageSize = 500
	for offset := 0; ; offset += pageSize {
		trash, err := i.notebook.Trash(i.ctx, agent, notes.Page{Offset: offset, Limit: pageSize})
		if err != nil {
			return err
		}
		for _, note := range trash.Notes {
			readable = append(readable, note.ID)
		}
		if len(trash.Notes) < pageSize {
			break
		}
	}
	slices.Sort(readable)
	for _, id := range readable {
		note, err := i.stored(id)
		if err != nil {
			return err
		}
		if note == nil || isReported[id] {
			continue
		}
		for _, hash := range slices.Concat(hashesOfText(note.Body), hashesOfText(lineEnds.Replace(note.Body))) {
			if place, isPrivate := i.privateTexts[hash]; isPrivate {
				i.warn(place, FindingPrivateNote, fmt.Sprintf("AGENTS CAN READ the text of this private note in the note %q (%s), which was there before. An import never hides such a note: hide it if they must not",
					note.Title, note.ID))
				break
			}
		}
	}
	return nil
}
