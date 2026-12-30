package merge

import "math"

// maxDifferences is the most lines that can be added and removed between two versions. Lines that only one version has do not
// count, because they are found at once: a long text that is pasted in, or rewritten, is no problem. A count gives the
// same result on every computer, unlike a time.
const maxDifferences = 5000

// maxComparisons lowers that for two versions with more than 200,000 lines together, because each difference can cost another
// look at every line.
const maxComparisons = 200_000 * maxDifferences

// change replaces the units from..to of the common version by the units start..end of another one.
type change struct{ from, to, start, end int }

func (c change) size() int        { return c.end - c.start }
func (c change) growth() int      { return c.size() - (c.to - c.from) }
func (c change) isAddition() bool { return c.from == c.to }

// isBefore tells whether a change ends before the other one starts. Neighbours do not touch the same lines. Two additions
// at the same place are not before each other.
func (c change) isBefore(other change) bool {
	return c.to <= other.from && !(c.isAddition() && other.isAddition() && c.from == other.from)
}

// changes compares two versions, whose keys are all below keyCount. It returns false if they have too many differences.
//
// Another way to compare can be put in here: it only has to mark in the comparison what is removed and what is added.
func changes(common, other []int32, keyCount int) ([]change, bool) {
	c := newComparison(common, other, keyCount)
	if !c.compare() {
		return nil, false
	}
	found := c.changes()
	found = moveDown(found, common, other)
	return splitAdditions(found), true
}

// comparison finds the fewest units to remove from one version and to add from the other. It is the algorithm of Eugene
// W. Myers, "An O(ND) Difference Algorithm and Its Variations", in the form that needs memory only for the lines.
type comparison struct {
	removed, added []bool // For each unit of the common version, and of the other one.

	// What is compared: the units that both versions have, and their places.
	common, other             []int32
	commonPlaces, otherPlaces []int
	// forward and backward hold how far each diagonal was followed from the start and from the end.
	forward, backward []int
	diagonalZero      int
	limit             int // Of the differences.
	steps             int // Counted for the tests.
}

func newComparison(common, other []int32, keyCount int) *comparison {
	c := &comparison{removed: make([]bool, len(common)), added: make([]bool, len(other))}
	isInCommon, isInOther := make([]bool, keyCount), make([]bool, keyCount)
	for _, key := range common {
		isInCommon[key] = true
	}
	for _, key := range other {
		isInOther[key] = true
	}
	c.common, c.commonPlaces = keepShared(common, isInOther, c.removed)
	c.other, c.otherPlaces = keepShared(other, isInCommon, c.added)
	c.limit = min(maxDifferences, maxComparisons/max(len(c.common)+len(c.other), 1))
	return c
}

// keepShared returns the units that the other version has too, and marks the rest as changed.
func keepShared(keys []int32, isShared, isChanged []bool) (shared []int32, places []int) {
	for place, key := range keys {
		if isShared[key] {
			shared = append(shared, key)
			places = append(places, place)
		} else {
			isChanged[place] = true
		}
	}
	return shared, places
}

func (c *comparison) compare() bool {
	diagonals := len(c.common) + len(c.other) + 3 // One more on each side, as a border.
	c.forward, c.backward = make([]int, diagonals), make([]int, diagonals)
	c.diagonalZero = len(c.other) + 1
	return c.compareRange(0, len(c.common), 0, len(c.other))
}

// compareRange divides the problem at a point in the middle of the shortest path. Each half has about half of the
// differences, so it does not call itself deeply, and only the first call can be over the limit.
func (c *comparison) compareRange(from, to, start, end int) bool {
	for from < to && start < end && c.common[from] == c.other[start] {
		from++
		start++
		c.steps++
	}
	for from < to && start < end && c.common[to-1] == c.other[end-1] {
		to--
		end--
		c.steps++
	}
	if from == to || start == end {
		for ; from < to; from++ {
			c.removed[c.commonPlaces[from]] = true
		}
		for ; start < end; start++ {
			c.added[c.otherPlaces[start]] = true
		}
		return true
	}
	middle, otherMiddle, ok := c.middle(from, to, start, end)
	return ok && c.compareRange(from, middle, start, otherMiddle) && c.compareRange(middle, to, otherMiddle, end)
}

// middle follows the shortest paths from both ends until they meet. A diagonal is the difference between the positions in
// the two versions, and each round adds one difference on each side.
func (c *comparison) middle(from, to, start, end int) (middle, otherMiddle int, ok bool) {
	forward, backward := c.forward, c.backward
	lowest, highest := from-end+c.diagonalZero, to-start+c.diagonalZero
	first, last := from-start+c.diagonalZero, to-end+c.diagonalZero
	forwardLow, forwardHigh, backwardLow, backwardHigh := first, first, last, last
	forward[first], backward[last] = from, to
	meetsForward := (first-last)%2 != 0
	for differences := 0; ; differences += 2 {
		if differences >= c.limit {
			return 0, 0, false
		}
		forwardLow, forwardHigh = widen(forward, forwardLow, forwardHigh, lowest, highest, -1)
		for diagonal := forwardHigh; diagonal >= forwardLow; diagonal -= 2 {
			position := max(forward[diagonal-1]+1, forward[diagonal+1])
			otherPosition := position - (diagonal - c.diagonalZero)
			began := position
			for position < to && otherPosition < end && c.common[position] == c.other[otherPosition] {
				position++
				otherPosition++
			}
			c.steps += position - began + 1
			forward[diagonal] = position
			if meetsForward && diagonal >= backwardLow && diagonal <= backwardHigh && backward[diagonal] <= position {
				return position, otherPosition, true
			}
		}
		backwardLow, backwardHigh = widen(backward, backwardLow, backwardHigh, lowest, highest, math.MaxInt)
		for diagonal := backwardHigh; diagonal >= backwardLow; diagonal -= 2 {
			position := min(backward[diagonal-1], backward[diagonal+1]-1)
			otherPosition := position - (diagonal - c.diagonalZero)
			began := position
			for position > from && otherPosition > start && c.common[position-1] == c.other[otherPosition-1] {
				position--
				otherPosition--
			}
			c.steps += began - position + 1
			backward[diagonal] = position
			if !meetsForward && diagonal >= forwardLow && diagonal <= forwardHigh && position <= forward[diagonal] {
				return position, otherPosition, true
			}
		}
	}
}

// widen adds a diagonal on each side, or leaves one out where the versions end.
func widen(reached []int, low, high, lowest, highest, border int) (int, int) {
	if low > lowest {
		low--
		reached[low-1] = border
	} else {
		low++
	}
	if high < highest {
		high++
		reached[high+1] = border
	} else {
		high--
	}
	return low, high
}

func (c *comparison) changes() (found []change) {
	position, otherPosition := 0, 0
	for position < len(c.removed) || otherPosition < len(c.added) {
		current := change{from: position, start: otherPosition}
		for position < len(c.removed) && c.removed[position] {
			position++
		}
		for otherPosition < len(c.added) && c.added[otherPosition] {
			otherPosition++
		}
		current.to, current.end = position, otherPosition
		if current.to == current.from && current.size() == 0 {
			position++
			otherPosition++
			continue
		}
		found = append(found, current)
	}
	return found
}

// moveDown gives the same change the same place on both sides. A paragraph added between two others can be read as itself
// and the empty line after it, or as the empty line before it and itself. The last possible place is taken.
func moveDown(found []change, common, other []int32) []change {
	kept := found[:0]
	for position := 0; position < len(found); position++ {
		current := found[position]
		for {
			next := change{from: len(common), start: len(other)}
			if position+1 < len(found) {
				next = found[position+1]
			}
			for current.to < next.from && (current.isAddition() && other[current.start] == other[current.end] ||
				current.size() == 0 && common[current.from] == common[current.to]) {
				current.from++
				current.to++
				current.start++
				current.end++
			}
			if current.to < next.from || position+1 == len(found) {
				break
			}
			current.to, current.end = next.to, next.end
			position++
		}
		kept = append(kept, current)
	}
	return kept
}

// splitAdditions separates the lines that a change has more than it replaces. So a corrected last line with a new one after it
// is a correction and an addition, and the addition can meet that of the other side.
func splitAdditions(found []change) []change {
	split := make([]change, 0, len(found))
	for _, current := range found {
		if current.isAddition() || current.growth() <= 0 {
			split = append(split, current)
			continue
		}
		border := current.start + current.to - current.from
		split = append(split, change{current.from, current.to, current.start, border}, change{current.to, current.to, border, current.end})
	}
	return split
}
