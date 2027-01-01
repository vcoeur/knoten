package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SchemaID is the note that holds the schema in its properties. It is in every database from the start, with the same first revision:
// see the migrations in internal/store. So two devices that change it before their first sync have a common start to merge from.
const SchemaID = "00000000-0000-4000-8000-736368656d61"

// startSchemaRevision is the first revision of the schema. As long as it is the current one, the owner has changed nothing.
const startSchemaRevision = "KNOTENSCHEMAFIRSTREVISION2"

// kindSchema is the kind of the note with the schema. A conflict note of it has this kind too, and no other note can get it.
const kindSchema = "schema"

// Form is what a property can hold.
type Form string

const (
	// FormText is any text.
	FormText Form = "text"
	// FormNumber is a JSON number.
	FormNumber Form = "number"
	// FormDate is a text such as 2023, 2023-05 or 2023-05-14.
	FormDate Form = "date"
	// FormURL is a web address.
	FormURL Form = "url"
	// FormLink is one [[link]] to a note, and nothing else.
	FormLink Form = "link"
	// FormFile is attachment: and the hash of a file, and nothing else.
	FormFile Form = "file"
)

var forms = []Form{FormText, FormNumber, FormDate, FormURL, FormLink, FormFile}

// Destination is where the links of a property may lead.
type Destination struct {
	Kind string `json:"kind"`
	// Types are types of that kind. Empty means all of them.
	Types []string `json:"types,omitempty"`
}

// PropertyRule is what the values of a property look like, in every note.
type PropertyRule struct {
	Form Form `json:"form"`
	// Several allows a list of values besides a single one.
	Several bool `json:"several,omitempty"`
	// To is only for links. Nil means that they may lead to any note.
	To *Destination `json:"to,omitempty"`
}

// TypeRule is what a note of one type has.
type TypeRule struct {
	Kind     string   `json:"kind"`
	MeantFor string   `json:"meant_for,omitempty"`
	Requires []string `json:"requires,omitempty"`
	// Suggests names properties that are only offered, never enforced.
	Suggests []string `json:"suggests,omitempty"`
}

// Schema is what the owner has defined: the types of each kind, and the properties. The properties that knoten uses itself are not in
// it: see FixedProperties.
//
// Changes that two devices made can name a type or a property that is gone. Nothing may fail because of that.
type Schema struct {
	Properties map[string]PropertyRule
	Types      map[string]TypeRule
	// Today is the type of the note that Notebook.Today makes. It is empty if that type was removed.
	Today string
}

const (
	propertyType   = "type"
	propertySource = "source"
	propertyDate   = "date"
	propertyFiles  = "files"
)

// propertyKind stands for the kind of a note in a BrokenRule. No entry of a schema has this name.
const propertyKind = "kind"

// FixedProperties are the properties that knoten uses itself, with their rules. No schema can change them.
func FixedProperties() map[string]PropertyRule {
	return map[string]PropertyRule{
		propertyType:   {Form: FormText},
		propertySource: {Form: FormLink, To: &Destination{Kind: KindSource}},
		propertyDate:   {Form: FormDate},
		propertyFiles:  {Form: FormFile, Several: true},
	}
}

var fixedProperties = FixedProperties()

// Property returns the rule for the values of a property, also of one that knoten uses itself, or false.
func (s Schema) Property(name string) (rule PropertyRule, isKnown bool) {
	if rule, isFixed := fixedProperties[name]; isFixed {
		return rule, true
	}
	rule, isKnown = s.Properties[name]
	return rule, isKnown
}

// Suggested returns the properties to offer for a note of this kind and type, without those that it requires.
func (s Schema) Suggested(kind, typeName string) []string {
	if kind != KindLiterature {
		return s.Types[typeName].Suggests
	}
	const place = "location" // Of what the note says, in its source.
	suggested := s.Types[typeName].Suggests
	if _, isDefined := s.Properties[place]; isDefined && !slices.Contains(suggested, place) {
		suggested = append([]string{place}, suggested...)
	}
	return suggested
}

// RequiredOfKind returns the properties that every note of this kind has, whatever its type requires.
func RequiredOfKind(kind string) []string {
	switch kind {
	case KindSource, KindNote, KindEntity:
		return []string{propertyType}
	case KindLiterature:
		return []string{propertySource}
	}
	return nil
}

// Each type and each property is one property of the note, so that a merge can join changes to different ones.
const (
	propertyEntry = "property "
	typeEntry     = "type "
	todayEntry    = "today"
)

// readSchema leaves out what it does not understand, which a later version of knoten can have added.
func readSchema(stored Properties) Schema {
	schema := Schema{Properties: map[string]PropertyRule{}, Types: map[string]TypeRule{}}
	var entries map[string]json.RawMessage
	if json.Unmarshal([]byte(stored.String()), &entries) != nil {
		return schema // It is damaged, which Check finds by the hash of the revision.
	}
	for name, entry := range entries {
		if property, isProperty := strings.CutPrefix(name, propertyEntry); isProperty {
			var rule PropertyRule
			if _, isFixed := fixedProperties[property]; !isFixed && json.Unmarshal(entry, &rule) == nil && rule.Form != "" {
				schema.Properties[property] = rule
			}
		} else if typeName, isType := strings.CutPrefix(name, typeEntry); isType {
			var rule TypeRule
			if json.Unmarshal(entry, &rule) == nil && rule.Kind != "" {
				schema.Types[typeName] = rule
			}
		}
	}
	if json.Unmarshal(entries[todayEntry], &schema.Today) != nil {
		schema.Today = ""
	}
	return schema
}

func (s Schema) entries() (map[string]json.RawMessage, error) {
	entries := map[string]json.RawMessage{}
	add := func(name string, value any) error {
		text, err := json.Marshal(value)
		entries[name] = text
		return err
	}
	for name, rule := range s.Properties {
		if err := add(propertyEntry+name, rule); err != nil {
			return nil, err
		}
	}
	for name, rule := range s.Types {
		if err := add(typeEntry+name, rule); err != nil {
			return nil, err
		}
	}
	if s.Today != "" {
		return entries, add(todayEntry, s.Today)
	}
	return entries, nil
}

// store writes what differs between two schemas and keeps the rest as it is, also what this version does not understand.
func (s Schema) store(before Properties) (Properties, error) {
	old, err := readSchema(before).entries()
	if err != nil {
		return Properties{}, err
	}
	changed, err := s.entries()
	if err != nil {
		return Properties{}, err
	}
	entries, err := replaceKnown(json.RawMessage(before.String()), old, changed)
	if err != nil {
		return Properties{}, err
	}
	return ParseProperties(entries)
}

// replaceKnown changes in a stored object only what differs between two forms of it that this version writes. So the fields of a later
// version stay, also in the objects inside.
func replaceKnown(stored json.RawMessage, old, changed map[string]json.RawMessage) (json.RawMessage, error) {
	var kept map[string]json.RawMessage
	if err := json.Unmarshal(stored, &kept); err != nil {
		return nil, err
	}
	for name := range old {
		if _, isKept := changed[name]; !isKept {
			delete(kept, name)
		}
	}
	for name, value := range changed {
		if bytes.Equal(value, old[name]) {
			continue
		}
		var oldFields, changedFields map[string]json.RawMessage
		if json.Unmarshal(old[name], &oldFields) == nil && json.Unmarshal(value, &changedFields) == nil {
			var err error
			if value, err = replaceKnown(kept[name], oldFields, changedFields); err != nil {
				return nil, err
			}
		}
		kept[name] = value
	}
	return json.Marshal(kept)
}

// removeToday forgets the type of the note of the day if this change removes that type.
func (s Schema) removeToday(before Schema) Schema {
	if _, exists := s.Types[s.Today]; !exists && s.Today == before.Today {
		s.Today = ""
	}
	return s
}

// similarNames returns a function that tells whether another one of these names differs only in case, accents or Unicode form.
func similarNames(names []string) func(name string) bool {
	key := func(name string) string { return titleKey(fold(name)) } // A title keeps its accents, and a name of the schema must not depend on them.
	count := map[string]int{}
	for _, name := range names {
		count[key(name)]++
	}
	return func(name string) bool { return count[key(name)] > 1 }
}

// isSimilar is similarNames for the properties, with those that knoten uses itself, or for the types.
func (s Schema) isSimilar(entry string) func(name string) bool {
	if entry == typeEntry {
		return similarNames(slices.Collect(maps.Keys(s.Types)))
	}
	return similarNames(slices.AppendSeq(slices.Collect(maps.Keys(s.Properties)), maps.Keys(fixedProperties)))
}

// problems reports what is wrong with a schema by itself. The property of each is the entry that has it. An entry can have very many, so
// its name is made once for all of them.
func (s Schema) problems(report func(BrokenRule)) {
	isSimilarProperty, isSimilarType := s.isSimilar(propertyEntry), s.isSimilar(typeEntry)
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		entry, rule := propertyEntry+name, s.Properties[name]
		add := func(reason, value string) { report(newBrokenRule(entry, reason, value)) }
		if _, isFixed := fixedProperties[name]; isFixed {
			add(ReasonReserved, name)
		} else if isSimilarProperty(name) { // To each of them, so that removing any one adds no problem.
			add(ReasonSimilarName, name)
		}
		if !isEntryName(name) {
			add(ReasonBadName, name)
		}
		if !slices.Contains(forms, rule.Form) {
			add(ReasonUnknownForm, string(rule.Form))
		}
		if rule.To == nil {
			continue
		}
		if rule.Form != FormLink {
			add(ReasonNotForLinks, string(rule.Form))
		}
		if !isKindWithRules(rule.To.Kind) {
			add(ReasonUnknownKind, rule.To.Kind)
		}
		for _, typeName := range rule.To.Types {
			if reason := s.typeProblem(typeName, rule.To.Kind); reason != "" {
				add(reason, typeName)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Types)) {
		entry, rule := typeEntry+name, s.Types[name]
		add := func(reason, value string) { report(newBrokenRule(entry, reason, value)) }
		if isSimilarType(name) {
			add(ReasonSimilarName, name)
		}
		if !isEntryName(name) {
			add(ReasonBadName, name)
		}
		if !isKindWithRules(rule.Kind) {
			add(ReasonUnknownKind, rule.Kind)
		}
		if !utf8.ValidString(rule.MeantFor) {
			add(ReasonNotText, rule.MeantFor)
		}
		seen := map[string]bool{}
		for _, property := range slices.Concat(rule.Requires, rule.Suggests) {
			switch _, isKnown := s.Property(property); {
			case property == propertyType:
				add(ReasonReserved, property)
			case !isKnown:
				add(ReasonUnknownProperty, property)
			case seen[property]:
				add(ReasonRepeated, property)
			}
			seen[property] = true
		}
	}
	if s.Today != "" {
		if reason := s.typeProblem(s.Today, KindNote); reason != "" {
			report(newBrokenRule(todayEntry, reason, s.Today))
		}
	}
}

func (s Schema) typeProblem(typeName, kind string) (reason string) {
	switch rule, exists := s.Types[typeName]; {
	case !exists:
		return ReasonUnknownType
	case rule.Kind != kind:
		return ReasonTypeOfOtherKind
	}
	return ""
}

// isEntryName tells whether a type or a property can have this name.
func isEntryName(name string) bool {
	return name != "" && len(name) <= MaxNameSize && utf8.ValidString(name) && name == strings.TrimSpace(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// loadSchemaNote returns the note with the schema. No other call shows it: see sees.
func (s *session) loadSchemaNote() (Note, error) {
	note, _, err := s.loadAny(SchemaID)
	return note, err
}

func (s *session) loadSchema() (Schema, error) {
	note, err := s.loadSchemaNote()
	return readSchema(note.Properties), err
}

// Schema returns the types and properties that the owner has defined, and the revision that a change has to start from.
func (n *Notebook) Schema(ctx context.Context, viewer Viewer) (schema Schema, revisionID string, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		note, err := s.loadSchemaNote()
		schema, revisionID = readSchema(note.Properties), note.RevisionID
		return err
	})
	return schema, revisionID, err
}

// SchemaRevisions is Revisions for the schema. Only the owner may use it.
func (n *Notebook) SchemaRevisions(ctx context.Context, viewer Viewer, page Page) (list RevisionList, err error) {
	if err := viewer.require(owner); err != nil {
		return list, err
	}
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		list, err = s.history(SchemaID, page)
		return err
	})
	return list, err
}

// SchemaRevision returns the schema as it was at a revision, also at one of a conflict note that keeps a version of the schema. Only the
// owner may use it.
func (n *Notebook) SchemaRevision(ctx context.Context, viewer Viewer, revisionID string) (found Revision, schema Schema, err error) {
	if err := viewer.require(owner); err != nil {
		return found, schema, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		stored, err := s.loadAnyRevision(revisionID)
		if err != nil {
			return err
		}
		if stored.Kind != kindSchema {
			return fmt.Errorf("revision %s of the schema: %w", Shorten(revisionID), ErrNotFound)
		}
		schema = readSchema(stored.Properties)
		found, err = s.describeRevision(stored)
		return err
	})
	return found, schema, err
}

// CheckSchema returns why SaveSchema would refuse a schema, or nothing: the first problems, as an error would have them, and how many more
// there are. It saves nothing. An agent learns only of the notes that it can see, so SaveSchema can refuse what this accepts for an agent.
// It can return ErrTooSlow.
func (n *Notebook) CheckSchema(ctx context.Context, viewer Viewer, schema Schema) (problems []BrokenRule, more int, err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		current, err := s.loadSchema()
		if err != nil {
			return err
		}
		found, err := s.schemaProblems(current, schema.removeToday(current))
		problems, more = found.first, found.more
		return err
	})
	return problems, more, err
}

// SaveSchema replaces the schema and returns its new revision. startedFrom is the revision that Schema gave. If there is another one by
// now, the error is a *ConflictError. A schema that is wrong is refused with a *BrokenRulesError, and so is one that lacks a type which
// a note has. What was wrong before stops nothing. No note changes, so some of them can break a new rule. Only the owner may do it.
func (n *Notebook) SaveSchema(ctx context.Context, viewer Viewer, startedFrom string, schema Schema) (revisionID string, err error) {
	err = n.write(ctx, viewer, owner, func(s *session) error {
		revisionID, err = s.saveSchema(startedFrom, schema)
		return err
	})
	return revisionID, err
}

func (s *session) saveSchema(startedFrom string, schema Schema) (revisionID string, err error) {
	current, err := s.loadSchemaNote()
	if err != nil {
		return "", err
	}
	if startedFrom != current.RevisionID {
		return "", &ConflictError{current}
	}
	before := readSchema(current.Properties)
	schema = schema.removeToday(before)
	err = s.checkBriefly(func() error {
		found, err := s.schemaProblems(before, schema)
		if err != nil {
			return err
		}
		return refuseBroken(found.first)
	})
	if err != nil {
		return "", err
	}
	next := current.state()
	if next.Properties, err = schema.store(current.Properties); err != nil {
		return "", err
	}
	if next, err = next.after(current); err != nil || next.equal(current.state()) {
		return current.RevisionID, err
	}
	saved, err := s.replace(current, next, nil)
	return saved.RevisionID, err
}

// schemaProblems returns what a change of the schema makes wrong. A type cannot leave its kind while a note of that kind has it.
func (s *session) schemaProblems(before, after Schema) (found problemList, err error) {
	had := map[problemIdentity]bool{}
	before.problems(func(problem BrokenRule) { had[problem.identity()] = true })
	after.problems(func(problem BrokenRule) {
		if !had[problem.identity()] {
			found.add(problem)
		}
	})
	for _, name := range slices.Sorted(maps.Keys(before.Types)) {
		kind := before.Types[name].Kind
		if after.Types[name].Kind == kind {
			continue
		}
		var isUsed bool
		err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM notes n WHERE n.deleted_at IS NULL AND n.kind = ? AND `+s.viewer.sees("n")+`
			AND `+typeOf("n")+` = ?)`, kind, name).Scan(&isUsed)
		if err != nil {
			return problemList{}, err
		}
		if isUsed {
			found.add(newBrokenRule(typeEntry+name, ReasonInUse, name))
		}
	}
	return found, nil
}

// typeOf returns the SQL expression for the type of a note under this alias. It is NULL if the note has none.
func typeOf(alias string) string {
	return `CASE WHEN json_valid(` + alias + `.properties) AND json_type(` + alias + `.properties, '$.` + propertyType + `') = 'text'
		THEN ` + alias + `.properties ->> '$.` + propertyType + `' END`
}

// ErrNoTodayType means that the owner has removed the type of the note of the day, and named no other one.
var ErrNoTodayType = errors.New("the schema has no type for the note of the day")

// Today returns the note of a day, whose title is its date, or makes one with the type that the schema has for it. An agent is not told
// of a hidden note with this title: it gets one of its own, as with Create.
func (n *Notebook) Today(ctx context.Context, viewer Viewer, day time.Time) (note Note, isNew bool, err error) {
	date := day.Format(time.DateOnly)
	err = n.write(ctx, viewer, agentAppending, func(s *session) error {
		note, err = s.findByTitle(date)
		if isNew = errors.Is(err, ErrNotFound); !isNew {
			return err
		}
		schema, err := s.loadSchema()
		if err != nil {
			return err
		}
		rule, exists := schema.Types[schema.Today]
		if !exists {
			return ErrNoTodayType
		}
		properties, err := Properties{}.With(map[string]json.RawMessage{
			propertyType: jsonText(schema.Today), propertyDate: jsonText(date)}, nil)
		if err != nil {
			return err
		}
		content, err := Content{Title: date, Kind: rule.Kind, Properties: properties}.clean()
		if err != nil {
			return err
		}
		note, err = s.createNow(newNoteID(s.now), content, false)
		return err
	})
	return note, isNew && err == nil, err
}

func jsonText(text string) json.RawMessage {
	encoded, err := json.Marshal(text)
	if err != nil { // No text can cause this.
		panic(fmt.Sprintf("encode a text: %v", err))
	}
	return encoded
}
