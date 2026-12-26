package notes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// ErrBadProperties means that a text is not a JSON object that can be kept without losing something.
var ErrBadProperties = errors.New("not valid properties")

// Properties is a JSON object kept with a note. Its keys are sorted, at every depth, and each number keeps the
// digits it was written with. The zero value is the empty object.
type Properties struct {
	canonical string // Empty for the empty object, so that == compares two values.
}

// ParseProperties reads a JSON object. It refuses what JSON readers would silently change: a key given twice,
// and half of a surrogate pair.
func ParseProperties(text []byte) (Properties, error) {
	if !utf8.Valid(text) {
		return Properties{}, fmt.Errorf("%w: %w", ErrBadProperties, ErrBadText)
	}
	if !json.Valid(text) { // Also refuses extreme nesting, which readValue relies on.
		return Properties{}, fmt.Errorf("%w: this is not JSON", ErrBadProperties)
	}
	if hasLoneSurrogate(text) {
		return Properties{}, fmt.Errorf("%w: a \\u escape is half of a character", ErrBadProperties)
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	value, err := readValue(decoder)
	if err != nil {
		return Properties{}, fmt.Errorf("%w: %w", ErrBadProperties, err)
	}
	object, isObject := value.(map[string]any)
	if !isObject {
		return Properties{}, fmt.Errorf("%w: they must be a JSON object", ErrBadProperties)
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
			return Properties{}, fmt.Errorf("%w: the value of %q is not JSON", ErrBadProperties, key)
		}
		object[key] = value
	}
	text, err := json.Marshal(object)
	if err != nil {
		return Properties{}, err
	}
	return ParseProperties(text)
}

// storedProperties trusts a text that this package wrote.
func storedProperties(text string) Properties {
	if text == "{}" {
		return Properties{}
	}
	return Properties{text}
}

// readValue is needed because the standard decoder keeps only the last of two equal keys.
func readValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := map[string]any{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			if _, isRepeated := object[key.(string)]; isRepeated {
				return nil, fmt.Errorf("the key %q is given twice", key)
			}
			if object[key.(string)], err = readValue(decoder); err != nil {
				return nil, err
			}
		}
		_, err = decoder.Token() // The closing brace.
		return object, err
	case json.Delim('['):
		list := []any{}
		for decoder.More() {
			value, err := readValue(decoder)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err = decoder.Token() // The closing bracket.
		return list, err
	}
	return token, nil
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
