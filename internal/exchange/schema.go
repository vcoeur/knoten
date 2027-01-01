package exchange

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
)

// Schema is the types and the properties of the notes. What was read can be sent back with changes: see Rules.
type Schema struct {
	Revision   string                    `json:"revision"`
	Today      *string                   `json:"today"` // The type of the note of the day. Nil if there is none.
	Kinds      []SchemaKind              `json:"kinds"`
	Properties map[string]SchemaProperty `json:"properties"`
}

// SchemaKind is a kind with its types. Only the types can be changed.
type SchemaKind struct {
	Kind     string       `json:"kind"`
	Notes    *int         `json:"notes"`    // Nil if they were not counted.
	Requires []string     `json:"requires"` // By every note of this kind, whatever its type.
	Suggests []string     `json:"suggests"`
	Types    []SchemaType `json:"types"`
}

// SchemaType is a type that the owner has defined.
type SchemaType struct {
	Type     string   `json:"type"`
	MeantFor string   `json:"meant_for"`
	Requires []string `json:"requires"`
	Suggests []string `json:"suggests"`
	Notes    *int     `json:"notes"` // Nil if they were not counted.
}

// SchemaProperty is what the values of a property look like.
type SchemaProperty struct {
	Form    string             `json:"form"`
	Several bool               `json:"several"`
	To      *SchemaDestination `json:"to"`    // Nil if its links may lead to any note, or if it holds no links.
	Fixed   bool               `json:"fixed"` // Knoten uses it itself, so it cannot be changed.
}

// SchemaDestination is where the links of a property may lead.
type SchemaDestination struct {
	Kind  string   `json:"kind"`
	Types []string `json:"types"` // Empty for every type of the kind.
}

var orderOfKinds = []string{notes.KindSource, notes.KindLiterature, notes.KindNote, notes.KindEntity, notes.KindInbox}

// NewSchema describes a schema. Without counts, as for an old one, it says nothing about how many notes there are.
func NewSchema(schema notes.Schema, revisionID string, counts *notes.NoteCounts) Schema {
	described := Schema{Revision: revisionID, Today: NilIfEmpty(schema.Today), Kinds: []SchemaKind{}, Properties: map[string]SchemaProperty{}}
	typesOf := map[string][]SchemaType{}
	for _, name := range slices.Sorted(maps.Keys(schema.Types)) {
		rule := schema.Types[name]
		one := SchemaType{Type: name, MeantFor: rule.MeantFor, Requires: orEmpty(rule.Requires), Suggests: orEmpty(rule.Suggests)}
		if counts != nil {
			one.Notes = new(counts.ByType[name])
		}
		typesOf[rule.Kind] = append(typesOf[rule.Kind], one)
	}
	// Another version of knoten can have more kinds. Left out here, their types would be removed by sending this back.
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(typesOf)), func(kind string) bool { return slices.Contains(orderOfKinds, kind) })
	for _, kind := range slices.Concat(orderOfKinds, others) {
		one := SchemaKind{Kind: kind, Requires: orEmpty(notes.RequiredOfKind(kind)), Suggests: orEmpty(schema.Suggested(kind, "")), Types: orEmpty(typesOf[kind])}
		if counts != nil {
			one.Notes = new(counts.ByKind[kind])
		}
		described.Kinds = append(described.Kinds, one)
	}
	for name, rule := range schema.Properties {
		described.Properties[name] = newSchemaProperty(rule, false)
	}
	for name, rule := range notes.FixedProperties() {
		described.Properties[name] = newSchemaProperty(rule, true)
	}
	return described
}

// NewCountedSchema describes the schema with the answer of CountBySchema. Agents can make counting too slow, and nobody can write notes
// without the schema, so then it comes without the numbers.
func NewCountedSchema(schema notes.Schema, revisionID string, counts notes.NoteCounts, err error) (Schema, error) {
	if errors.Is(err, notes.ErrTooSlow) {
		return NewSchema(schema, revisionID, nil), nil
	}
	return NewSchema(schema, revisionID, &counts), err
}

func newSchemaProperty(rule notes.PropertyRule, isFixed bool) SchemaProperty {
	described := SchemaProperty{Form: string(rule.Form), Several: rule.Several, Fixed: isFixed}
	if rule.To != nil {
		described.To = &SchemaDestination{rule.To.Kind, orEmpty(rule.To.Types)}
	}
	return described
}

func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

// Rules returns what can be saved, and what this form allows to write but a schema cannot hold. It ignores what only NewSchema tells: the
// revision, the numbers of notes, what a kind requires, and the fixed properties as long as they are unchanged.
func (s Schema) Rules() (schema notes.Schema, problems []notes.BrokenRule) {
	schema = notes.Schema{Properties: map[string]notes.PropertyRule{}, Types: map[string]notes.TypeRule{}}
	if s.Today != nil {
		schema.Today = *s.Today
	}
	for _, kind := range s.Kinds {
		for _, one := range kind.Types {
			if _, isTwice := schema.Types[one.Type]; isTwice {
				problems = append(problems, notes.BrokenRule{Property: "type " + one.Type, Reason: notes.ReasonRepeated, Value: notes.Shorten(one.Type)})
			}
			schema.Types[one.Type] = notes.TypeRule{Kind: kind.Kind, MeantFor: one.MeantFor, Requires: one.Requires, Suggests: one.Suggests}
		}
	}
	fixed := notes.FixedProperties()
	for name, property := range s.Properties {
		rule := property.rule()
		if unchanged, isFixed := fixed[name]; !isFixed || !reflect.DeepEqual(rule, unchanged) {
			schema.Properties[name] = rule
		}
	}
	return schema, problems
}

func (p SchemaProperty) rule() notes.PropertyRule {
	rule := notes.PropertyRule{Form: notes.Form(p.Form), Several: p.Several}
	if p.To != nil {
		rule.To = &notes.Destination{Kind: p.To.Kind}
		if len(p.To.Types) > 0 {
			rule.To.Types = p.To.Types
		}
	}
	return rule
}

// SchemaRevision is the schema as it was, or the version of it that a conflict note keeps.
type SchemaRevision struct {
	RevisionSummary
	Schema Schema `json:"schema"`
}

// NewSchemaRevision describes the schema as it was.
func NewSchemaRevision(revision notes.Revision, schema notes.Schema) SchemaRevision {
	return SchemaRevision{NewRevisionSummary(revision.RevisionSummary), NewSchema(schema, revision.ID, nil)}
}

// SavedSchema answers a change of the schema.
type SavedSchema struct {
	Revision string `json:"revision"`
	Changed  bool   `json:"changed"` // False if the schema was already like that, so nothing was saved.
}

// RenamedInSchema answers a new name for a type or a property.
type RenamedInSchema struct {
	SavedSchema
	Notes int `json:"notes"` // How many have changed.
}

// Misfit is a note that does not fit the schema.
type Misfit struct {
	Summary
	Problems     []BrokenRule `json:"problems"` // The first ones.
	MoreProblems int          `json:"more_problems"`
}

// NewMisfit describes a note that does not fit the schema.
func NewMisfit(misfit notes.Misfit) Misfit {
	return Misfit{NewSummary(misfit.Summary), BrokenRules(misfit.Problems), misfit.MoreProblems}
}

// SchemaCheck tells what a change of the schema would do. The list is of the notes that would get a problem.
type SchemaCheck struct {
	Problems     []BrokenRule `json:"problems"` // The first ones of the schema itself. With one of them, it cannot be saved.
	MoreProblems int          `json:"more_problems"`
	List[Misfit]
}

// MostProblems is how many problems of a schema an answer lists, as many as an error of internal/notes.
const MostProblems = 100

// NewSchemaCheck describes what a change of the schema would do. It has these problems of the schema itself, and more that are only counted.
func NewSchemaCheck(problems []notes.BrokenRule, more int, misfits notes.PageOf[notes.Misfit]) SchemaCheck {
	listed := []notes.BrokenRule{}
	for _, problem := range problems[:min(MostProblems, len(problems))] {
		listed = append(listed, problem.Brief())
	}
	return SchemaCheck{BrokenRules(listed), len(problems) - len(listed) + more, PageOf(misfits, NewMisfit)}
}

// PropertyFilter reads NAME=VALUE, as the command line and the API take it.
func PropertyFilter(given string) (notes.PropertyFilter, error) {
	name, value, _ := strings.Cut(given, "=")
	if name == "" || strings.TrimSpace(value) == "" {
		return notes.PropertyFilter{}, fmt.Errorf("a property to look for is written as NAME=VALUE, not as %q", notes.Shorten(given))
	}
	return notes.PropertyFilter{Name: name, Value: value}, nil
}
