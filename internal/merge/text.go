// Package merge joins two versions of a note that were changed apart from each other. It has no database, no clock and no
// network, so the same input gives the same result on every device.
//
// "Theirs" is the version of the server and "mine" that of the device. A merge never marks a conflict inside a text:
// theirs then stays whole, and the caller makes a separate note of mine.
package merge

import (
	"cmp"
	"slices"
	"strings"
)

// Text merges two versions of a text that both come from the common one, which is nil if there is none. It returns false
// if both changed the same lines, if a line that one added could get a wrong owner, or if comparing them would take too long.
func Text(common *string, theirs, mine string) (merged string, ok bool) {
	switch {
	case theirs == mine:
		return theirs, true
	case common == nil:
		return theirs, withoutLineEnds(theirs) == withoutLineEnds(mine)
	case *common == theirs:
		return mine, true
	case *common == mine:
		return theirs, true
	}
	return mergeText(*common, theirs, mine)
}

func mergeText(common, theirs, mine string) (merged string, ok bool) {
	numbers := numbering{}
	m := merger{emptyLine: numbers.of("")}
	for _, version := range []struct {
		content string
		read    *document
	}{{common, &m.common}, {theirs, &m.theirs}, {mine, &m.mine}} {
		if *version.read, ok = numbers.read(version.content); !ok {
			return "", false
		}
	}
	theirChanges, ok := changes(m.common.keys, m.theirs.keys, len(numbers))
	if !ok {
		return "", false
	}
	myChanges, ok := changes(m.common.keys, m.mine.keys, len(numbers))
	if !ok {
		return "", false
	}
	if m.addsToRemoved(m.theirs, theirChanges, myChanges) || m.addsToRemoved(m.mine, myChanges, theirChanges) {
		return "", false
	}
	m.merged.Grow(max(len(theirs), len(mine)))
	if !m.merge(theirChanges, myChanges) || m.hasTwoDefinitions() {
		return "", false
	}
	merged = m.merged.String()
	// Two changes that are fine alone can open, close or swallow a code block together.
	if hasFence(merged) {
		if again, ok := numbers.read(merged); !ok || !slices.Equal(again.keys, m.keys) {
			return "", false
		}
	}
	return merged, true
}

// merger writes the merged text from its start to its end.
type merger struct {
	common, theirs, mine document
	emptyLine            int32 // Its key.
	// position is the next unit of the common version, and theirShift and myShift lead from it to the same unit in the others.
	position, theirShift, myShift int

	merged  strings.Builder
	keys    []int32 // Of the units in merged.
	lineEnd string  // The last one that was written.
}

// addsToRemoved tells whether one side adds a line to a section, an item or a table that the other side removed or moved. The
// line would then belong to whatever is above it.
func (m *merger) addsToRemoved(side document, sideChanges, otherChanges []change) bool {
	for _, addition := range sideChanges {
		if !addition.isAddition() {
			continue
		}
		for len(otherChanges) > 0 && otherChanges[0].to < addition.from {
			otherChanges = otherChanges[1:]
		}
		if len(otherChanges) == 0 {
			return false
		}
		removal := otherChanges[0]
		if removal.to != addition.from || removal.growth() >= 0 { // Lines that were only rewritten still have their owner.
			continue
		}
		if (part{m.common, removal.from, removal.to}).owns(part{side, addition.start, addition.end}) {
			return true
		}
	}
	return false
}

func (m *merger) merge(theirChanges, myChanges []change) bool {
	for len(theirChanges) > 0 || len(myChanges) > 0 {
		switch {
		case len(myChanges) == 0 || len(theirChanges) > 0 && theirChanges[0].isBefore(myChanges[0]):
			m.applyTheirs(theirChanges[0])
			theirChanges = theirChanges[1:]
		case len(theirChanges) == 0 || myChanges[0].isBefore(theirChanges[0]):
			m.applyMine(myChanges[0])
			myChanges = myChanges[1:]
		case theirChanges[0].isAddition() && myChanges[0].isAddition():
			if !m.applyAdditions(theirChanges[0], myChanges[0]) {
				return false
			}
			theirChanges, myChanges = theirChanges[1:], myChanges[1:]
		default:
			theirCount, myCount := overlapping(theirChanges, myChanges)
			if !m.applyOverlapping(theirChanges[:theirCount], myChanges[:myCount]) {
				return false
			}
			theirChanges, myChanges = theirChanges[theirCount:], myChanges[myCount:]
		}
	}
	m.copyUntil(len(m.common.keys))
	return true
}

// overlapping counts the changes, from the first of each side, that reach into each other.
func overlapping(theirChanges, myChanges []change) (theirCount, myCount int) {
	theirCount, myCount = 1, 1
	end := max(theirChanges[0].to, myChanges[0].to)
	for {
		switch {
		case theirCount < len(theirChanges) && theirChanges[theirCount].from < end:
			end = max(end, theirChanges[theirCount].to)
			theirCount++
		case myCount < len(myChanges) && myChanges[myCount].from < end:
			end = max(end, myChanges[myCount].to)
			myCount++
		default:
			return theirCount, myCount
		}
	}
}

// copyUntil writes what neither side changed.
func (m *merger) copyUntil(end int) {
	for ; m.position < end; m.position++ {
		theirs, mine := m.position+m.theirShift, m.position+m.myShift
		// The line ends can still differ.
		if m.theirs.unit(theirs) == m.common.unit(m.position) {
			m.write(m.mine, mine)
		} else {
			m.write(m.theirs, theirs)
		}
	}
}

func (m *merger) applyTheirs(change change) {
	m.copyUntil(change.from)
	m.writeAll(m.theirs, change.start, change.end)
	m.position = change.to
	m.theirShift += change.growth()
}

func (m *merger) applyMine(change change) {
	m.copyUntil(change.from)
	m.writeAll(m.mine, change.start, change.end)
	m.position = change.to
	m.myShift += change.growth()
}

// applyAdditions writes what both sides added at the same place, theirs first, and the first lines that are equal only once. It
// returns false if mine would then belong to a line of theirs, such as a new heading.
func (m *merger) applyAdditions(theirs, mine change) bool {
	m.copyUntil(theirs.from)
	equal := 0
	for equal < min(theirs.size(), mine.size()) && m.theirs.keys[theirs.start+equal] == m.mine.keys[mine.start+equal] {
		equal++
	}
	if (part{m.theirs, theirs.start + equal, theirs.end}).owns(part{m.mine, mine.start + equal, mine.end}) {
		return false
	}
	m.writeAll(m.theirs, theirs.start, theirs.end)
	if equal < theirs.size() && needEmptyLine(m.theirs.unit(theirs.end-1), m.mine.units(mine.start+equal, mine.end)) {
		m.writeEmptyLine()
	}
	m.writeAll(m.mine, mine.start+equal, mine.end)
	m.theirShift += theirs.growth()
	m.myShift += mine.growth()
	return true
}

// applyOverlapping looks at changes that reach into each other line by line, and returns false if they contradict each other.
func (m *merger) applyOverlapping(theirChanges, myChanges []change) bool {
	from := min(theirChanges[0].from, myChanges[0].from)
	to := max(theirChanges[len(theirChanges)-1].to, myChanges[len(myChanges)-1].to)
	m.copyUntil(from)
	if m.isSameChange(theirChanges, myChanges) {
		m.writeAll(m.theirs, theirChanges[0].start, theirChanges[0].end)
	} else {
		theirPlaces, ok := places(theirChanges, from, to, m.theirShift)
		if !ok {
			return false
		}
		myPlaces, ok := places(myChanges, from, to, m.myShift)
		if !ok || !m.applyLines(theirPlaces, myPlaces) {
			return false
		}
	}
	m.position = to
	for _, change := range theirChanges {
		m.theirShift += change.growth()
	}
	for _, change := range myChanges {
		m.myShift += change.growth()
	}
	return true
}

func (m *merger) isSameChange(theirChanges, myChanges []change) bool {
	theirs, mine := theirChanges[0], myChanges[0]
	return len(theirChanges) == 1 && len(myChanges) == 1 && theirs.from == mine.from && theirs.to == mine.to &&
		theirs.size() != theirs.to-theirs.from && // Otherwise applyLines also chooses between the line ends.
		slices.Equal(m.theirs.keys[theirs.start:theirs.end], m.mine.keys[mine.start:mine.end])
}

const removed = -1

// places tells for each unit of the common version where one side has it now, changed or not, or that it is removed. It returns
// false if the changes do not say which unit became which.
func places(sideChanges []change, from, to, shift int) ([]int, bool) {
	found := make([]int, 0, to-from)
	for _, change := range sideChanges {
		for position := from + len(found); position < change.from; position++ {
			found = append(found, position+shift)
		}
		isRemoval := change.size() == 0
		if !isRemoval && change.growth() != 0 { // Also an addition, which is then inside a change of the other side.
			return nil, false
		}
		for offset := range change.to - change.from {
			if isRemoval {
				found = append(found, removed)
			} else {
				found = append(found, change.start+offset)
			}
		}
		shift += change.growth()
	}
	for position := from + len(found); position < to; position++ {
		found = append(found, position+shift)
	}
	return found, true
}

func (m *merger) applyLines(theirPlaces, myPlaces []int) bool {
	keyAt := func(side document, place int) int32 {
		if place == removed {
			return removed
		}
		return side.keys[place]
	}
	for offset := range theirPlaces {
		theirPlace, myPlace := theirPlaces[offset], myPlaces[offset]
		common, theirs, mine := m.common.keys[m.position+offset], keyAt(m.theirs, theirPlace), keyAt(m.mine, myPlace)
		if theirs != common && mine != common && theirs != mine {
			return false
		}
		isMine := theirs == common
		if theirs == mine && theirs != removed {
			isMine = lineEnd(m.theirs.unit(theirPlace)) == lineEnd(m.common.unit(m.position+offset))
		}
		switch {
		case isMine && mine != removed:
			m.write(m.mine, myPlace)
		case !isMine && theirs != removed:
			m.write(m.theirs, theirPlace)
		}
	}
	return true
}

func (m *merger) writeAll(from document, start, end int) {
	for position := start; position < end; position++ {
		m.write(from, position)
	}
}

func (m *merger) write(from document, position int) {
	if len(m.keys) > 0 && m.lineEnd == "" { // What was the last line of one version now has something after it.
		m.merged.WriteString(m.usualLineEnd())
	}
	unit := from.unit(position)
	m.merged.WriteString(unit)
	m.keys = append(m.keys, from.keys[position])
	m.lineEnd = lineEnd(unit)
}

// writeEmptyLine has the line end of the lines before it.
func (m *merger) writeEmptyLine() {
	end := m.lineEnd
	if end == "" {
		end = m.usualLineEnd()
		m.merged.WriteString(end)
	}
	m.merged.WriteString(end)
	m.keys = append(m.keys, m.emptyLine)
	m.lineEnd = end
}

// hasTwoDefinitions tells whether both sides gave one name to different links or footnotes. Markdown takes the first one, so
// mine would lead to theirs.
func (m *merger) hasTwoDefinitions() bool {
	theirs, mine := m.theirs.definitions(), m.mine.definitions()
	different := map[int32]int32{}
	for name, key := range mine {
		if theirKey, isInBoth := theirs[name]; isInBoth && theirKey != key {
			different[key] = theirKey
		}
	}
	if len(different) == 0 {
		return false
	}
	kept := map[int32]bool{}
	for _, key := range m.keys {
		kept[key] = true
	}
	for key, theirKey := range different {
		if kept[key] && kept[theirKey] {
			return true
		}
	}
	return false
}

// usualLineEnd returns the line end before the last line, which has none.
func (m *merger) usualLineEnd() string {
	written := m.merged.String()
	return cmp.Or(lineEnd(written[:strings.LastIndexByte(written, '\n')+1]), "\n")
}
