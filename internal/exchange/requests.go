package exchange

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
)

// NewNoteRequest asks for a new note.
type NewNoteRequest struct {
	Title      string           `json:"title"`
	Kind       string           `json:"kind"`
	Body       string           `json:"body"`
	Aliases    []string         `json:"aliases"`
	Properties notes.Properties `json:"properties"`
	Hidden     bool             `json:"hidden"`
}

// LongFields is for CheckShape.
func (NewNoteRequest) LongFields() LongFields {
	return LongFields{Level: 1, Most: map[string]int{"body": notes.MaxBodySize, "properties": notes.MaxDetailsSize}}
}

// Content returns what the note will hold.
func (r NewNoteRequest) Content() notes.Content {
	return notes.Content{Title: r.Title, Kind: r.Kind, Body: r.Body, Aliases: r.Aliases, Properties: r.Properties}
}

// ChangeRequest asks for a change of a note. What is left out stays as it is.
type ChangeRequest struct {
	From            string                     `json:"from"`
	Title           *string                    `json:"title"`
	Kind            *string                    `json:"kind"`
	Body            *string                    `json:"body"`
	Aliases         *[]string                  `json:"aliases"`
	Properties      *notes.Properties          `json:"properties"`
	SetProperties   map[string]json.RawMessage `json:"set_properties"`
	UnsetProperties []string                   `json:"unset_properties"`
	Hidden          *bool                      `json:"hidden"`
}

// LongFields is for CheckShape.
func (ChangeRequest) LongFields() LongFields {
	return LongFields{Level: 1, Most: map[string]int{"body": notes.MaxBodySize, "properties": notes.MaxDetailsSize,
		"set_properties": notes.MaxDetailsSize, "unset_properties": notes.MaxDetailsSize}}
}

// Change returns what to change in a note that has these properties now.
func (r ChangeRequest) Change(current notes.Properties) (notes.Change, error) {
	change := notes.Change{Title: r.Title, Kind: r.Kind, Body: r.Body, Aliases: r.Aliases, Properties: r.Properties, Hidden: r.Hidden}
	if len(r.SetProperties)+len(r.UnsetProperties) > 0 {
		if r.Properties != nil {
			current = *r.Properties
		}
		changed, err := current.With(r.SetProperties, r.UnsetProperties)
		if err != nil {
			return notes.Change{}, err
		}
		change.Properties = &changed
	}
	return change, nil
}

// ignored is for a value that is not needed. Nothing of it is copied.
type ignored struct{}

func (ignored) UnmarshalJSON([]byte) error { return nil }

// Parse reads a JSON object with the strict rules for properties: the standard decoder silently takes the last of two equal keys, and
// replaces half of a character. Unknown fields are refused. For a text from a visitor, CheckShape comes first.
func Parse[T any](encoded []byte) (item T, err error) {
	if err := notes.CheckObject(encoded); err != nil {
		return item, err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		var wrongType *json.UnmarshalTypeError
		if errors.As(err, &wrongType) { // Without the name of an embedded type, which says nothing to the caller.
			wrongType.Field = wrongType.Field[strings.LastIndex(wrongType.Field, ".")+1:]
			wrongType.Value = notes.Shorten(wrongType.Value) // It can have a number in full.
		}
		return item, err
	}
	// The decoder ignores case, and takes the last of "title" and "Title".
	var fields map[string]ignored
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return item, err
	}
	isGiven := map[string]bool{}
	for name := range fields {
		plain := strings.ToLower(strings.ToUpper(name)) // Both, for letters such as U+017F, which the decoder reads as "s".
		if isGiven[plain] {
			return item, fmt.Errorf("it gives %q twice, with other capital letters", notes.Shorten(plain))
		}
		isGiven[plain] = true
	}
	return item, nil
}
