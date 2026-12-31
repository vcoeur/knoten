package vault

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
)

var (
	// hiddenLine finds a line that says that a note is hidden, also if it is not among valid properties.
	hiddenLine = regexp.MustCompile(`(?im)(?:^|\r)\x{feff}?["']?hidden["']?[ \t]*:[ \t]*["']?(?:(?:true|yes)\b|(?:on|y|1)["']?[ \t]*(?:[\r#]|$))`)
	// looseHiddenLine finds such a line also if there are quotes, a > or any kind of space around its parts. It only warns.
	looseHiddenLine = regexp.MustCompile(strings.NewReplacer("BLANK", `[\t\pZ\p{Cf}"'“”‘’«»>]`, "END", `\r\x{85}\x{2028}\x{2029}`).Replace(
		`(?im)(?:^|[END])BLANK*hiddenBLANK*:BLANK*(?:!\S*BLANK+)?(?:(?:true|yes)\b|(?:on|y|1)BLANK*(?:[#END]|$))`))
	hiddenValue = regexp.MustCompile(`(?i)^"?(true|yes|on|y|1)"?$`)
	// damagedHeader finds the start of properties, for a text in which they are not between two lines ---.
	damagedHeader = regexp.MustCompile(`^\x{feff}?\s*(?:--+[ \t]*\r?\n["']?[\pL\pN_-]+["']?[ \t]*:(?:\s|$)|knoten: ?[0-9])`)
)

// saysHidden tells whether one of the properties says that a note is hidden, in any spelling.
func saysHidden(matter frontMatter) bool {
	return slices.ContainsFunc(matter.fields, func(found field) bool {
		return strings.EqualFold(found.key, hiddenKey) && hiddenValue.MatchString(found.json)
	})
}

const hidingReason = "a line in its file says that it is hidden"

// reportHiding tells why an imported note is hidden, unless the notebook has it and agents can read it there.
func (i *importer) reportHiding(file *sourceFile, stored *notes.Note) {
	if file.isHiddenToBeSafe && (stored == nil || stored.Hidden) {
		i.change(file, FindingHiddenToBeSafe, hidingReason+", so it is hidden from agents")
	}
}

// reportHiddenLine warns about a note that agents can read although a line in its file says that it is hidden. Its header can be
// damaged in more ways than anyone can list, or the note only explains such headers, so the owner has to decide.
func (i *importer) reportHiddenLine(file *sourceFile, stored *notes.Note) {
	if !file.note.Hidden && (stored == nil || !stored.Hidden) && file.seemsHidden {
		i.warn(file.path, FindingSeemsHidden, "AGENTS CAN READ this note, although a line in its file says that it is hidden, such as hidden: true. If it was meant to be hidden, use `knoten hide`")
	}
}

// lineEnds gives every line of a text the end \n.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func isBlank(text string) bool { return strings.TrimSpace(strings.TrimPrefix(text, "\ufeff")) == "" }

// hashesOfText returns the hashes of a text and of those that differ from it only in empty lines around it, or none if it is blank.
// An editor can add or remove the line end at the end, and an empty line after the properties can count as a part of the text or not.
func hashesOfText(text string) (hashes []string) {
	if isBlank(text) {
		return nil
	}
	withoutStart := strings.TrimLeft(text, "\r\n")
	start := text[:len(text)-len(withoutStart)]
	middle := strings.TrimRight(withoutStart, "\r\n")
	end := withoutStart[len(middle):]
	for _, start := range []string{start, start + "\n", ""} {
		for _, end := range []string{end, "", "\n"} {
			if hash := hashOfText(start + middle + end); !slices.Contains(hashes, hash) {
				hashes = append(hashes, hash)
			}
		}
	}
	return hashes
}

// rememberPrivateText keeps the text of a hidden note as the notebook would have it, with its own line ends and with \n. The file of
// an export gives the id of its note, so its text is not needed to find that note.
func (i *importer) rememberPrivateText(file *sourceFile, body string) {
	if file.note.Hidden && !file.isExact && !isBlank(body) {
		i.privateTexts[hashOfText(body)] = file.path
		i.privateTexts[hashOfText(lineEnds.Replace(body))] = file.path
	}
}

// reportReadableCopies names the notes that were there before, that agents can read, and that have the text of a hidden note. The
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
				i.warn(place, FindingPrivateNote, fmt.Sprintf("AGENTS CAN READ the text of this hidden note in the note %q (%s), which was there before. An import never hides such a note: hide it if they must not",
					note.Title, note.ID))
				break
			}
		}
	}
	return nil
}
