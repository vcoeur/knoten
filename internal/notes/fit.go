package notes

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	ReasonNotDate:         "this is not a date: write a text such as 2023, 2023-05 or 2023-05-14",
	ReasonNotURL:          "this is not a web address that starts with http:// or https://",
	ReasonNotLink:         "this is not a link: write [[Title]] and nothing else",
	ReasonNotFile:         "this is not a file: write attachment: and its hash",
	ReasonSourceNotFound:  "no note has this title: a literature note needs a source that exists",
	ReasonWrongKind:       "it leads to a note of another kind than the schema allows",
	ReasonWrongType:       "it leads to a note of another type than the schema allows",
	ReasonHasLiterature:   "a literature note has this source, so it must stay a source and cannot be deleted",
	ReasonBadName:         "a name is one line of text without spaces around it",
	ReasonReserved:        "knoten uses this property itself",
	ReasonUnknownForm:     "there is no such form: use text, number, date, url, link or file",
	ReasonNotForLinks:     "only links have a destination",
	ReasonUnknownProperty: "the schema has no such property",
	ReasonRepeated:        "it is named twice",
	ReasonInUse:           "notes have this type",
}

// BrokenRule is one thing in a note, or in a schema, that the rules do not allow.
type BrokenRule struct {
	// Property is the name of a property, or "kind". In a schema, it is "type " or "property " and a name, or "today".
	Property string
	// Reason is one of the constants above.
	Reason string
	// Value is what is wrong, as written, or empty. A long one is cut.
	Value string
}

func newBrokenRule(property, reason, value string) BrokenRule {
	return BrokenRule{property, reason, Shorten(value)}
}

func (r BrokenRule) String() string {
	if r.Value == "" {
		return fmt.Sprintf("%s: %s", Shorten(r.Property), cmp.Or(reasonTexts[r.Reason], r.Reason))
	}
	return fmt.Sprintf("%s, %q: %s", Shorten(r.Property), r.Value, cmp.Or(reasonTexts[r.Reason], r.Reason))
}

// ErrBreaksRules means that a note does not fit the schema, or that a schema is wrong. The error is a *BrokenRulesError.
var ErrBreaksRules = errors.New("the rules for notes do not allow this")

// BrokenRulesError refuses a change and lists what it would make wrong. It matches ErrBreaksRules.
type BrokenRulesError struct {
	Problems []BrokenRule // The first 100.
}

// refuseBroken returns nil if there is no problem.
func refuseBroken(problems []BrokenRule) error {
	const most = 100 // A note has room for very many wrong values.
	if len(problems) == 0 {
		return nil
	}
	return &BrokenRulesError{problems[:min(most, len(problems))]}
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
	had := map[BrokenRule]bool{}
	for _, problem := range before {
		had[problem] = true
	}
	for _, problem := range after {
		if !had[problem] {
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
}

// linkFinder returns the note that a link with this key leads to, or false.
type linkFinder func(key string) (found linkedNote, exists bool, err error)

// linkFinder returns the one for the notes that the viewer can see.
func (s *session) linkFinder() linkFinder {
	var statement *sql.Stmt // Prepared once, because a note can have very many links. It ends with the transaction.
	return func(key string) (found linkedNote, exists bool, err error) {
		if statement == nil {
			statement, err = s.transaction.PrepareContext(s.ctx, `SELECT n.id, n.kind, `+typeOf("n")+` FROM notes n WHERE n.number = `+s.viewer.resolved("?1"))
			if err != nil {
				return linkedNote{}, false, err
			}
		}
		var typeName sql.NullString
		err = statement.QueryRowContext(s.ctx, key).Scan(&found.id, &found.kind, &typeName)
		if errors.Is(err, sql.ErrNoRows) {
			return linkedNote{}, false, nil
		}
		found.typeName = typeName.String
		return found, err == nil, err
	}
}

// judge finds what is wrong with notes. One judge can be asked about many notes, and the schema need not be saved.
//
// Only what a person or an agent saves is judged. Sync takes every note, or two devices would stay different for good.
type judge struct {
	schema Schema
	find   linkFinder
}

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
			known[key] = answer{found, exists}
		}
		return found, exists, err
	}}
}

// problems returns what is wrong with a note, in the order of its properties. An error means that this could not be found out.
//
// The inbox has no rules. A note of an unknown kind, such as one from before version 2, is only held to the forms of its properties.
func (j judge) problems(content Content) (problems []BrokenRule, err error) {
	if content.Kind == KindInbox {
		return nil, nil
	}
	var values map[string]any
	decoder := json.NewDecoder(strings.NewReader(content.Properties.String()))
	decoder.UseNumber()
	if err := decoder.Decode(&values); err != nil {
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
			if isBlank(value) {
				continue
			}
			reason, err := j.valueProblem(rule, value, mustExist)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				problems = append(problems, newBrokenRule(name, reason, writtenValue(value)))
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

func (j judge) valueProblem(rule PropertyRule, value any, mustExist bool) (reason string, err error) {
	text, isText := value.(string)
	switch rule.Form {
	case FormText:
		if !isText {
			return ReasonNotText, nil
		}
	case FormNumber:
		if _, isNumber := value.(json.Number); !isNumber {
			return ReasonNotNumber, nil
		}
	case FormDate:
		if !isText || !isDate(text) {
			return ReasonNotDate, nil
		}
	case FormURL:
		if address, err := url.Parse(text); !isText || !LooksLikeWebAddress(text) || err != nil || address.Host == "" {
			return ReasonNotURL, nil
		}
	case FormFile:
		if !isText || !filePattern.MatchString(text) {
			return ReasonNotFile, nil
		}
	case FormLink:
		key, isLink := keyOfLink(text)
		if !isText || !isLink {
			return ReasonNotLink, nil
		}
		return j.linkProblem(rule.To, key, mustExist)
	}
	return "", nil
}

func (j judge) linkProblem(to *Destination, key string, mustExist bool) (reason string, err error) {
	target, exists, err := j.find(key)
	switch {
	case err != nil:
		return "", err
	case !exists && mustExist:
		return ReasonSourceNotFound, nil
	case !exists, to == nil:
		return "", nil
	case target.kind != to.Kind:
		return ReasonWrongKind, nil
	case len(to.Types) > 0 && !slices.Contains(to.Types, target.typeName):
		return ReasonWrongType, nil
	}
	return "", nil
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

// requireFit refuses a note that a person or an agent is about to save if that adds a problem. current is nil for a new note. What was
// wrong before stops nothing, or a new rule would lock every old note that breaks it.
func (s *session) requireFit(id string, next Content, current *Content) error {
	if current != nil && next.Kind == current.Kind && next.Properties == current.Properties {
		return nil
	}
	if next.Kind == KindInbox {
		return nil
	}
	return s.checkBriefly(func() error {
		schema, err := s.loadSchema()
		if err != nil {
			return err
		}
		stored := newJudge(schema, s.linkFinder())
		ofNext := judge{schema, func(key string) (linkedNote, bool, error) {
			found, exists, err := stored.find(key)
			if key == titleKey(next.Title) || exists && found.id == id { // The note links to itself.
				typeName, _ := next.Properties.text(propertyType)
				return linkedNote{id, next.Kind, typeName}, true, nil
			}
			return found, exists, err
		}}
		problems, err := ofNext.problems(next)
		if err != nil || len(problems) == 0 {
			return err
		}
		if current != nil {
			before, err := stored.problems(*current)
			if err != nil {
				return err
			}
			problems = addedProblems(before, problems)
		}
		return refuseBroken(problems)
	})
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
// made, and the owner finds them without a source.
func (s *session) requireNoLiterature(id string) error {
	return s.checkBriefly(func() error {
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
		var title string
		err = s.eachRow(func(row scanner) (goOn bool, err error) {
			var candidate, properties string
			if err := row.Scan(&candidate, &properties); err != nil {
				return false, err
			}
			var values map[string]any
			if json.Unmarshal([]byte(properties), &values) != nil {
				return true, nil
			}
			if slices.ContainsFunc(appendLinks(nil, values[propertySource]), func(link noteLink) bool { return leadsHere[titleKey(link.target)] }) {
				title = candidate
			}
			return title == "", nil
		}, `SELECT n.title, n.properties FROM notes n WHERE n.kind = '`+KindLiterature+`' AND `+s.viewer.isSource()+` ORDER BY n.title_key, n.id`, number)
		if err == nil && title != "" {
			return refuseBroken([]BrokenRule{newBrokenRule(propertySource, ReasonHasLiterature, title)})
		}
		return err
	})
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
		added := []*Imported{}
		byTitle, byAlias := map[string]*Imported{}, map[string]*Imported{}
		for position := range planned {
			note := &planned[position]
			if isHere, err := s.hasNote(note.ID); err != nil {
				return err
			} else if isHere {
				continue
			}
			added = append(added, note)
			if note.Deleted.IsZero() {
				byTitle[titleKey(note.Content.Title)] = note
				for _, alias := range note.Content.Aliases {
					byAlias[titleKey(alias)] = note
				}
			}
		}
		describe := func(note *Imported) linkedNote {
			kind := note.Content.Kind
			if misfits[note.ID] != nil {
				kind = KindInbox
			}
			typeName, _ := note.Content.Properties.text(propertyType)
			return linkedNote{note.ID, kind, typeName}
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
		for isChanged := true; isChanged; {
			isChanged = false
			for _, note := range added {
				if misfits[note.ID] != nil {
					continue
				}
				problems, err := together.problems(note.Content)
				if err != nil {
					return err
				}
				if len(problems) > 0 {
					misfits[note.ID], isChanged = problems, true
				}
			}
		}
		return nil
	})
	return misfits, err
}
