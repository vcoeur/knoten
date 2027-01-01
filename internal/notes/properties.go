package notes

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrBadProperties means that a text is not a JSON object that can be kept without losing something.
var ErrBadProperties = errors.New("not valid properties")

// Properties is a JSON object kept with a note. Its keys are sorted, at every depth, and each number keeps the
// digits it was written with. The zero value is the empty object.
type Properties struct {
	canonical string // Empty for the empty object, so that == compares two values.
}

// CheckObject refuses a text that is not a JSON object, and what JSON readers would silently change: a key given twice, and half of a
// surrogate pair. It copies nothing but the keys.
func CheckObject(text []byte) error {
	if !utf8.Valid(text) {
		return fmt.Errorf("%w: %w", ErrBadProperties, ErrBadText)
	}
	if !json.Valid(text) { // Also refuses extreme nesting.
		return fmt.Errorf("%w: this is not JSON", ErrBadProperties)
	}
	if bytes.TrimLeft(text, " \t\r\n")[0] != '{' {
		return fmt.Errorf("%w: they must be a JSON object", ErrBadProperties)
	}
	if hasLoneSurrogate(text) {
		return fmt.Errorf("%w: a \\u escape is half of a character", ErrBadProperties)
	}
	if key, isRepeated := repeatedKey(text); isRepeated {
		return fmt.Errorf("%w: the key %q is given twice", ErrBadProperties, Shorten(key))
	}
	return nil
}

// ParseProperties reads a JSON object with the rules of CheckObject.
func ParseProperties(text []byte) (Properties, error) {
	if err := CheckObject(text); err != nil {
		return Properties{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil {
		return Properties{}, fmt.Errorf("%w: %w", ErrBadProperties, err)
	}
	if len(object) == 0 {
		return Properties{}, nil
	}
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical) // Sorts the keys.
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(object); err != nil {
		return Properties{}, fmt.Errorf("%w: %w", ErrBadProperties, err)
	}
	return Properties{string(bytes.TrimSuffix(canonical.Bytes(), []byte("\n")))}, nil
}

// String returns the JSON text of the object.
func (p Properties) String() string {
	if p.canonical == "" {
		return "{}"
	}
	return p.canonical
}

// MarshalJSON returns the object itself.
func (p Properties) MarshalJSON() ([]byte, error) { return []byte(p.String()), nil }

// UnmarshalJSON reads the object with the rules of ParseProperties.
func (p *Properties) UnmarshalJSON(text []byte) (err error) {
	*p, err = ParseProperties(text)
	return err
}

// decodeAny reads JSON of any form. Its numbers become a json.Number, because one such as 5e10384 is too large for Go.
func decodeAny(text string, value any) error {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	return decoder.Decode(value)
}

// With returns the object with some values set and some keys removed. The other values stay as they are written. A value is JSON.
func (p Properties) With(values map[string]json.RawMessage, removed []string) (Properties, error) {
	object := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(p.String()), &object); err != nil {
		return Properties{}, err
	}
	for _, key := range removed {
		delete(object, key)
	}
	for key, value := range values {
		if !json.Valid(value) {
			return Properties{}, fmt.Errorf("%w: the value of %q is not JSON", ErrBadProperties, Shorten(key))
		}
		object[key] = value
	}
	text, err := json.Marshal(object)
	if err != nil {
		return Properties{}, err
	}
	return ParseProperties(text)
}

const oldPrefix = "old-"

// OldKind is the property that keeps the kind of a note that went to the inbox because it did not fit.
const OldKind = oldPrefix + propertyKind

// WithOldKind returns the object with the kind that the note had. If OldKind has another value already, the name gets a number.
func (p Properties) WithOldKind(kind string) (Properties, error) {
	return p.withOld(propertyKind, jsonText(kind))
}

// withOld keeps a value that something else replaces, under a name that starts with old- and has no other value.
func (p Properties) withOld(replaced string, value json.RawMessage) (Properties, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(p.String()), &values); err != nil {
		return Properties{}, err
	}
	name := oldPrefix + replaced
	for number := 2; !bytes.Equal(values[name], value); number++ {
		if _, isTaken := values[name]; !isTaken {
			return p.With(map[string]json.RawMessage{name: value}, nil)
		}
		name = fmt.Sprintf("%s%s-%d", oldPrefix, replaced, number)
	}
	return p, nil
}

// LinkTargets returns the titles in the [[links]] of the values, as written and in their order. It has the links that count as links of
// a note with these properties, and no others.
func (p Properties) LinkTargets() (targets []string) {
	for _, link := range readContent(Content{Properties: p}).links {
		targets = append(targets, link.target)
	}
	return targets
}

// links returns the [[links]] in all texts among the values, at any depth. It goes through the keys of each object in their sorted
// order, so that every device finds the same links in the same order.
func (p Properties) links() []noteLink {
	if !strings.Contains(p.canonical, "[[") { // Most notes. Also two lists in each other start like this.
		return nil
	}
	var values map[string]any
	if decodeAny(p.canonical, &values) != nil {
		return nil // They are damaged, which Check finds by the hash of the revision.
	}
	return appendLinks(nil, values)
}

// propertyValue is a value as a filter compares it: a text, a number or a boolean, alone or directly in a list.
type propertyValue struct {
	name     string
	position int // In the list.
	key      string
	isLink   bool // The value is one [[link]] and nothing else, and key is that of its target.
}

// values returns what a filter can find, by name and position. The type comes first, then the source and then the other names in their sorted
// order, until there are MaxPropertyValues or MaxPropertyValuesSize: so every device leaves out the same ones, and never the type of a note or
// the source of a literature note. A name that is too long is left out too, and so is a value, except a link.
func (p Properties) values() []propertyValue {
	if p.canonical == "" {
		return nil
	}
	var stored map[string]any
	if decodeAny(p.canonical, &stored) != nil {
		return nil // They are damaged, as in links.
	}
	// A list in one of the first two could fill all the room before the other one.
	first := []string{propertyType, propertySource}
	place := func(name string) int {
		position := slices.Index(first, name)
		if position < 0 {
			return 2 * len(first)
		}
		if _, isList := stored[name].([]any); isList {
			position += len(first)
		}
		return position
	}
	names := slices.SortedFunc(maps.Keys(stored), func(a, b string) int { return cmp.Or(place(a)-place(b), strings.Compare(a, b)) })
	var found []propertyValue
	size := 0
	for _, name := range names {
		list, isList := stored[name].([]any)
		if !isList {
			list = []any{stored[name]}
		}
		if len(name) > MaxNameSize {
			continue
		}
		for position, value := range list {
			key, isLink := valueKey(value)
			if key == "" {
				continue
			}
			if size += len(name) + len(key); len(found) == MaxPropertyValues || size > MaxPropertyValuesSize {
				break
			}
			found = append(found, propertyValue{name, position, key, isLink})
		}
	}
	slices.SortFunc(found, func(a, b propertyValue) int { return cmp.Or(strings.Compare(a.name, b.name), a.position-b.position) })
	return found
}

// valueKey returns an empty key for what no filter can find.
func valueKey(value any) (key string, isLink bool) {
	switch value := value.(type) {
	case string:
		if key, isLink := keyOfLink(value); isLink {
			return key, true // Also of a long one, whose label or heading can be long: the rules accept it as a source.
		}
		if len(value) > MaxNameSize {
			return "", false
		}
		if key = fold(strings.TrimSpace(value)); len(key) > MaxNameSize {
			return "", false
		}
		return key, false
	case json.Number:
		return valueKey(value.String())
	case bool:
		return strconv.FormatBool(value), false
	}
	return "", false
}

func appendLinks(found []noteLink, value any) []noteLink {
	switch value := value.(type) {
	case string:
		return append(found, linksInText(value)...)
	case []any:
		for _, element := range value {
			found = appendLinks(found, element)
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			found = appendLinks(found, value[key])
		}
	}
	return found
}

// storedProperties trusts a text that this package wrote.
func storedProperties(text string) Properties {
	if text == "{}" {
		return Properties{}
	}
	return Properties{text}
}

// repeatedKey looks through valid JSON for a key that one object has twice. The standard decoder keeps only the last one.
func repeatedKey(text []byte) (key string, isRepeated bool) {
	var open []map[string]bool // The keys of each list or object around this place. Nil as long as there are none.
	for position := 0; position < len(text); position++ {
		switch text[position] {
		case '{', '[':
			open = append(open, nil)
		case '}', ']':
			open = open[:len(open)-1]
		case '"':
			start := position
			for position++; text[position] != '"'; position++ {
				if text[position] == '\\' {
					position++
				}
			}
			next := position + 1
			for next < len(text) && strings.IndexByte(" \t\r\n", text[next]) >= 0 {
				next++
			}
			if next == len(text) || text[next] != ':' {
				continue // It is a value.
			}
			json.Unmarshal(text[start:position+1], &key) // Two ways to write a key can mean the same.
			keys := &open[len(open)-1]
			if (*keys)[key] {
				return key, true
			}
			if *keys == nil {
				*keys = map[string]bool{}
			}
			(*keys)[key] = true
		}
	}
	return "", false
}

// hasLoneSurrogate looks through valid JSON for a \u escape that is half of a character.
func hasLoneSurrogate(text []byte) bool {
	escapeAt := func(position int) (value uint64, ok bool) {
		if position+6 > len(text) || text[position] != '\\' || text[position+1] != 'u' {
			return 0, false
		}
		value, err := strconv.ParseUint(string(text[position+2:position+6]), 16, 16)
		return value, err == nil
	}
	for position := 0; position < len(text); position++ {
		if text[position] != '\\' {
			continue
		}
		value, isUnicode := escapeAt(position)
		switch {
		case !isUnicode:
			position++ // Skips the escaped character, which may be another backslash.
		case value >= 0xD800 && value < 0xDC00:
			low, ok := escapeAt(position + 6)
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			position += 11
		case value >= 0xDC00 && value <= 0xDFFF:
			return true
		default:
			position += 5
		}
	}
	return false
}
