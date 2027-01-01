package notes

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Reasons of a BrokenRule. They are codes for programs.
const (
	ReasonUnknownKind     = "unknown_kind"
	ReasonMissing         = "missing"
	ReasonUnknownType     = "unknown_type"
	ReasonTypeOfOtherKind = "type_of_other_kind"
	ReasonSeveralValues   = "several_values"
	ReasonNotText         = "not_a_text"
	ReasonNotNumber       = "not_a_number"
	ReasonNotDate         = "not_a_date"
	ReasonNotURL          = "not_a_url"
	ReasonNotLink         = "not_a_link"
	ReasonNotFile         = "not_a_file"
	ReasonSourceNotFound  = "source_not_found"
	ReasonWrongKind       = "wrong_kind"
	ReasonWrongType       = "wrong_type"
	// ReasonHasLiterature refuses to delete a source, or to give it another kind.
	ReasonHasLiterature = "has_literature"

	// The others are only about a schema.
	ReasonBadName         = "bad_name"
	ReasonReserved        = "reserved"
	ReasonUnknownForm     = "unknown_form"
	ReasonNotForLinks     = "destination_without_links"
	ReasonUnknownProperty = "unknown_property"
	ReasonRepeated        = "repeated"
	ReasonInUse           = "in_use"
	ReasonSimilarName     = "similar_name"
	// ReasonHasBoth refuses a new name for a property that a note has already, besides the one to rename.
	ReasonHasBoth = "has_both"
)

// reasonTexts say what each reason means, after the name of the property.
var reasonTexts = map[string]string{
	ReasonUnknownKind:     "this kind does not exist: use source, literature, note, entity or inbox",
	ReasonMissing:         "it is required and missing",
	ReasonUnknownType:     "the schema has no such type",
	ReasonTypeOfOtherKind: "this type belongs to another kind",
	ReasonSeveralValues:   "it takes one value, not a list",
	ReasonNotText:         "this is not a text",
	ReasonNotNumber:       "this is not a number",
	ReasonNotDate:         "this is not a date: write one such as 2023, 2023-05 or 2023-05-14",
	ReasonNotURL:          "this is not a web address that starts with http:// or https://",
	ReasonNotLink:         "this is not a link: write [[Title]] and nothing else",
	ReasonNotFile:         "this is not a file: write attachment: and its hash",
	ReasonSourceNotFound:  "no note has this title: a literature note needs a source that exists",
	ReasonHasLiterature:   "a literature note has this source, so it must stay a source and cannot be deleted",
	ReasonBadName:         "a name is one line of text without spaces around it",
	ReasonReserved:        "knoten uses this property itself",
	ReasonUnknownForm:     "there is no such form: use text, number, date, url, link or file",
	ReasonNotForLinks:     "only links have a destination",
	ReasonUnknownProperty: "the schema has no such property",
	ReasonRepeated:        "it is named twice",
	ReasonInUse:           "notes have this type",
	ReasonSimilarName:     "another one has the same name, apart from capitals and accents",
	ReasonHasBoth:         "this note has a property with each of the two names, and one value would be lost",
}

// BrokenRule is one thing in a note, or in a schema, that the rules do not allow.
type BrokenRule struct {
	// Property is the name of a property, or "kind". In a schema, it is "type " or "property " and a name, or "today".
	Property string
	// Reason is one of the constants above.
	Reason string
	// Value is what is wrong, as written, or empty. A long one is cut.
	Value string

	// wholeHash is of Value before it was cut, to compare two problems. One note can have hundreds of thousands of them.
	wholeHash uint64
	isText    bool // Whether the value is a text in the note.
	// found is the note that a link leads to, which the viewer can see, and needed is where the link may lead. Both are only for
	// ReasonWrongKind and ReasonWrongType.
	found  *linkedNote
	needed *Destination
}

var wholeSeed = maphash.MakeSeed()

func newBrokenRule(property, reason, value string) BrokenRule {
	return BrokenRule{Property: property, Reason: reason, Value: Shorten(value), wholeHash: maphash.String(wholeSeed, value)}
}

func (r BrokenRule) String() string {
	if r.Value == "" {
		return fmt.Sprintf("%s: %s", Shorten(r.Property), r.explanation())
	}
	return fmt.Sprintf("%s, %q: %s", Shorten(r.Property), r.Value, r.explanation())
}

func (r BrokenRule) explanation() string {
	switch {
	case r.Reason == ReasonNotDate && !r.isText:
		return `a date must be a text, and this value is not: in a file, write it in quotes, such as "2023"`
	case r.Reason == ReasonWrongKind:
		return fmt.Sprintf("it leads to a note of the kind %q, and the schema allows only %s", Shorten(r.found.kind), r.needed.describe())
	case r.Reason == ReasonWrongType && r.found.typeName == "":
		return "it leads to a note without a type, and the schema allows only " + r.needed.describe()
	case r.Reason == ReasonWrongType:
		return fmt.Sprintf("it leads to a note of the type %q, and the schema allows only %s", Shorten(r.found.typeName), r.needed.describe())
	}
	return cmp.Or(reasonTexts[r.Reason], r.Reason)
}

func (d Destination) describe() string {
	if len(d.Types) == 0 {
		return fmt.Sprintf("the kind %q", d.Kind)
	}
	return fmt.Sprintf("the kind %q with the type %s", d.Kind, Shorten(`"`+strings.Join(d.Types, `" or "`)+`"`))
}

// ErrBreaksRules means that a note does not fit the schema, or that a schema is wrong. The error is a *BrokenRulesError.
var ErrBreaksRules = errors.New("the rules for notes do not allow this")

// BrokenRulesError refuses a change and lists what it would make wrong. It matches ErrBreaksRules.
type BrokenRulesError struct {
	Problems []BrokenRule // The first ones, see mostRefused.
}

// mostRefused is how many problems an error lists: a note has room for very many wrong values.
const mostRefused = 100

// refuseBroken returns nil if there is no problem.
func refuseBroken(problems []BrokenRule) error {
	if len(problems) == 0 {
		return nil
	}
	return &BrokenRulesError{problems[:min(mostRefused, len(problems))]}
}

func (e *BrokenRulesError) Error() string {
	const shown = 10
	var text strings.Builder
	text.WriteString(ErrBreaksRules.Error())
	for position, problem := range e.Problems[:min(shown, len(e.Problems))] {
		text.WriteString([]string{": ", "; "}[min(position, 1)] + problem.String())
	}
	if more := len(e.Problems) - shown; more > 0 {
		fmt.Fprintf(&text, "; and %d more", more)
	}
	return text.String()
}

// Unwrap makes errors.Is(err, ErrBreaksRules) true.
func (e *BrokenRulesError) Unwrap() error { return ErrBreaksRules }

// addedProblems returns what is wrong after a change and was not before.
func addedProblems(before, after []BrokenRule) (added []BrokenRule) {
	type identity struct {
		property, reason string
		wholeHash        uint64
	}
	identify := func(problem BrokenRule) identity {
		return identity{problem.Property, problem.Reason, problem.wholeHash}
	}
	had := map[identity]bool{}
	for _, problem := range before {
		had[identify(problem)] = true
	}
	for _, problem := range after {
		if !had[identify(problem)] {
			added = append(added, problem)
		}
	}
	return added
}

func isKindWithRules(kind string) bool {
	return kind == KindSource || kind == KindLiterature || kind == KindNote || kind == KindEntity
}

// linkedNote is what the rules need to know of a note that a link leads to.
type linkedNote struct {
	id, kind, typeName string
	byAlias            bool // The link names an alias of the note, and no other note has it as its title.
}

// linkFinder returns the note that a link with this key leads to, or false.
type linkFinder func(key string) (found linkedNote, exists bool, err error)

// linkFinder returns the one for the notes that the viewer can see. It remembers each note that it has read: one with long properties
// takes long to read, and can have thousands of aliases.
func (s *session) linkFinder() linkFinder {
	type target struct {
		linkedNote
		titleKey string
	}
	known := map[int64]target{}
	var resolve, read *sql.Stmt // Prepared once, because a note can have very many links. They end with the transaction.
	return func(key string) (found linkedNote, exists bool, err error) {
		if resolve == nil {
			if resolve, err = s.transaction.PrepareContext(s.ctx, `SELECT `+s.viewer.resolved("?1")); err != nil {
				return linkedNote{}, false, err
			}
			if read, err = s.transaction.PrepareContext(s.ctx, `SELECT n.id, n.kind, `+typeOf("n")+`, n.title_key FROM notes n WHERE n.number = ?`); err != nil {
				return linkedNote{}, false, err
			}
		}
		var number sql.NullInt64
		if err = resolve.QueryRowContext(s.ctx, key).Scan(&number); err != nil || !number.Valid {
			return linkedNote{}, false, err
		}
		note, isKnown := known[number.Int64]
		if !isKnown {
			var typeName sql.NullString
			if err = read.QueryRowContext(s.ctx, number.Int64).Scan(&note.id, &note.kind, &typeName, &note.titleKey); err != nil {
				return linkedNote{}, false, err
			}
			note.typeName = Shorten(typeName.String) // No type has such a long name, and many of these are remembered.
			if len(known) == mostRemembered {
				clear(known)
			}
			known[number.Int64] = note
		}
		found = note.linkedNote
		found.byAlias = note.titleKey != key
		return found, true, nil
	}
}

// judge finds what is wrong with notes. One judge can be asked about many notes, and the schema need not be saved.
//
// Only what a person or an agent saves is judged. Sync takes every note, or two devices would stay different for good.
type judge struct {
	schema Schema
	find   linkFinder
}

// mostRemembered is how many links a judge remembers, and how many notes a linkFinder. Agents choose how many there are.
const mostRemembered = 10_000

// newJudge remembers where each link leads, because many notes link to the same ones.
func newJudge(schema Schema, find linkFinder) judge {
	type answer struct {
		found  linkedNote
		exists bool
	}
	known := map[string]answer{}
	return judge{schema, func(key string) (linkedNote, bool, error) {
		if before, isKnown := known[key]; isKnown {
			return before.found, before.exists, nil
		}
		found, exists, err := find(key)
		if err == nil {
			if len(known) == mostRemembered {
				clear(known)
			}
			known[key] = answer{found, exists}
		}
		return found, exists, err
	}}
}

// problems returns what is wrong with a note, in the order of its properties. An error means that this could not be found out.
//
// The inbox has no rules. A note of an unknown kind, such as one from before version 2, is only held to the forms of its properties.
func (j judge) problems(ctx context.Context, content Content) (problems []BrokenRule, err error) {
	if content.Kind == KindInbox {
		return nil, nil
	}
	var values map[string]any
	if err := decodeAny(content.Properties.String(), &values); err != nil {
		return nil, fmt.Errorf("read the properties: %w", err)
	}
	if !isKindWithRules(content.Kind) {
		problems = append(problems, newBrokenRule("kind", ReasonUnknownKind, content.Kind))
	} else {
		problems = append(problems, j.typeProblems(content.Kind, values)...)
	}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		rule, isKnown := j.schema.Property(name)
		if !isKnown || !slices.Contains(forms, rule.Form) || isBlank(values[name]) { // A later version can have more forms.
			continue
		}
		list, isList := values[name].([]any)
		if isList && !rule.Several {
			problems = append(problems, newBrokenRule(name, ReasonSeveralValues, ""))
			continue
		}
		if !isList {
			list = []any{values[name]}
		}
		mustExist := name == propertySource && content.Kind == KindLiterature
		for _, value := range list {
			if err := ctx.Err(); err != nil { // Most values need no query, which would notice the end of the time.
				return nil, err
			}
			if isBlank(value) {
				continue
			}
			reason, found, err := j.valueProblem(rule, value, mustExist)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				problem := newBrokenRule(name, reason, writtenValue(value))
				_, problem.isText = value.(string)
				if reason == ReasonWrongKind || reason == ReasonWrongType {
					target := found // Only these are kept in memory.
					problem.found, problem.needed = &target, rule.To
				}
				problems = append(problems, problem)
			}
		}
	}
	return problems, nil
}

func (j judge) typeProblems(kind string, values map[string]any) (problems []BrokenRule) {
	required := []string{}
	typeName, isText := values[propertyType].(string)
	switch {
	case isBlank(values[propertyType]):
		if kind != KindLiterature {
			required = append(required, propertyType)
		}
	case isText: // Any other value breaks the form of the property.
		if reason := j.schema.typeProblem(typeName, kind); reason != "" {
			problems = append(problems, newBrokenRule(propertyType, reason, typeName))
		} else {
			required = append(required, j.schema.Types[typeName].Requires...)
		}
	}
	if kind == KindLiterature && !slices.Contains(required, propertySource) {
		required = append(required, propertySource)
	}
	for _, name := range required {
		if isBlank(values[name]) {
			problems = append(problems, newBrokenRule(name, ReasonMissing, ""))
		}
	}
	return problems
}

// isBlank tells whether a value counts as none: an empty field of a page or of a Markdown file says nothing.
func isBlank(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(value) == ""
	case []any:
		return !slices.ContainsFunc(value, func(element any) bool { return !isBlank(element) })
	}
	return false
}

func writtenValue(value any) string {
	if text, isText := value.(string); isText {
		return text
	}
	var written bytes.Buffer
	encoder := json.NewEncoder(&written)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return ""
	}
	return strings.TrimSpace(written.String())
}

var filePattern = regexp.MustCompile(`^attachment:[0-9a-f]{64}$`)

func (j judge) valueProblem(rule PropertyRule, value any, mustExist bool) (reason string, found linkedNote, err error) {
	text, isText := value.(string)
	switch rule.Form {
	case FormText:
		if !isText {
			reason = ReasonNotText
		}
	case FormNumber:
		if _, isNumber := value.(json.Number); !isNumber {
			reason = ReasonNotNumber
		}
	case FormDate:
		if !isText || !isDate(text) {
			reason = ReasonNotDate
		}
	case FormURL:
		if address, err := url.Parse(text); !isText || !LooksLikeWebAddress(text) || err != nil || address.Host == "" {
			reason = ReasonNotURL
		}
	case FormFile:
		if !isText || !filePattern.MatchString(text) {
			reason = ReasonNotFile
		}
	case FormLink:
		if key, isLink := keyOfLink(text); isText && isLink {
			return j.linkProblem(rule.To, key, mustExist)
		}
		reason = ReasonNotLink
	}
	return reason, found, nil
}

// linkProblem looks a link up only if it matters where it leads.
func (j judge) linkProblem(to *Destination, key string, mustExist bool) (reason string, found linkedNote, err error) {
	if to == nil {
		return "", linkedNote{}, nil
	}
	found, exists, err := j.find(key)
	switch {
	case err != nil:
	case !exists && mustExist:
		reason = ReasonSourceNotFound
	case !exists:
	case found.kind != to.Kind:
		reason = ReasonWrongKind
	case len(to.Types) > 0 && !slices.Contains(to.Types, found.typeName):
		reason = ReasonWrongType
	}
	return reason, found, err
}

func isDate(text string) bool {
	for _, layout := range []string{"2006", "2006-01", time.DateOnly} {
		if _, err := time.Parse(layout, text); err == nil && len(text) == len(layout) {
			return true
		}
	}
	return false
}

// keyOfLink returns the key of the title in a text that is one [[link]] and nothing else.
func keyOfLink(text string) (key string, isLink bool) {
	text = strings.TrimSpace(text)
	link, length := readNoteLink([]byte(text))
	if length == 0 || length != len(text) || link.target == "" || !fitsIndex(link.target) {
		return "", false
	}
	return titleKey(link.target), true
}

// longestCheck is how long the rules are checked while the write lock is held. Other programs wait up to 10 s for it, and anyone who can
// write notes can make a check slow. Only tests change it.
var longestCheck = 5 * time.Second

// checkBriefly returns ErrTooSlow if a check of rules, which only reads, takes too long.
func (s *session) checkBriefly(check func() error) error {
	whole := s.ctx
	limited, cancel := context.WithTimeoutCause(whole, longestCheck, ErrTooSlow)
	defer cancel()
	s.ctx = limited
	defer func() { s.ctx = whole }()
	err := check()
	if err != nil && context.Cause(limited) == ErrTooSlow {
		return ErrTooSlow
	}
	return err
}

// requireRules refuses a change of a note that the rules do not allow. All of its checks have one limit together.
func (s *session) requireRules(id string, next state, previous state) error {
	return s.checkBriefly(func() error {
		if previous.Kind == KindSource && !previous.deleted && (next.deleted || next.Kind != KindSource) {
			if err := s.requireNoLiterature(id); err != nil {
				return err
			}
		}
		return s.requireFit(id, next.Content, &previous.Content)
	})
}

// requireFit refuses a note that a person or an agent is about to save if that adds a problem. current is nil for a new note. What was
// wrong before stops nothing, or a new rule would lock every old note that breaks it. It needs checkBriefly around it.
func (s *session) requireFit(id string, next Content, current *Content) error {
	if current != nil && next.Kind == current.Kind && next.Properties == current.Properties {
		return nil
	}
	if next.Kind == KindInbox {
		return nil
	}
	schema, err := s.loadSchema()
	if err != nil {
		return err
	}
	stored := newJudge(schema, s.linkFinder())
	// Read once, because a note can have very many links to itself.
	typeName, _ := next.Properties.text(propertyType)
	itself, ownKey := linkedNote{id: id, kind: next.Kind, typeName: typeName}, titleKey(next.Title)
	ofNext := judge{schema, func(key string) (linkedNote, bool, error) {
		found, exists, err := stored.find(key)
		isNewTitle := key == ownKey && (!exists || found.byAlias) // Another note with this title keeps its links.
		if err == nil && (isNewTitle || exists && found.id == id) {
			return itself, true, nil
		}
		return found, exists, err
	}}
	problems, err := ofNext.problems(s.ctx, next)
	if err != nil || len(problems) == 0 {
		return err
	}
	if current != nil {
		before, err := stored.problems(s.ctx, *current)
		if err != nil {
			return err
		}
		problems = addedProblems(before, problems)
	}
	return refuseBroken(problems)
}

// text returns a value that is a text, or false.
func (p Properties) text(name string) (text string, isText bool) {
	var values map[string]json.RawMessage
	if json.Unmarshal([]byte(p.String()), &values) != nil {
		return "", false
	}
	return text, values[name] != nil && json.Unmarshal(values[name], &text) == nil
}

// requireNoLiterature refuses to take a source away from its literature notes. An agent is not told of the hidden ones: its change is
// made, and the owner finds them without a source. The error names the first one by title, then by id.
func (s *session) requireNoLiterature(id string) error {
	number, err := s.locate(id)
	if err != nil {
		return err
	}
	keys, err := queryAll(s, scanText, `SELECT k.key FROM (
			SELECT title_key AS key FROM notes WHERE number = ?1 UNION SELECT alias_key FROM note_aliases WHERE note = ?1) k
		WHERE `+s.viewer.resolved("k.key")+` = ?1`, number)
	if err != nil {
		return err
	}
	leadsHere := map[string]bool{}
	for _, key := range keys {
		leadsHere[key] = true
	}
	type literature struct{ id, key, title string }
	var first literature
	err = s.eachRow(func(row scanner) (goOn bool, err error) {
		var note literature
		var properties string
		if err := row.Scan(&note.id, &note.key, &note.title, &properties); err != nil {
			return false, err
		}
		if first.id != "" && note.key != first.key {
			return false, nil
		}
		if first.id != "" && note.id > first.id {
			return true, nil
		}
		isLiteratureOfIt := func(link noteLink) bool { return leadsHere[titleKey(link.target)] }
		if slices.ContainsFunc(sourceLinks(properties), isLiteratureOfIt) {
			first = note
		}
		return true, nil
	}, `SELECT n.id, n.title_key, n.title, n.properties FROM notes n INDEXED BY notes_live_title
		WHERE n.kind = '`+KindLiterature+`' AND `+s.viewer.isSource()+` ORDER BY n.title_key`, number) // Sorting would hold all properties in memory.
	if err == nil && first.id != "" {
		return refuseBroken([]BrokenRule{newBrokenRule(propertySource, ReasonHasLiterature, first.title)})
	}
	return err
}

// sourceLinks returns the links in the source of a literature note. It makes no values of the other properties, which can be large.
func sourceLinks(properties string) []noteLink {
	var values map[string]json.RawMessage
	var source any
	if json.Unmarshal([]byte(properties), &values) != nil || decodeAny(string(values[propertySource]), &source) != nil {
		return nil
	}
	return appendLinks(nil, source)
}

// MisfitImports returns what is wrong with notes that are about to be imported, by their id, so that they can go to the inbox instead.
// It counts with them being there already: they can link to each other, and one that goes to the inbox is no good target any more. Their
// bodies do not matter, and notes that are here already are left out. Only the owner may use it.
func (n *Notebook) MisfitImports(ctx context.Context, viewer Viewer, planned []Imported) (misfits map[string][]BrokenRule, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		misfits = map[string][]BrokenRule{}
		schema, err := s.loadSchema()
		if err != nil {
			return err
		}
		type plannedNote struct {
			*Imported
			typeName   string
			linkedFrom []*plannedNote // The notes with a property that must lead to a note such as this one.
		}
		added := []*plannedNote{}
		byTitle, byAlias := map[string]*plannedNote{}, map[string]*plannedNote{}
		for position := range planned {
			note := &plannedNote{Imported: &planned[position]}
			if isHere, err := s.hasNote(note.ID); err != nil {
				return err
			} else if isHere {
				continue
			}
			note.typeName, _ = note.Content.Properties.text(propertyType)
			added = append(added, note)
			if note.Deleted.IsZero() {
				byTitle[titleKey(note.Content.Title)] = note
				for _, alias := range note.Content.Aliases {
					byAlias[titleKey(alias)] = note
				}
			}
		}
		var judged *plannedNote
		describe := func(note *plannedNote) linkedNote {
			note.linkedFrom = append(note.linkedFrom, judged)
			kind := note.Content.Kind
			if misfits[note.ID] != nil {
				kind = KindInbox
			}
			return linkedNote{id: note.ID, kind: kind, typeName: note.typeName}
		}
		stored := newJudge(schema, s.linkFinder())
		together := judge{schema, func(key string) (linkedNote, bool, error) {
			if note := byTitle[key]; note != nil {
				return describe(note), true, nil
			}
			found, exists, err := stored.find(key)
			if note := byAlias[key]; note != nil && !exists && err == nil {
				return describe(note), true, nil
			}
			return found, exists, err
		}}
		toInbox := []*plannedNote{}
		judgeAll := func(notes []*plannedNote) error {
			for _, judged = range notes {
				if misfits[judged.ID] != nil {
					continue
				}
				problems, err := together.problems(s.ctx, judged.Content)
				if err != nil {
					return err
				}
				if len(problems) > 0 {
					misfits[judged.ID] = problems
					toInbox = append(toInbox, judged)
				}
			}
			return nil
		}
		if err := judgeAll(added); err != nil {
			return err
		}
		for position := 0; position < len(toInbox); position++ { // Each one can make the notes that link to it wrong, and the list longer.
			if err := judgeAll(toInbox[position].linkedFrom); err != nil {
				return err
			}
		}
		return nil
	})
	return misfits, err
}
