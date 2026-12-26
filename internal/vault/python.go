package vault

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
)

// This file reads what the Python version of knoten wrote. Its notes have a family, which the start of the file name shows, and
// their files start with the keys kind, family and title.

const (
	familyKey     = "family"
	restrictedKey = "restricted"
	attachmentKey = "attachment"
	// placeholderText starts the file of a note that the vault was not allowed to read.
	placeholderText = "_Body not fetchable"

	trashFolder             = ".trash"
	pythonAttachmentsFolder = ".attachments"
)

// kindOfFamily gives the kind for each family of the Python version.
var kindOfFamily = map[string]string{
	"person":       notes.KindPerson,
	"organization": "organization",
	"entity":       "entity",
	"topic":        notes.KindTopic,
	"reference":    notes.KindSource,
	"literature":   "literature",
	"day":          notes.KindJournal,
	"journal":      notes.KindJournal,
	"file":         "file",
	"fleeting":     "fleeting",
	"permanent":    notes.KindNote,
}

var (
	familyOfFirst = map[byte]string{'@': "person", '$': "organization", '%': "entity", '&': "topic", '-': "fleeting", '!': "permanent"}
	// familyOfMark is for a mark after a citation key, as in "Key2026= Title". The order counts.
	familyOfMark = []struct{ mark, family string }{{"=", "reference"}, {".", "literature"}, {"+", "file"}}
	datedName    = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:\s+(.+))?$`)
)

// parsePythonName divides the name of a note as the Python version does.
func parsePythonName(name string) (family, title string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "fleeting", ""
	}
	if family, isFound := familyOfFirst[name[0]]; isFound {
		return family, strings.TrimSpace(name[1:])
	}
	for _, entry := range familyOfMark {
		if position := strings.Index(name, entry.mark+" "); position > 0 {
			return entry.family, strings.TrimSpace(name[position+2:])
		}
		if strings.HasSuffix(name, entry.mark) && len(name) > 1 {
			return entry.family, ""
		}
	}
	if match := datedName.FindStringSubmatch(name); match != nil {
		if match[2] == "" {
			return "day", name
		}
		return "journal", match[2]
	}
	return "fleeting", name
}

func isPythonFile(matter frontMatter) bool {
	family, hasFamily := matter.find(familyKey)
	_, hasKind := matter.find(kindKey)
	_, hasTitle := matter.find(titleKey)
	return hasFamily && hasKind && hasTitle && kindOfFamily[family.text] != ""
}

func isPlaceholder(file *sourceFile) bool {
	restricted, _ := file.matter.find(restrictedKey)
	return file.origin == fromPythonFile && restricted.json == "true" && file.saysPlaceholder
}

var pythonLine = regexp.MustCompile(`^([^\s:#"'][^:]*|"[^"]*"): ?(.*)$`)

// readPythonLines reads a front matter that is not valid YAML line by line, if the Python version wrote it. That version put no
// quotes around some values that need them, such as "- Title".
func readPythonLines(text string) (frontMatter, error) {
	var found frontMatter
	seen := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		parts := pythonLine.FindStringSubmatch(strings.TrimSuffix(line, "\r"))
		if parts == nil {
			return frontMatter{}, errors.New("a line is not a key and a value")
		}
		if seen[parts[1]] {
			return frontMatter{}, errors.New("a key is given twice")
		}
		seen[parts[1]] = true
		if single, err := readYAML(line + "\n"); err == nil && len(single.fields) == 1 && single.fields[0].key == parts[1] {
			found.fields = append(found.fields, single.fields[0])
			found.lost = append(found.lost, single.lost...)
			continue
		}
		value := parts[2]
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(value[1 : len(value)-1])
		}
		found.fields = append(found.fields, field{key: parts[1], text: value, json: jsonText(value)})
	}
	if !isPythonFile(found) {
		return frontMatter{}, errors.New("the Python version did not write it")
	}
	return found, nil
}

// trashName matches the name of a deleted note: its name, its id, and a number if that was taken.
var trashName = regexp.MustCompile(`^(.*)\.([0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12})(?:-\d+)?$`)

// findSlashes gives a note back the start of a title such as "! HTTP/2". The Python version made a folder of it, but wrote the
// title in the file too.
func (i *importer) findSlashes(file *sourceFile, matter frontMatter) {
	written, _ := matter.find(titleKey)
	if !strings.Contains(written.text, "/") {
		return
	}
	name := file.name
	for folder := path.Dir(file.path); folder != "."; folder = path.Dir(folder) {
		name = path.Base(folder) + "/" + name
		if _, title := parsePythonName(name); title == written.text {
			file.name = name
			return
		}
	}
	i.change(file, FindingTitle, fmt.Sprintf("the file says that its title is %q, and its name gives %q. The first one stays a property", written.text, file.name))
}

func (i *importer) refusePlaceholder(file *sourceFile) {
	i.report.PythonVault = true
	if !file.saysPlaceholder {
		i.refuse(file, FindingRefused, "the index says that the vault was not allowed to read this note, but the file has a text")
		return
	}
	i.report.Notes.Placeholders++
	i.refuse(file, FindingPlaceholder, "it only says that the vault was not allowed to read this note")
}
