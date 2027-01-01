package notes

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Conversion is what Convert has done, or what PlanConversion says that it would do.
type Conversion struct {
	// Notes counts the notes that change. Hidden and InTrash are among them, and so are OldValues: those whose own type or date did not
	// fit and is kept under another name.
	Notes, Hidden, InTrash, OldValues int
	// Changes has each way in which they change, sorted.
	Changes []ConvertedNotes
	// MissingTypes are the types that the schema does not have any more, so that their notes go to the inbox.
	MissingTypes []string
	// Refused are the notes that stay as they are, because the change would take them over a limit.
	Refused []RefusedConversion
	// ToRepair are all live notes that do not fit the schema afterwards, as Misfits lists them.
	ToRepair PageOf[Misfit]
}

// ConvertedNotes counts the notes of one old kind that become the same. Type is empty in the inbox.
type ConvertedNotes struct {
	OldKind, Kind, Type string
	Notes               int
}

// RefusedConversion is a note that could not be converted.
type RefusedConversion struct {
	Summary
	Reason string
}

const (
	kindFleeting = "fleeting" // Of an entry of the inbox in version 1, which also had the tag.
	kindJournal  = "journal"
	tagInbox     = "inbox"
)

// typesOfOldKinds says what the kinds of version 1 are now. Every other kind that does not exist any more goes to the inbox.
var typesOfOldKinds = map[string]struct{ kind, typeName string }{
	"person": {KindEntity, "person"}, "topic": {KindEntity, "topic"}, kindJournal: {KindNote, "journal"}, KindNote: {KindNote, "draft"},
}

// PlanConversion tells what Convert would do, and changes nothing. Only the owner may use it.
func (n *Notebook) PlanConversion(ctx context.Context, viewer Viewer) (Conversion, error) {
	planned, plan, err := n.planConversion(ctx, viewer)
	if err != nil {
		return Conversion{}, err
	}
	after := map[string]Content{}
	for _, note := range planned {
		after[note.ID] = note.next.Content
	}
	plan.ToRepair, err = n.misfits(ctx, viewer, WholeList, func(s *session) (findProblems, error) {
		schema, err := s.loadSchema()
		stored := s.linkFinder()
		judged := newJudge(schema, func(key string) (linkedNote, bool, error) {
			found, exists, err := stored(key)
			if next, isChanged := after[found.id]; exists && isChanged {
				found.kind = next.Kind
				found.typeName, _ = next.Properties.text(propertyType)
			}
			return found, exists, err
		})
		return func(ctx context.Context, note Summary, properties Properties) ([]BrokenRule, error) {
			if next, isChanged := after[note.ID]; isChanged {
				return judged.problems(ctx, next)
			}
			return judged.problems(ctx, Content{Kind: note.Kind, Properties: properties})
		}, err
	})
	for position, misfit := range plan.ToRepair.Items {
		if next, isChanged := after[misfit.ID]; isChanged {
			plan.ToRepair.Items[position].Kind = next.Kind
		}
	}
	return plan, err
}

// Convert gives the notes of version 1 a kind and a type of this version: also the hidden ones, which stay hidden, and those in the trash,
// because a restore would bring back a kind that does not exist. No text changes. A source or a literature note keeps its kind, also if it
// lacks something.
//
// It can be stopped at any point and started again, and others can save meanwhile. With an error, it returns what it has done until then. Only
// the owner may do it.
func (n *Notebook) Convert(ctx context.Context, viewer Viewer) (Conversion, error) {
	done := newConversion()
	planned, _, err := n.planConversion(ctx, viewer)
	if err != nil {
		return done, err
	}
	// The entities first: nobody can name one as an author before.
	place := func(note plannedConversion) int {
		if note.next.Kind == KindEntity {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(planned, func(a, b plannedConversion) int { return place(a) - place(b) })
	for len(planned) > 0 {
		changed, err := n.convertSome(ctx, viewer, planned)
		if err != nil {
			return done, err
		}
		for _, note := range changed {
			done.add(note)
		}
		planned = planned[len(changed):]
		time.Sleep(derivePause)
	}
	done.ToRepair, err = n.Misfits(ctx, viewer, WholeList)
	return done, err
}

// convertStep is how long the write lock is held at a time, plus the time for one note. Only tests change it.
var convertStep = 250 * time.Millisecond

// convertSome converts the first of these notes in one transaction, and returns as many as it has looked at. They can have changed since
// they were planned, and so can the schema.
func (n *Notebook) convertSome(ctx context.Context, viewer Viewer, planned []plannedConversion) (changed []plannedConversion, err error) {
	var ready *reading
	err = n.read(ctx, viewer, func(s *session) error {
		rules, err := s.newConverter()
		if err != nil {
			return err
		}
		_, next, err := s.convertNow(rules, planned[0].ID)
		ready = readContent(next.Content)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = n.writeReading(ctx, viewer, owner, ready, func(s *session) error {
		rules, err := s.newConverter()
		if err != nil {
			return err
		}
		started := time.Now()
		for position, note := range planned {
			if position > 0 && (time.Since(started) >= convertStep || note.size > quicklyRead) {
				return nil
			}
			current, next, err := s.convertNow(rules, note.ID)
			if err != nil {
				return err
			}
			outcome := plannedConversion{Summary: current.Summary, next: next}
			if next.isChanged {
				state := current.state()
				state.Content = next.Content
				err := s.replaceQuietly(current, state)
				if errors.Is(err, ErrTooLong) {
					outcome.refusal = err.Error()
				} else if err != nil {
					return err
				}
			}
			changed = append(changed, outcome)
		}
		return nil
	})
	return changed, err
}

// convertNow returns a note as it is, and as the conversion leaves it. Nothing changes in one that is gone by now.
func (s *session) convertNow(rules converter, id string) (current Note, next converted, err error) {
	current, number, err := s.load(id)
	if errors.Is(err, ErrNotFound) {
		return current, next, nil
	}
	if err != nil {
		return current, next, err
	}
	var isTagged bool
	if err := s.queryRow(`SELECT `+hasInboxTag+` FROM notes n WHERE n.number = ?`, number).Scan(&isTagged); err != nil {
		return current, next, err
	}
	next, err = rules.convert(current.content(), isTagged)
	return current, next, err
}

// plannedConversion is a note with what becomes of it. Its text is left out of both.
type plannedConversion struct {
	Summary
	next    converted
	size    int // Of its text and its properties.
	refusal string
}

const hasInboxTag = `EXISTS (SELECT 1 FROM note_tags t WHERE t.note = n.number AND t.tag = '` + tagInbox + `')`

// planConversion finds the notes that change. A note that keeps another version of the schema after a conflict has the kind of the schema and
// is left out. In version 1, a person could choose that word too.
func (n *Notebook) planConversion(ctx context.Context, viewer Viewer) (planned []plannedConversion, plan Conversion, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, plan, err
	}
	plan = newConversion()
	err = n.read(ctx, viewer, func(s *session) error {
		rules, err := s.newConverter()
		if err != nil {
			return err
		}
		return s.eachRow(func(row scanner) (goOn bool, err error) {
			var note plannedConversion
			var properties string
			var isTagged bool
			if note.Summary, err = scanSummary(row, &properties, &isTagged, &note.size); err != nil {
				return false, err
			}
			note.next, err = rules.convert(Content{Title: note.Title, Kind: note.Kind, Properties: storedProperties(properties)}, isTagged)
			if err == nil && note.next.isChanged {
				planned = append(planned, note)
				plan.add(note)
			}
			return err == nil, err
		}, `SELECT `+summaryColumns+`, n.properties, `+hasInboxTag+`, octet_length(n.body) + octet_length(n.properties) FROM notes n
			WHERE n.kind NOT IN ('`+KindSource+`', '`+KindLiterature+`', '`+KindEntity+`', '`+KindInbox+`') AND `+viewer.sees("n")+`
				AND NOT (n.kind = '`+kindSchema+`' AND EXISTS (SELECT 1 FROM revisions f WHERE f.note_id = n.id AND `+isConflictNote+`))
			ORDER BY n.id`)
	})
	return planned, plan, err
}

func newConversion() Conversion {
	return Conversion{Changes: []ConvertedNotes{}, MissingTypes: []string{}, Refused: []RefusedConversion{}, ToRepair: PageOf[Misfit]{Items: []Misfit{}}}
}

func (c *Conversion) add(note plannedConversion) {
	if !note.next.isChanged {
		return
	}
	if note.refusal != "" {
		c.Refused = append(c.Refused, RefusedConversion{note.Summary, note.refusal})
		return
	}
	c.Notes++
	count := func(number *int, isOne bool) {
		if isOne {
			*number++
		}
	}
	count(&c.Hidden, note.Hidden)
	count(&c.InTrash, !note.Deleted.IsZero())
	count(&c.OldValues, note.next.hasOldValues)
	if missing := note.next.missingType; missing != "" && !slices.Contains(c.MissingTypes, missing) {
		c.MissingTypes = append(c.MissingTypes, missing)
		slices.Sort(c.MissingTypes)
	}
	change := ConvertedNotes{OldKind: note.Kind, Kind: note.next.Kind}
	if change.Kind != KindInbox {
		change.Type, _ = note.next.Properties.text(propertyType)
	}
	position, isThere := slices.BinarySearchFunc(c.Changes, change, func(a, b ConvertedNotes) int {
		return cmp.Or(strings.Compare(a.OldKind, b.OldKind), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Type, b.Type))
	})
	if !isThere {
		c.Changes = slices.Insert(c.Changes, position, change)
	}
	c.Changes[position].Notes++
}

// converter has the rules of the conversion. They depend only on the note and the schema, so two devices that both convert get the same.
type converter struct {
	schema Schema
	// names has the name that each type of typesOfOldKinds has now, unless the schema does not have it any more.
	names map[string]string
}

func (s *session) newConverter() (converter, error) {
	schema, err := s.loadSchema()
	if err != nil {
		return converter{}, err
	}
	rules := converter{schema, map[string]string{}}
	for _, target := range typesOfOldKinds {
		rules.names[target.typeName] = target.typeName
	}
	renamed, err := s.followRenames(slices.Collect(maps.Keys(rules.names)))
	for _, target := range typesOfOldKinds {
		if schema.typeProblem(target.typeName, target.kind) == "" {
			continue
		}
		if name := renamed[target.typeName]; schema.typeProblem(name, target.kind) == "" {
			rules.names[target.typeName] = name
		} else {
			delete(rules.names, target.typeName)
		}
	}
	return rules, err
}

// followRenames returns the last name of each of these types in the history of the schema. A rename is a revision in which one name goes and
// another one has the same definition.
func (s *session) followRenames(names []string) (last map[string]string, err error) {
	last = map[string]string{}
	for _, name := range names {
		last[name] = name
	}
	schemas := map[string]map[string]json.RawMessage{}
	return last, s.eachRow(func(row scanner) (goOn bool, err error) {
		var id, properties string
		var parentID sql.NullString
		if err := row.Scan(&id, &parentID, &properties); err != nil {
			return false, err
		}
		var entries map[string]json.RawMessage
		if err := json.Unmarshal([]byte(properties), &entries); err != nil {
			return false, err
		}
		schemas[id] = entries
		before := schemas[parentID.String]
		for name, current := range last {
			definition, wasThere := before[typeEntry+current]
			if _, isThere := entries[typeEntry+current]; isThere || !wasThere {
				continue
			}
			for _, entry := range slices.Sorted(maps.Keys(entries)) {
				newName, isType := strings.CutPrefix(entry, typeEntry)
				if _, isOld := before[entry]; isType && !isOld && bytes.Equal(entries[entry], definition) {
					last[name] = newName
					break
				}
			}
		}
		return true, nil
	}, `SELECT id, parent_id, properties FROM revisions WHERE note_id = ? ORDER BY sequence`, SchemaID)
}

// converted is a note after the conversion.
type converted struct {
	Content
	isChanged    bool
	hasOldValues bool
	missingType  string // The one that it would have, if the schema had it.
}

// convert leaves every note alone that has a kind of this version, except one of the kind note without a type. What it cannot keep in its place
// stays as old-kind, old-type or old-date.
func (c converter) convert(note Content, isTagged bool) (next converted, err error) {
	next.Content = note
	var values map[string]any
	if err := decodeAny(note.Properties.String(), &values); err != nil {
		return next, err
	}
	switch note.Kind {
	case KindSource, KindLiterature, KindEntity, KindInbox:
		return next, nil
	case KindNote:
		if !isBlank(values[propertyType]) { // Of this version, or the schema can get this type.
			return next, nil
		}
	}
	next.isChanged = true
	if note.Kind == kindFleeting || note.Kind == KindNote && isTagged {
		next.Kind = KindInbox
		return next, nil
	}
	target, isKnown := typesOfOldKinds[note.Kind]
	typeName, exists := c.names[target.typeName]
	if !exists {
		if isKnown {
			next.missingType = target.typeName
		}
		next.Kind = KindInbox
		next.Properties, err = note.Properties.WithOldKind(note.Kind)
		return next, err
	}
	next.Kind = target.kind
	if own, isText := values[propertyType].(string); !isText || c.schema.typeProblem(own, target.kind) != "" {
		if err := next.set(propertyType, typeName, values); err != nil {
			return next, err
		}
	}
	if own, isText := values[propertyDate].(string); note.Kind == kindJournal && !(isText && isDate(own)) {
		if date := dateInTitle(note.Title); date != "" { // Otherwise the owner has to say it.
			err = next.set(propertyDate, date, values)
		}
	}
	return next, err
}

// set gives a property another value and keeps the one that it had.
func (c *converted) set(property, text string, before map[string]any) (err error) {
	if !isBlank(before[property]) {
		c.hasOldValues = true
		var stored map[string]json.RawMessage
		if err := json.Unmarshal([]byte(c.Properties.String()), &stored); err != nil {
			return err
		}
		if c.Properties, err = c.Properties.withOld(property, stored[property]); err != nil {
			return err
		}
	}
	c.Properties, err = c.Properties.With(map[string]json.RawMessage{property: jsonText(text)}, nil)
	return err
}

var startsWithDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(\D|$)`)

// dateInTitle returns the day at the start of a title, or nothing.
func dateInTitle(title string) string {
	if !startsWithDate.MatchString(title) || !isDate(title[:len(time.DateOnly)]) {
		return ""
	}
	return title[:len(time.DateOnly)]
}
