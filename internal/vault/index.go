package vault

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// This file uses what only the index of the Python version knows: the ids of the notes, their exact titles, the types of their
// properties, and what was never sent to the server. privacy.go uses what agents may do with them.

// howToUpdateIndex names the one command of the Python version that reads the texts again and keeps the entries of missing files.
const howToUpdateIndex = "If it is the right one and you changed many texts by hand: put files that you moved, renamed or exchanged back in their " +
	"place, make a copy of the index, run `knoten reindex` of the Python version, and try again. Do not run another command of the " +
	"Python version first: it removes the entries of moved files from the index with their permissions, and then nobody knows which of these notes were private"

// CheckIndex returns ErrOtherIndex, and why, unless at least half of the texts that an index knows are in the folder. An index of
// another vault would give wrong ids, which stay for good. Names prove little: every vault can have a note for the same day.
func CheckIndex(ctx context.Context, folder string, index store.PythonIndex) error {
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return err
	}
	missing := map[string]bool{}
	live, named := 0, 0
	for _, note := range index.Notes {
		if note.IsDeleted {
			continue
		}
		live++
		if name := filepath.FromSlash(note.Path); filepath.IsLocal(name) && isRegularFile(filepath.Join(folder, name)) {
			named++
		}
		if hasText(note) {
			missing[note.TextHash] = true
		}
	}
	texts := len(missing)
	if texts == 0 { // Nothing else can tell.
		if named == 0 || named*2 < live {
			return fmt.Errorf("%w. Of its %d notes, %d have a file here", ErrOtherIndex, live, named)
		}
		return nil
	}
	err = filepath.WalkDir(folder, func(name string, entry fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil: // The import reports it.
			return nil
		case entry.IsDir() && name != folder && strings.HasPrefix(entry.Name(), "."):
			return fs.SkipDir
		case !entry.Type().IsRegular() || !isMarkdown(entry.Name()):
			return nil
		}
		if info, err := entry.Info(); err != nil || info.Size() > notes.MaxBodySize+maxFrontMatter {
			return nil
		}
		if content, err := os.ReadFile(name); err == nil && originOf(string(content)) != fromExport {
			for _, hash := range textHashes(string(content)) {
				delete(missing, hash)
			}
		}
		return nil
	})
	if found := texts - len(missing); err == nil && found*2 < texts {
		err = fmt.Errorf("%w. Of the %d different texts that it knows, %d are here, and it must be at least half. %s", ErrOtherIndex, texts, found, howToUpdateIndex)
	}
	return err
}

func isRegularFile(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && info.Mode().IsRegular()
}

// lineEnds gives every line of a text the end \n.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// textHashes returns the hashes that the Python version can have for the text of a file, or none if it has no text. That version
// sometimes reads a file with other line ends than it has. If a file starts with a byte order mark, it takes all of it for the text.
func textHashes(content string) (hashes []string) {
	withoutMark := strings.TrimPrefix(content, "\ufeff")
	texts := []string{}
	for _, content := range []string{withoutMark, lineEnds.Replace(withoutMark), content, lineEnds.Replace(content)} {
		if text := pythonText(content); !slices.Contains(texts, text) {
			texts = append(texts, text)
			hashes = append(hashes, hashesOfText(text)...)
		}
	}
	return hashes
}

// hashesOfText returns the hashes of a text and of those that differ from it only in empty lines around it, or none if it is blank.
// The Python version always writes a line end at the end, which an editor can remove, and takes one empty line at the start of a
// text for the one after the properties.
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

func isBlank(text string) bool { return strings.TrimSpace(strings.TrimPrefix(text, "\ufeff")) == "" }

// pythonText is what the Python version takes for the text of a file.
func pythonText(content string) string {
	for _, end := range []string{"\n", "\r\n"} {
		if rest, hasStart := strings.CutPrefix(content, "---"+end); hasStart {
			if _, text, isFound := strings.Cut(rest, end+"---"+end); isFound {
				return withoutBlankLine(text)
			}
		}
	}
	return content
}

// hasText tells whether the text of a note in the index is a sign by which its file can be known.
func hasText(note store.PythonNote) bool {
	return note.TextHash != "" && !slices.ContainsFunc([]string{"", "\n", "\n\n", " ", " \n", "\ufeff"}, func(blank string) bool { return note.TextHash == hashOfText(blank) })
}

func (i *importer) readIndex() error {
	if i.options.Index == nil {
		return nil
	}
	if err := CheckIndex(i.ctx, i.place, *i.options.Index); err != nil {
		return err
	}
	i.report.PythonVault, i.report.PythonIndex = true, true
	for _, note := range i.options.Index.Notes {
		i.index[note.Path] = note
	}
	for _, note := range i.options.Index.Notes { // Some systems store é as two characters. Two notes can differ in only that.
		if path := norm.NFC.String(note.Path); i.index[path].Path == "" {
			i.index[path] = note
		}
	}
	for _, attachment := range i.options.Index.Attachments {
		i.indexedAttachments[norm.NFC.String(attachment.StoredName)] = attachment
	}
	for _, attachment := range i.options.Index.Attachments {
		i.indexedAttachments[attachment.StoredName] = attachment
	}
	return nil
}

// matchIndex finds the entry of the index for each file that this version did not write: by its path, or by its id or its text if
// someone moved the file. A file that knoten exported says all about its note.
func (i *importer) matchIndex() error {
	if !i.report.PythonIndex {
		return nil
	}
	for _, file := range i.files {
		if known, isKnown := i.index[file.path]; isKnown && known.Path == file.path && file.origin != fromExport {
			i.claim(file, known)
		}
	}
	for _, file := range i.files {
		if known, isKnown := i.index[norm.NFC.String(file.path)]; isKnown && i.isWithoutFile(known) && i.canClaim(file) {
			i.claim(file, known)
		}
	}
	byID, byHash := map[string]store.PythonNote{}, map[string][]store.PythonNote{}
	for _, note := range i.options.Index.Notes {
		if !i.isWithoutFile(note) {
			continue
		}
		byID[note.ID] = note
		if hasText(note) {
			byHash[note.TextHash] = append(byHash[note.TextHash], note)
		}
	}
	filesWith := map[string]int{}
	for _, file := range i.files {
		known, isKnown := byID[file.givenID]
		switch {
		case isKnown && file.origin == fromExport:
			i.isInFolder[known.Path] = true
		case isKnown && i.isWithoutFile(known) && i.canClaim(file):
			i.claim(file, known)
		case i.canClaim(file):
			for _, hash := range file.textHashes {
				filesWith[hash]++
			}
		}
	}
	for _, file := range i.files {
		for _, hash := range file.textHashes {
			found := slices.DeleteFunc(slices.Clone(byHash[hash]), func(note store.PythonNote) bool { return !i.isWithoutFile(note) })
			if len(found) == 1 && filesWith[hash] == 1 && i.canClaim(file) {
				i.claim(file, found[0])
			}
		}
	}
	return nil
}

func (i *importer) claim(file *sourceFile, known store.PythonNote) {
	file.known, i.isInFolder[known.Path] = &known, true
}

func (i *importer) canClaim(file *sourceFile) bool {
	return file.known == nil && file.origin != fromExport
}

func (i *importer) isWithoutFile(note store.PythonNote) bool {
	return !i.isInFolder[note.Path] && !i.isLeftOut[note.Path]
}

// useIndexEntry gives a file the title that the index has for it.
func (i *importer) useIndexEntry(file *sourceFile) {
	if !i.report.PythonIndex || file.origin == fromExport {
		return
	}
	if file.known == nil {
		i.change(file, FindingNotInIndex, "the index does not know this file, so its id is made from its path unless the file gives one")
		return
	}
	known := file.known
	// A title with a slash is the end of the path.
	hasItsName := strings.HasSuffix(norm.NFC.String("/"+path.Dir(file.path)+"/"+file.name), norm.NFC.String("/"+known.FileName))
	switch {
	case hasItsName:
		file.name = known.FileName
	case file.isMoved():
		file.oldName = known.FileName
	default:
		i.change(file, FindingIndexDiffers, fmt.Sprintf("the title is %q in the index, which is used, and %q in the folder", known.FileName, file.name))
		file.name = known.FileName
	}
	if file.note.inTrash {
		file.note.Deleted = known.Deleted
	}
}

// isMoved tells whether the index has a file at another path.
func (f *sourceFile) isMoved() bool {
	return f.known != nil && norm.NFC.String(f.known.Path) != norm.NFC.String(f.path)
}

// reportIndex tells what the index has and the folder does not, and what the server never got.
func (i *importer) reportIndex() error {
	if !i.report.PythonIndex {
		return nil
	}
	// In a vault without a server, every live note is unsent, which means nothing. Only uploaded files are marked as sent there too.
	hasSent := slices.ContainsFunc(i.options.Index.Notes, func(note store.PythonNote) bool {
		return !note.IsPlaceholder && note.IsUnsent == note.IsDeleted && !strings.HasPrefix(note.Path, "files/")
	})
	if !hasSent && slices.ContainsFunc(i.options.Index.Notes, func(note store.PythonNote) bool { return note.IsPlaceholder }) {
		i.warn(".", FindingUnsent, "the index says that no note was ever sent, although this vault had a server")
	}
	for _, note := range i.options.Index.Notes {
		if note.IsDeleted && i.options.SkipTrash {
			continue
		}
		switch isThere := i.isInFolder[note.Path]; {
		case !isThere && note.IsPlaceholder:
			i.report.Notes.Placeholders++
			i.report.Notes.NotImported++
			i.skip(note.Path, FindingPlaceholder, "the vault was not allowed to read this note")
			continue
		case !isThere:
			i.report.Notes.MissingFiles++
			i.skip(note.Path, FindingMissingFile, fmt.Sprintf("the index has the note %q with the id %s and the permission %s, and no file in the folder is surely this note",
				note.FileName, note.ID, cmp.Or(note.Permissions, "ALL")))
			continue
		}
		if note.IsRejected {
			i.warn(note.Path, FindingUnsent, "the server refused its last change, which is only here")
		} else if note.IsUnsent && hasSent {
			i.warn(note.Path, FindingUnsent, "its last change was never sent to the server, and is only here")
		}
	}
	for _, attachment := range i.options.Index.Attachments {
		name := path.Join(pythonAttachmentsFolder, attachment.StoredName)
		if found, _ := i.findOtherAt(name); found == "" {
			i.skip(name, FindingMissingFile, fmt.Sprintf("the index has the attachment %q, and its file is not in the folder", attachment.OriginalName))
		}
	}
	return nil
}

// useIndexDates gives a note the dates that its file does not have.
func (i *importer) useIndexDates(file *sourceFile) {
	if file.known == nil {
		return
	}
	use := func(key string, date *time.Time, known time.Time) {
		switch {
		case known.IsZero() || date.Equal(known):
		case date.IsZero():
			*date = known
			i.change(file, FindingIndexDiffers, fmt.Sprintf("the file gives no date for %s, so that of the index is used: %s", key, known.Format(time.RFC3339Nano)))
		default:
			i.change(file, FindingIndexDiffers, fmt.Sprintf("%s is %s in the file, which is used, and %s in the index", key, date.Format(time.RFC3339Nano), known.Format(time.RFC3339Nano)))
		}
	}
	use(createdKey, &file.note.Created, file.known.Created)
	use(updatedKey, &file.note.Updated, file.known.Updated)
}

// ownPythonKeys are written by the Python version itself, always as texts.
var ownPythonKeys = []string{kindKey, familyKey, titleKey, "source", createdKey, updatedKey, attachmentKey}

// useIndexValues gives properties their types: in a file, "2026" and 2026 look the same. If the text differs, someone has changed the
// file, which the Python version never noticed, so the file is right.
func (i *importer) useIndexValues(file *sourceFile, matter frontMatter, properties []field) []field {
	if file.known == nil {
		return properties
	}
	indexed := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(file.known.Frontmatter), &indexed); err != nil {
		i.change(file, FindingIndexDiffers, "the index has properties that cannot be read, so their types come from the file: "+err.Error())
		return properties
	}
	retyped := []string{}
	for _, key := range slices.Sorted(maps.Keys(indexed)) {
		value := string(indexed[key])
		given, isInFile := matter.find(key)
		position := slices.IndexFunc(properties, func(kept field) bool { return kept.key == key })
		isKept := position >= 0
		switch {
		case !isInFile:
			i.change(file, FindingIndexDiffers, fmt.Sprintf("the property %s is not in the file, so it is not imported. The index has %s", key, value))
		case isSameText(given, value):
			if isKept && !slices.Contains(ownPythonKeys, key) && !isSameJSON(given.json, value) {
				properties[position].json = value
				retyped = append(retyped, key)
			}
		case !isKept && isPythonFile(matter): // The line in the file is about the note itself, so only the index has this property.
			properties = append(properties, field{key: key, json: value})
			i.change(file, FindingIndexDiffers, fmt.Sprintf("the property %s: %s comes from the index. The file cannot have it, because its line %s is about the note itself", key, value, key))
		default:
			i.change(file, FindingIndexDiffers, fmt.Sprintf("the property %s: the file has %s, which is used, and the index %s", key, given.json, value))
		}
	}
	if len(retyped) > 0 {
		i.change(file, FindingValueType, "these properties have their type from the index: "+strings.Join(retyped, ", "))
	}
	return properties
}

func decodeJSON(text string) (value any) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return nil
	}
	return value
}

func isSameJSON(a, b string) bool {
	encodedA, errA := json.Marshal(decodeJSON(a))
	encodedB, errB := json.Marshal(decodeJSON(b))
	return errA == nil && errB == nil && string(encodedA) == string(encodedB)
}

// isSameText tells whether the Python version would write a value of the index as the file has it.
func isSameText(given field, indexed string) bool {
	if isSameJSON(given.json, indexed) || indexed == "null" && given.isEmpty() {
		return true
	}
	var inFile, inIndex []json.RawMessage
	isFileList := json.Unmarshal([]byte(given.json), &inFile) == nil && inFile != nil
	isIndexList := json.Unmarshal([]byte(indexed), &inIndex) == nil && inIndex != nil
	if isFileList || isIndexList {
		return isFileList && isIndexList && slices.EqualFunc(inFile, inIndex, func(a, b json.RawMessage) bool { return pythonValue(string(a)) == pythonValue(string(b)) })
	}
	return (given.text != "" || given.isEmpty()) && given.text == pythonValue(indexed)
}

// pythonValue is how the Python version writes a JSON value in a file, without the quotes of YAML.
func pythonValue(encoded string) string {
	decoder := json.NewDecoder(strings.NewReader(encoded))
	decoder.UseNumber()
	token, _ := decoder.Token()
	switch value := token.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(value)
	case string:
		return value
	}
	return pythonLiteral(decoder, token)
}

// pythonLiteral is how Python itself writes a value, such as {'a': None}. The order of the keys counts.
func pythonLiteral(decoder *json.Decoder, token json.Token) string {
	switch value := token.(type) {
	case nil:
		return "None"
	case bool:
		return map[bool]string{true: "True", false: "False"}[value]
	case string:
		quote := "'"
		if strings.Contains(value, "'") && !strings.Contains(value, `"`) {
			quote = `"`
		}
		return quote + strings.NewReplacer(`\`, `\\`, quote, `\`+quote, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(value) + quote
	case json.Delim:
		parts := []string{}
		for decoder.More() {
			next, _ := decoder.Token()
			part := pythonLiteral(decoder, next)
			if value == '{' {
				next, _ = decoder.Token()
				part += ": " + pythonLiteral(decoder, next)
			}
			parts = append(parts, part)
		}
		decoder.Token() // The end.
		if value == '{' {
			return "{" + strings.Join(parts, ", ") + "}"
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return fmt.Sprint(token) // A number.
}
