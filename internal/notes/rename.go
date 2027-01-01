package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// RenameType gives a type another name, in the schema and in every note that has it: also in hidden notes, in the inbox and in the trash.
// Each of these notes gets a revision. Everything is renamed or nothing, and nobody else can save meanwhile. startedFrom is as for
// SaveSchema, and so are the errors. It returns the new revision of the schema and the number of notes. Only the owner may do it.
func (n *Notebook) RenameType(ctx context.Context, viewer Viewer, startedFrom, name, newName string) (revisionID string, notes int, err error) {
	return n.rename(ctx, viewer, startedFrom, renaming{entry: typeEntry, from: name, to: newName})
}

// RenameProperty is RenameType for a property. It is refused if a note that is not in the trash has a property with each of the two
// names, because one value would be lost. Such a note in the trash stays as it is. What knoten uses itself keeps its name.
func (n *Notebook) RenameProperty(ctx context.Context, viewer Viewer, startedFrom, name, newName string) (revisionID string, notes int, err error) {
	return n.rename(ctx, viewer, startedFrom, renaming{entry: propertyEntry, from: name, to: newName})
}

// renaming is one new name for a type or a property.
type renaming struct{ entry, from, to string }

func (n *Notebook) rename(ctx context.Context, viewer Viewer, startedFrom string, names renaming) (revisionID string, notes int, err error) {
	err = n.write(ctx, viewer, owner, func(s *session) error {
		revisionID, err = s.renameInSchema(startedFrom, names)
		if err != nil || names.from == names.to {
			return err
		}
		notes, err = s.renameInNotes(names)
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return revisionID, notes, nil
}

func (s *session) renameInSchema(startedFrom string, names renaming) (revisionID string, err error) {
	current, err := s.loadSchemaNote()
	if err != nil {
		return "", err
	}
	if startedFrom != current.RevisionID {
		return "", &ConflictError{current}
	}
	renamed, err := names.inSchema(current.Properties)
	if err != nil || renamed == current.Properties {
		return current.RevisionID, err
	}
	next := current.state()
	next.Properties = renamed
	if next, err = next.after(current); err != nil {
		return "", err
	}
	saved, err := s.replace(current, next, nil)
	return saved.RevisionID, err
}

// inSchema renames the definition and whatever names it. The definition is moved as it is stored, so that the fields of a later version
// stay.
func (r renaming) inSchema(stored Properties) (Properties, error) {
	refuse := func(entry, reason, value string) (Properties, error) {
		return Properties{}, refuseBroken([]BrokenRule{newBrokenRule(entry, reason, value)})
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stored.String()), &entries); err != nil {
		return Properties{}, fmt.Errorf("read the schema: %w", err)
	}
	before := readSchema(stored)
	_, isType := before.Types[r.from]
	_, isProperty := before.Properties[r.from]
	_, isFixed := fixedProperties[r.from]
	_, willBeFixed := fixedProperties[r.to]
	switch {
	case r.entry == propertyEntry && isFixed:
		return refuse(r.entry+r.from, ReasonReserved, r.from)
	case r.entry == propertyEntry && willBeFixed:
		return refuse(r.entry+r.to, ReasonReserved, r.to)
	case r.entry == propertyEntry && !isProperty:
		return refuse(r.entry+r.from, ReasonUnknownProperty, r.from)
	case r.entry == typeEntry && !isType:
		return refuse(r.entry+r.from, ReasonUnknownType, r.from)
	case r.from == r.to:
		return stored, nil
	case !isEntryName(r.to):
		return refuse(r.entry+r.to, ReasonBadName, r.to)
	}
	if _, isTaken := entries[r.entry+r.to]; isTaken {
		return refuse(r.entry+r.to, ReasonSimilarName, r.to)
	}
	moved, err := stored.With(map[string]json.RawMessage{r.entry + r.to: entries[r.entry+r.from]}, []string{r.entry + r.from})
	if err != nil {
		return Properties{}, err
	}
	after := readSchema(moved)
	if after.isSimilar(r.entry)(r.to) {
		return refuse(r.entry+r.to, ReasonSimilarName, r.to)
	}
	if r.entry == typeEntry {
		r.inDestinations(after.Properties)
		if after.Today == r.from {
			after.Today = r.to
		}
	} else {
		r.inTypes(after.Types)
	}
	return after.store(moved)
}

func (r renaming) inDestinations(properties map[string]PropertyRule) {
	for name, rule := range properties {
		if rule.To != nil && slices.Contains(rule.To.Types, r.from) {
			rule.To = &Destination{Kind: rule.To.Kind, Types: r.inList(rule.To.Types)}
			properties[name] = rule
		}
	}
}

func (r renaming) inTypes(types map[string]TypeRule) {
	for name, rule := range types {
		rule.Requires = r.inList(rule.Requires)
		rule.Suggests = r.inList(rule.Suggests, rule.Requires...)
		types[name] = rule
	}
}

// inList names the new one only once, and not if it is among the others: a merge can leave a name in a list that no definition has.
func (r renaming) inList(names []string, others ...string) (renamed []string) {
	for _, name := range names {
		if name == r.from {
			name = r.to
		}
		if name != r.to || !slices.Contains(renamed, name) && !slices.Contains(others, name) {
			renamed = append(renamed, name)
		}
	}
	return renamed
}

// renameInNotes returns how many notes it has changed. A note that keeps another version of the schema after a conflict has definitions,
// not values, so it is left out.
func (s *session) renameInNotes(names renaming) (changed int, err error) {
	wanted, err := names.writtenInNotes()
	if err != nil {
		return 0, err
	}
	numbers, err := queryAll(s, scanNumber, `SELECT n.number FROM notes n WHERE n.kind <> '`+kindSchema+`' AND instr(n.properties, ?) > 0 ORDER BY n.id`, wanted)
	if err != nil {
		return 0, err
	}
	var haveBoth []BrokenRule
	for _, number := range numbers {
		current, _, err := scanNote(s.queryRow(`SELECT `+noteColumns+` FROM notes n WHERE n.number = ?`, number))
		if err != nil {
			return 0, err
		}
		properties, hasBoth, err := names.inNote(current.Properties)
		if err != nil {
			return 0, err
		}
		if hasBoth && !current.InTrash() {
			if haveBoth = append(haveBoth, newBrokenRule(names.entry+names.to, ReasonHasBoth, current.Title)); len(haveBoth) == mostRefused {
				break
			}
		}
		if len(haveBoth) > 0 || hasBoth || properties == current.Properties {
			continue
		}
		next := current.state()
		next.Properties = properties
		if err := s.replaceQuietly(current, next); err != nil {
			return 0, err
		}
		changed++
	}
	return changed, refuseBroken(haveBoth)
}

// writtenInNotes is a text that is in the properties of every note to change. It can be in others too, as in an object inside.
func (r renaming) writtenInNotes() (string, error) {
	property, value := r.from, json.RawMessage(`0`)
	if r.entry == typeEntry {
		property, value = propertyType, jsonText(r.from)
	}
	written, err := Properties{}.With(map[string]json.RawMessage{property: value}, nil)
	text := strings.TrimSuffix(strings.TrimPrefix(written.String(), "{"), "}")
	if r.entry == propertyEntry {
		text = strings.TrimSuffix(text, "0")
	}
	return text, err
}

func (r renaming) inNote(stored Properties) (renamed Properties, hasBoth bool, err error) {
	if r.entry == typeEntry {
		if typeName, isText := stored.text(propertyType); !isText || typeName != r.from {
			return stored, false, nil
		}
		renamed, err = stored.With(map[string]json.RawMessage{propertyType: jsonText(r.to)}, nil)
		return renamed, false, err
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stored.String()), &values); err != nil {
		return Properties{}, false, fmt.Errorf("read the properties: %w", err)
	}
	value, isThere := values[r.from]
	if !isThere {
		return stored, false, nil
	}
	if _, hasBoth = values[r.to]; hasBoth {
		return stored, true, nil
	}
	renamed, err = stored.With(map[string]json.RawMessage{r.to: value}, []string{r.from})
	return renamed, false, err
}

// replaceQuietly adds a revision to one of many notes that change together, without the rules of the schema. The date of the last change stays:
// nobody has worked on the note, and in the trash this date says when it was deleted.
func (s *session) replaceQuietly(current Note, next state) error {
	next, err := next.after(current)
	if err == nil {
		err = s.readingOf(next.Content).checkCounts(len(next.Aliases))
	}
	if err != nil {
		return fmt.Errorf("note %s: %w", current.ID, err)
	}
	_, err = s.save(revision{noteID: current.ID, parentID: current.RevisionID, noteCreated: current.Created.UnixMilli(),
		created: current.Updated.UnixMilli(), author: s.viewer.author(), state: next}, nil)
	return err
}

// NoteCounts says how many live notes there are, without those in the trash.
type NoteCounts struct {
	// ByKind has each kind with a rule, and the inbox.
	ByKind map[string]int
	// ByType has each type of the schema. A note counts if it is of the kind of the type: one in the inbox does not.
	ByType map[string]int
}

// CountBySchema counts the notes of each kind and of each type in the schema. It can return ErrTooSlow.
func (n *Notebook) CountBySchema(ctx context.Context, viewer Viewer) (counts NoteCounts, err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		counts = NoteCounts{ByKind: map[string]int{KindSource: 0, KindLiterature: 0, KindNote: 0, KindEntity: 0, KindInbox: 0}, ByType: map[string]int{}}
		schema, err := s.loadSchema()
		if err != nil {
			return err
		}
		for name := range schema.Types {
			counts.ByType[name] = 0
		}
		types, typesErr := jsonList(slices.Sorted(maps.Keys(schema.Types)))
		kinds, kindsErr := jsonList(slices.Sorted(maps.Keys(counts.ByKind)))
		if err := errors.Join(typesErr, kindsErr); err != nil {
			return err
		}
		// Only names of the schema are put in groups: agents choose how many others there are, and how long.
		_, err = queryAll(s, func(row scanner) (none struct{}, err error) {
			var kind, typeName string
			var notes int
			err = row.Scan(&kind, &typeName, &notes)
			counts.ByKind[kind] += notes
			if schema.Types[typeName].Kind == kind {
				counts.ByType[typeName] += notes
			}
			return none, err
		}, `SELECT n.kind, CASE WHEN `+typeOf("n")+` IN (SELECT value FROM json_each(?)) THEN `+typeOf("n")+` ELSE '' END AS type_name, count(*)
			FROM notes n WHERE n.deleted_at IS NULL AND n.kind IN (SELECT value FROM json_each(?)) AND `+viewer.sees("n")+` GROUP BY n.kind, type_name`, types, kinds)
		return err
	})
	return counts, err
}
