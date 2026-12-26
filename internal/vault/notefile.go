package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// The keys that knoten writes at the top of a file. A property of the user with one of these names goes under
// propertiesKey instead, so the two never clash.
const (
	formatKey     = "knoten"
	idKey         = "id"
	titleKey      = "title"
	kindKey       = "kind"
	aliasesKey    = "aliases"
	createdKey    = "created"
	updatedKey    = "updated"
	hiddenKey     = "hidden"
	propertiesKey = "properties"
)

var reservedKeys = []string{formatKey, idKey, titleKey, kindKey, aliasesKey, createdKey, updatedKey, hiddenKey, propertiesKey}

// fileFormat is the value of formatKey. A file with a higher one comes from a later version.
const fileFormat = "1"

const (
	fence = "---\n"
	// timeFormat keeps the milliseconds, which is all that knoten stores.
	timeFormat = "2006-01-02T15:04:05.000Z"
)

// renderNote gives the text of the file of a note: its properties, a blank line, then the body byte for byte. It reads the text
// again and fails if that would not give the same note.
func renderNote(note notes.Note) (string, error) {
	properties, err := decodeProperties(note.Properties)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	text.WriteString(fence)
	writeYAMLField(&text, formatKey, json.Number(fileFormat))
	writeYAMLField(&text, idKey, note.ID)
	writeYAMLField(&text, titleKey, note.Title)
	writeYAMLField(&text, kindKey, note.Kind)
	if len(note.Aliases) > 0 {
		aliases := make([]any, len(note.Aliases))
		for position, alias := range note.Aliases {
			aliases[position] = alias
		}
		writeYAMLField(&text, aliasesKey, aliases)
	}
	writeYAMLField(&text, createdKey, note.Created.UTC().Format(timeFormat))
	writeYAMLField(&text, updatedKey, note.Updated.UTC().Format(timeFormat))
	if note.Hidden {
		writeYAMLField(&text, hiddenKey, true)
	}
	clashing := map[string]any{}
	for _, key := range slices.Sorted(maps.Keys(properties)) {
		if slices.Contains(reservedKeys, key) {
			clashing[key] = properties[key]
		} else {
			writeYAMLField(&text, key, properties[key])
		}
	}
	if len(clashing) > 0 {
		writeYAMLField(&text, propertiesKey, clashing)
	}
	text.WriteString(fence + "\n")
	text.WriteString(note.Body)

	readBack, err := readKnotenFile(text.String())
	if err != nil {
		return "", fmt.Errorf("the file could not be read again: %w", err)
	}
	if differences := readBack.differences(note); len(differences) > 0 {
		return "", fmt.Errorf("the file would change this note: %s", strings.Join(differences, ", "))
	}
	return text.String(), nil
}

func decodeProperties(properties notes.Properties) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(properties.String()))
	decoder.UseNumber()
	decoded := map[string]any{}
	return decoded, decoder.Decode(&decoded)
}

// noteFile is what a file says about a note.
type noteFile struct {
	notes.Imported
	inTrash bool
	// hasDates is false if one of the dates is a guess, because the file does not give it.
	hasDates bool
	// hasDeletionDate is false if the date of the deletion is that of the import.
	hasDeletionDate bool
}

// differences names the parts in which a stored note is not what the file says.
func (f noteFile) differences(stored notes.Note) (names []string) {
	add := func(name string, isEqual bool) {
		if !isEqual {
			names = append(names, name)
		}
	}
	add("title", f.Content.Title == stored.Title)
	add("kind", f.Content.Kind == stored.Kind)
	add("text", f.Content.Body == stored.Body)
	add("properties", f.Content.Properties == stored.Properties)
	add("aliases", slices.Equal(f.Content.Aliases, stored.Aliases))
	add("hidden switch", f.Hidden == stored.Hidden)
	add("place in the trash", f.inTrash == stored.InTrash())
	if f.hasDates {
		add("creation date", f.Created.UnixMilli() == stored.Created.UnixMilli())
		// Moving a note to the trash gives it a new date.
		add("date of the last change", f.inTrash || f.Updated.UnixMilli() == stored.Updated.UnixMilli())
	}
	if f.hasDeletionDate {
		add("date of the deletion", !stored.InTrash() || f.Deleted.UnixMilli() == stored.Deleted.UnixMilli())
	}
	return names
}

// splitFrontMatter divides a text into the YAML between two lines --- and the rest.
func splitFrontMatter(text string) (yamlText, body string, found bool) {
	text = strings.TrimPrefix(text, "\ufeff")
	first, rest, _ := strings.Cut(text, "\n")
	if strings.TrimSuffix(first, "\r") != "---" {
		return "", "", false
	}
	for position := 0; position < len(rest); {
		line, _, hasEnd := strings.Cut(rest[position:], "\n")
		next := position + len(line)
		if hasEnd {
			next++
		}
		if strings.TrimSuffix(line, "\r") == "---" {
			return rest[:position], rest[next:], true
		}
		position = next
	}
	return "", "", false
}

// withoutBlankLine removes the line that knoten writes between the properties and the body.
func withoutBlankLine(body string) string {
	if after, found := strings.CutPrefix(body, "\r\n"); found {
		return after
	}
	return strings.TrimPrefix(body, "\n")
}

var errNotKnotenFile = errors.New("knoten did not write this file")

// readKnotenFile reads what renderNote wrote, also after someone edited it.
func readKnotenFile(text string) (noteFile, error) {
	yamlText, body, found := splitFrontMatter(text)
	if !found {
		return noteFile{}, errNotKnotenFile
	}
	matter, err := readYAML(yamlText)
	if err != nil {
		return noteFile{}, errors.Join(errNotKnotenFile, err)
	}
	return knotenNote(matter, withoutBlankLine(body))
}

func isKnotenFile(matter frontMatter) bool {
	format, hasFormat := matter.find(formatKey)
	_, hasID := matter.find(idKey)
	_, hasTitle := matter.find(titleKey)
	return hasFormat && hasID && hasTitle && wholeNumber.MatchString(format.json)
}

var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

func knotenNote(matter frontMatter, body string) (note noteFile, err error) {
	if !isKnotenFile(matter) {
		return noteFile{}, errNotKnotenFile
	}
	if format, _ := matter.find(formatKey); format.json != fileFormat {
		return noteFile{}, fmt.Errorf("it has the format %s of a later version of knoten", format.json)
	}
	note.Content.Body = body
	note.Content.Aliases = []string{}
	properties := []field{}
	for _, found := range matter.fields {
		var err error
		if isText := found.text != "" || found.isEmpty(); !isText && slices.Contains([]string{idKey, titleKey, kindKey}, found.key) {
			return noteFile{}, fmt.Errorf("the value of %s is not a text", found.key)
		}
		switch found.key {
		case formatKey:
		case idKey:
			note.ID = found.text
		case titleKey:
			note.Content.Title = found.text
		case kindKey:
			note.Content.Kind = found.text
		case aliasesKey:
			note.Content.Aliases, err = readAliases(found)
		case createdKey:
			note.Created, err = time.Parse(time.RFC3339, found.text)
		case updatedKey:
			note.Updated, err = time.Parse(time.RFC3339, found.text)
		case hiddenKey:
			if err = json.Unmarshal([]byte(found.json), &note.Hidden); saysHidden(frontMatter{fields: []field{found}}) {
				err = nil // In another spelling, such as on. The import reports it and hides the note.
			}
		case propertiesKey:
			var nested map[string]json.RawMessage
			err = json.Unmarshal([]byte(found.json), &nested)
			for key, value := range nested {
				properties = append(properties, field{key: key, json: string(value)})
			}
		default:
			properties = append(properties, found)
		}
		if err != nil {
			return noteFile{}, fmt.Errorf("the value of %s cannot be used: %w", found.key, err)
		}
	}
	note.hasDates = !note.Created.IsZero() && !note.Updated.IsZero()
	note.Content.Properties, err = joinProperties(properties)
	return note, err
}

// readAliases accepts a list of texts, or one text.
func readAliases(found field) (aliases []string, err error) {
	if found.json == "null" {
		return []string{}, nil
	}
	if found.text != "" {
		return []string{found.text}, nil
	}
	var values []any
	decoder := json.NewDecoder(strings.NewReader(found.json))
	decoder.UseNumber() // An alias such as 1984 looks like a number.
	if err := decoder.Decode(&values); err != nil {
		return nil, err
	}
	aliases = []string{}
	for _, value := range values {
		switch value := value.(type) {
		case string:
			aliases = append(aliases, value)
		case json.Number:
			aliases = append(aliases, value.String())
		default:
			return nil, fmt.Errorf("%v is not a text", value)
		}
	}
	return aliases, nil
}

// joinProperties makes properties of fields. It refuses a key that is there twice.
func joinProperties(fields []field) (notes.Properties, error) {
	var object bytes.Buffer
	object.WriteByte('{')
	for position, added := range fields {
		if position > 0 {
			object.WriteByte(',')
		}
		object.WriteString(jsonText(added.key) + ":" + added.json)
	}
	object.WriteByte('}')
	return notes.ParseProperties(object.Bytes())
}
