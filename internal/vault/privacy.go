package vault

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/vcoeur/knoten/internal/store"
)

// hiddenLine finds hidden: true among properties, also if they are not valid YAML.
var hiddenLine = regexp.MustCompile(`(?m)^["']?hidden["']?[ \t]*:[ \t]*["']?(?i:true|yes)\b`)

// isPrivate tells whether agents could not read a note of the Python version. A placeholder has no text to protect.
func isPrivate(note store.PythonNote) bool {
	return !note.IsPlaceholder && (note.Permissions == "NONE" || note.Permissions == "LIST")
}

// hidePrivateNotes is the only place that decides which notes agents must not read. It looks at every note in the same way, wherever
// its file is and however it was matched with the index. A note is hidden if its file says so, if its entry in the index is private,
// or if it has the text or the id of any private entry. A private entry of which no note has the text or the id is reported.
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
		}
	}
	withID, withText := map[string]*sourceFile{}, map[string]*sourceFile{}
	for _, file := range i.files {
		if file.plan == planNothing {
			continue
		}
		withID[file.givenID] = file
		if file.known != nil {
			withID[file.known.ID] = file
		}
		sameID, hasSameID := byID[file.givenID]
		sameText, hasSameText := store.PythonNote{}, false
		for _, hash := range file.textHashes {
			withText[hash] = file
			if note, isFound := byText[hash]; isFound {
				sameText, hasSameText = note, true
			}
		}
		switch {
		case file.note.Hidden: // An export says so.
		case file.known != nil && isPrivate(*file.known):
			i.change(file, FindingHidden, "agents could not read it (permission "+file.known.Permissions+"), so it is hidden from them")
		case hasSameText:
			i.change(file, FindingHiddenToBeSafe, fmt.Sprintf("it has the text of the note %q, which agents could not read (permission %s)", sameText.FileName, sameText.Permissions))
		case hasSameID:
			i.change(file, FindingHiddenToBeSafe, fmt.Sprintf("it gives the id of the note %q, which agents could not read (permission %s)", sameID.FileName, sameID.Permissions))
		case file.saysHidden:
			i.change(file, FindingHiddenToBeSafe, "its properties have hidden: true")
		default:
			if file.known != nil && !slices.Contains([]string{"WRITE", "ALL", ""}, file.known.Permissions) {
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
			i.change(file, FindingIndexDiffers, fmt.Sprintf("the text that the index has for the private note %q is in no file. If you changed it here, all is well. If you moved it to another file and changed it there, hide that note",
				note.FileName))
			continue
		}
		i.warn(note.Path, FindingPrivateNote, fmt.Sprintf("agents could not read %q (permission %s), and no imported note has its id or its text. If its text is in another file now, agents can read it there: look for it and hide that note",
			note.FileName, note.Permissions))
	}
	return nil
}
