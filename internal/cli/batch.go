package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vcoeur/knoten/internal/notes"
)

const maxBatchSize = 100 << 20

// batchDocument reports every item, in order. The items that failed do not stop the others.
type batchDocument struct {
	list[map[string]any]
	Failed int `json:"failed"`
}

// newNote is an item of create --batch.
type newNote struct {
	Title      string           `json:"title"`
	Kind       string           `json:"kind"`
	Body       string           `json:"body"`
	Aliases    []string         `json:"aliases"`
	Properties notes.Properties `json:"properties"`
	Hidden     bool             `json:"hidden"`
}

func (n newNote) text() string          { return n.Body }
func (n newNote) startingPoint() string { return "" }

func (p *program) createBatch(ctx context.Context, caller caller, path string) (result, error) {
	return runBatch(ctx, p, caller, path, func(v *vault, item newNote) (notes.Note, error) {
		return v.notes.Create(ctx, v.viewer, notes.Content{Title: item.Title, Kind: item.Kind, Body: item.Body,
			Aliases: item.Aliases, Properties: item.Properties}, item.Hidden)
	})
}

// noteChange is an item of edit --batch.
type noteChange struct {
	Note            string                     `json:"note"`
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

func (n noteChange) text() string {
	if n.Body == nil {
		return ""
	}
	return *n.Body
}

func (n noteChange) startingPoint() string { return n.From }

func (p *program) editBatch(ctx context.Context, caller caller, path string) (result, error) {
	return runBatch(ctx, p, caller, path, func(v *vault, item noteChange) (notes.Note, error) {
		if item.Note == "" || item.From == "" {
			return notes.Note{}, usageError(`an item needs "note", and "from" with the revision that it starts from`)
		}
		note, err := v.find(ctx, item.Note)
		if err != nil {
			return notes.Note{}, err
		}
		change := notes.Change{Title: item.Title, Kind: item.Kind, Body: item.Body, Aliases: item.Aliases, Properties: item.Properties, Hidden: item.Hidden}
		if len(item.SetProperties)+len(item.UnsetProperties) > 0 {
			properties := note.Properties
			if item.Properties != nil {
				properties = *item.Properties
			}
			if properties, err = mergeProperties(properties, item.SetProperties, item.UnsetProperties); err != nil {
				return notes.Note{}, err
			}
			change.Properties = &properties
		}
		return v.notes.Edit(ctx, v.viewer, note.ID, item.From, change)
	})
}

type batchItem interface {
	text() string
	startingPoint() string // The revision that it changes, or none.
}

func runBatch[Item batchItem](ctx context.Context, p *program, caller caller, path string, save func(*vault, Item) (notes.Note, error)) (result, error) {
	text, err := p.readText(ctx, path, maxBatchSize)
	if err != nil {
		return result{}, err
	}
	p.given.isBatch = true
	content := []byte(text)
	if len(content) > maxBatchSize {
		return result{}, failed("over_limit", "a batch can have at most %d bytes", maxBatchSize)
	}
	var items []json.RawMessage
	if !utf8.Valid(content) {
		return result{}, fmt.Errorf("the batch: %w", notes.ErrBadText)
	}
	if err := json.Unmarshal(content, &items); err != nil || items == nil {
		return result{}, failed("invalid", "the batch must be a JSON list of objects")
	}
	return p.withVault(ctx, caller, func(v *vault) (result, error) {
		return saveItems(ctx, v, items, func(item Item) (notes.Note, error) { return save(v, item) }), nil
	})
}

func saveItems[Item batchItem](ctx context.Context, v *vault, items []json.RawMessage, save func(Item) (notes.Note, error)) result {
	isInFile := v.program.given.isElsewhere
	report := batchDocument{list: list[map[string]any]{Data: []map[string]any{}, Total: len(items)}}
	var text strings.Builder
	code := 0
	for index, encoded := range items {
		var note notes.Note
		item, err := parseItem[Item](encoded)
		isUnreadable := err != nil
		if !isUnreadable {
			note, err = save(item)
		}
		if err != nil {
			given := givenText{text: item.text(), isElsewhere: isInFile}
			if isUnreadable {
				given.text, given.isBatch = string(encoded), true
			}
			err = v.program.keepItem(orStopped(ctx, err), given)
			row := v.program.errorDocument(ctx, err)
			row["index"], row["ok"] = index, false
			report.Data = append(report.Data, row)
			report.Failed++
			code = max(code, row["code"].(int))
			fmt.Fprintf(&text, "%d  failed: %s\n", index, v.program.message(err))
			continue
		}
		isChanged := note.RevisionID != item.startingPoint()
		word := "saved   "
		if !isChanged {
			word = "the same"
		}
		report.Data = append(report.Data, map[string]any{"index": index, "ok": true, "id": note.ID, "title": note.Title, "revision": note.RevisionID, "changed": isChanged})
		fmt.Fprintf(&text, "%d  %s  %s  %s\n", index, word, note.ID, note.Title)
	}
	fmt.Fprintf(&text, "%d saved, %d failed\n", len(items)-report.Failed, report.Failed)
	return result{data: report, text: text.String(), code: code}
}

// keepItem is keepGivenText for one item.
func (p *program) keepItem(err error, item givenText) error {
	if item.text == "" {
		return err
	}
	p.given = &item
	defer func() { p.given = nil }()
	return p.keepGivenText(err)
}

// parseItem reads an item with the strict rules for properties first: the standard decoder silently takes the last of two
// equal keys, and replaces half of a character.
func parseItem[Item any](encoded []byte) (item Item, err error) {
	object, err := notes.ParseProperties(encoded)
	if err != nil {
		return item, failed("invalid", "the item cannot be read: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(object.String())))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return item, failed("invalid", "the item cannot be read: %w", err)
	}
	// The decoder ignores case, and takes the last of "title" and "Title".
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return item, failed("invalid", "the item cannot be read: %w", err)
	}
	isGiven := map[string]bool{}
	for name := range fields {
		plain := strings.ToLower(strings.ToUpper(name)) // Both, for letters such as U+017F, which the decoder reads as "s".
		if isGiven[plain] {
			return item, failed("invalid", "the item cannot be read: it gives %q twice, with other capital letters", plain)
		}
		isGiven[plain] = true
	}
	return item, nil
}
