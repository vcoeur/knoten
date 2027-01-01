package merge

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// Note is everything about a note that a merge looks at.
type Note struct {
	Title   string
	Kind    string
	Body    string
	Aliases []string
	// Properties has the JSON text of each value, in the one form in which internal/notes stores it. It is never written anew.
	Properties map[string]json.RawMessage
	Hidden     bool
	Deleted    bool // In the trash.
}

// Result is what becomes of the note on every device.
type Result struct {
	// Note is the merged note. After a conflict it is theirs, but hidden if mine is hidden.
	Note Note
	// Conflict means that nothing was merged, and that mine must be kept as a separate note, hidden if Note is hidden.
	Conflict bool
}

// Notes merges two versions of a note that both come from the common one, which is nil if there is none. It does not check
// the limits of a note. If the aliases are too many, the last ones can be left out: theirs come first, then my title, if it is
// now an alias.
func Notes(common *Note, theirs, mine Note) Result {
	if common == nil {
		return withoutCommon(theirs, mine)
	}
	if theirs.equal(*common) {
		return Result{Note: mine.clone()}
	}
	if mine.equal(*common) {
		return Result{Note: theirs.clone()}
	}
	properties, propertiesFit := mergeProperties(common.Properties, theirs.Properties, mine.Properties)
	if !propertiesFit {
		return conflict(theirs, mine)
	}
	body, bodyFits := Text(&common.Body, theirs.Body, mine.Body)
	if !bodyFits {
		return conflict(theirs, mine)
	}
	return Result{Note: Note{
		Title:      changed(common.Title, theirs.Title, mine.Title),
		Kind:       changed(common.Kind, theirs.Kind, mine.Kind),
		Body:       body,
		Aliases:    mergeAliases(*common, theirs, mine),
		Properties: properties,
		Hidden:     theirs.Hidden || mine.Hidden,
		Deleted:    isDeleted(*common, theirs, mine),
	}}
}

func conflict(theirs, mine Note) Result {
	kept := theirs.clone()
	kept.Hidden = theirs.Hidden || mine.Hidden
	return Result{Note: kept, Conflict: true}
}

// withoutCommon joins equal notes, such as the same vault imported on two devices.
func withoutCommon(theirs, mine Note) Result {
	joined := conflict(theirs, mine)
	body, isSameText := Text(nil, theirs.Body, mine.Body)
	mine.Body = body
	if isSameText && theirs.hasContentOf(mine) {
		joined.Conflict = false
		joined.Note.Deleted = theirs.Deleted && mine.Deleted
	}
	return joined
}

func (n Note) hasContentOf(other Note) bool {
	return n.Title == other.Title && n.Kind == other.Kind && n.Body == other.Body && slices.Equal(n.Aliases, other.Aliases) &&
		maps.EqualFunc(n.Properties, other.Properties, isSameValue)
}

func (n Note) equal(other Note) bool {
	return n.hasContentOf(other) && n.Hidden == other.Hidden && n.Deleted == other.Deleted
}

func (n Note) clone() Note {
	n.Aliases = slices.Clone(n.Aliases)
	n.Properties = maps.Clone(n.Properties)
	return n
}

// changed returns the value of the side that changed it, or theirs if both did.
func changed[T comparable](common, theirs, mine T) T {
	if theirs == common {
		return mine
	}
	return theirs
}

// isDeleted keeps a note out of the trash if its content was changed while the other side put it there. A new name for a type or a property
// is no such change: it touches every note that has it, also those that nobody looked at.
func isDeleted(common, theirs, mine Note) bool {
	if theirs.Deleted == mine.Deleted {
		return theirs.Deleted
	}
	live := theirs
	if theirs.Deleted {
		live = mine
	}
	return !common.Deleted && live.hasContentOrNewNames(common)
}

const typeProperty = "type"

// hasContentOrNewNames tells whether the note differs from another one at most in the value of its type, and in the names under which the same
// values are. This also holds for several new names after each other, so it does not matter how many of them come in one merge.
func (n Note) hasContentOrNewNames(other Note) bool {
	values := func(properties map[string]json.RawMessage) (values []string) {
		for name, value := range properties {
			if name == typeProperty {
				value = nil // Only that there is one counts.
			}
			values = append(values, string(value))
		}
		slices.Sort(values)
		return values
	}
	if !slices.Equal(values(n.Properties), values(other.Properties)) {
		return false
	}
	n.Properties = other.Properties
	return n.hasContentOf(other)
}

func mergeAliases(common, theirs, mine Note) []string {
	title := changed(common.Title, theirs.Title, mine.Title)
	kept, added := mergeLists(common.Aliases, theirs.Aliases, mine.Aliases)
	if mine.Title != common.Title && !slices.Contains(kept, mine.Title) { // Links to my title must still lead here.
		added = append([]string{mine.Title}, slices.DeleteFunc(added, func(alias string) bool { return alias == mine.Title })...)
	}
	return slices.DeleteFunc(append(kept, added...), func(alias string) bool { return alias == title })
}

func mergeProperties(common, theirs, mine map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	merged := map[string]json.RawMessage{}
	keys := maps.Clone(theirs)
	if keys == nil {
		keys = map[string]json.RawMessage{}
	}
	maps.Copy(keys, mine)
	for key := range keys { // A key that neither side has any more is gone.
		value, ok := mergeProperty(common[key], theirs[key], mine[key])
		if !ok {
			return nil, false
		}
		if value != nil {
			merged[key] = value
		}
	}
	return merged, true
}

// mergeProperty merges one value. A missing one is nil.
func mergeProperty(common, theirs, mine json.RawMessage) (json.RawMessage, bool) {
	switch {
	case isSameValue(theirs, mine), isSameValue(mine, common):
		return theirs, true
	case isSameValue(theirs, common):
		return mine, true
	}
	commonList, isList := readTexts(common)
	theirList, isTheirList := readTexts(theirs)
	myList, isMyList := readTexts(mine)
	if common != nil && !isList || !isTheirList || !isMyList {
		return nil, false
	}
	kept, added := mergeLists(commonList, theirList, myList)
	return json.RawMessage("[" + strings.Join(append(kept, added...), ",") + "]"), true
}

func isSameValue(value, other json.RawMessage) bool {
	return (value == nil) == (other == nil) && string(value) == string(other)
}

// readTexts returns the JSON text of each value in a list of texts, such as tags. In other lists, the place of a value can have a
// meaning, as in coordinates.
func readTexts(value json.RawMessage) (texts []string, isList bool) {
	var values []json.RawMessage
	if len(value) == 0 || value[0] != '[' || json.Unmarshal(value, &values) != nil {
		return nil, false
	}
	for _, text := range values {
		if text[0] != '"' {
			return nil, false
		}
		texts = append(texts, string(text))
	}
	return texts, true
}

// mergeLists applies my additions and removals to their list, whatever the order. It returns what stays of theirs, and what comes
// after it. A value that is in a list twice counts twice.
func mergeLists(common, theirs, mine []string) (kept, added []string) {
	if slices.Equal(theirs, common) { // Otherwise a new order would be lost.
		return slices.Clone(mine), nil
	}
	inCommon, inTheirs, inMine := count(common), count(theirs), count(mine)
	seen := map[string]int{}
	for _, value := range theirs {
		removedByMe := max(inCommon[value]-inMine[value], 0)
		removedByThem := max(inCommon[value]-inTheirs[value], 0)
		seen[value]++
		if seen[value] <= inTheirs[value]-max(removedByMe-removedByThem, 0) {
			kept = append(kept, value)
		}
	}
	clear(seen)
	for _, value := range mine {
		addedByMe := max(inMine[value]-inCommon[value], 0)
		addedByThem := max(inTheirs[value]-inCommon[value], 0)
		seen[value]++
		if seen[value] > inMine[value]-max(addedByMe-addedByThem, 0) {
			added = append(added, value)
		}
	}
	return kept, added
}

func count(values []string) map[string]int {
	counts := map[string]int{}
	for _, value := range values {
		counts[value]++
	}
	return counts
}
