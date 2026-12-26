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

// Parse reads a JSON object with the strict rules for properties first: the standard decoder silently takes the last of two
// equal keys, and replaces half of a character. Unknown fields are refused.
func Parse[T any](encoded []byte) (item T, err error) {
	object, err := notes.ParseProperties(encoded)
	if err != nil {
		return item, err
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(object.String())))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		var wrongType *json.UnmarshalTypeError
		if errors.As(err, &wrongType) { // Without the name of an embedded type, which says nothing to the caller.
			wrongType.Field = wrongType.Field[strings.LastIndex(wrongType.Field, ".")+1:]
		}
		return item, err
	}
	// The decoder ignores case, and takes the last of "title" and "Title".
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return item, err
	}
	isGiven := map[string]bool{}
	for name := range fields {
		plain := strings.ToLower(strings.ToUpper(name)) // Both, for letters such as U+017F, which the decoder reads as "s".
		if isGiven[plain] {
			return item, fmt.Errorf("it gives %q twice, with other capital letters", plain)
		}
		isGiven[plain] = true
	}
	return item, nil
}
