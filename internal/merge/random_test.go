package merge

import (
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func isFullGate() bool { return os.Getenv("KNOTEN_MERGE_GATE") == "full" }

// repeat runs a random check many times. KNOTEN_MERGE_SEED chooses other random values.
func repeat(t *testing.T, times int, check func(t *testing.T, random *rand.Rand)) {
	t.Helper()
	if isFullGate() {
		times *= 50
	}
	first, _ := strconv.ParseUint(os.Getenv("KNOTEN_MERGE_SEED"), 10, 64)
	for seed := range uint64(times) {
		check(t, rand.New(rand.NewPCG(first, seed)))
		if t.Failed() {
			t.Fatalf("with KNOTEN_MERGE_SEED=%d, number %d", first, seed)
		}
	}
}

// contents returns the lines without CR, because one at the very end of a text becomes part of a line end when a line follows.
func contents(body string) []string {
	if body == "" {
		return nil
	}
	lines := strings.Split(withoutLineEnds(body), "\n")
	for position := range lines {
		lines[position] = strings.TrimRight(lines[position], "\r")
	}
	return lines
}

func oneOf[T any](random *rand.Rand, values []T) T { return values[random.IntN(len(values))] }

// edit changes a few lines at random. The new ones come from the function.
func edit(random *rand.Rand, body string, line func() string) string {
	lines := strings.SplitAfter(body, "\n")
	for range 1 + random.IntN(4) {
		place := random.IntN(len(lines) + 1)
		end := min(place+random.IntN(3), len(lines))
		var added []string
		for range random.IntN(3) {
			added = append(added, line())
		}
		lines = slices.Replace(lines, place, end, added...)
	}
	return strings.Join(lines, "")
}

var commonLines = []string{"a\n", "b\n", "c\n", "\n", "\n", "- a\n", "  b\n", "> a\n", "a\r\n", "\r\n"}

var fenceLines = append([]string{"```\n", "```\n", "```js\n", "~~~\n", "  ```\n", "    ```\n", "- ```\n", "> ```\n", "<!--\n", "-->\n", "```\r\n", "```", "1. a\n", "   ```\n"}, commonLines...)

// checkMerge checks what must be true of any three texts.
func checkMerge(t *testing.T, common, theirs, mine string) {
	t.Helper()
	fail := func(format string, values ...any) {
		t.Helper()
		t.Errorf("common %q\ntheirs %q\nmine   %q\n"+format, append([]any{common, theirs, mine}, values...)...)
	}
	for _, c := range []struct{ common, theirs, mine, want string }{
		{common, common, mine, mine}, {common, theirs, common, theirs}, {common, mine, mine, mine},
	} {
		if merged, ok := mergeText(c.common, c.theirs, c.mine); !ok || merged != c.want {
			fail("with only one change: got %q, %v, want %q", merged, ok, c.want)
		}
	}
	merged, ok := Text(&common, theirs, mine)
	if !ok {
		return
	}
	inCommon, inTheirs, inMine, inMerged := count(contents(common)), count(contents(theirs)), count(contents(mine)), count(contents(merged))
	for line, times := range inMerged {
		most := inTheirs[line] + inMine[line]
		if line == "" { // One can be put between two additions, and each of the two has a text.
			most += min(len(contents(theirs))-inTheirs[""], len(contents(mine))-inMine[""])
		}
		if times > most {
			fail("%q is there %d times in %q", line, times, merged)
		}
	}
	for line := range inTheirs {
		if added := inTheirs[line] - inCommon[line]; added > 0 && inMerged[line] < added {
			fail("%q of theirs is missing in %q", line, merged)
		}
	}
	for line := range inMine {
		if added := inMine[line] - inCommon[line]; added > 0 && inMerged[line] < added {
			fail("%q of mine is missing in %q", line, merged)
		}
	}
}

func TestRandomTexts(t *testing.T) {
	const indented = "  b"
	flatLines := slices.DeleteFunc(slices.Clone(commonLines), func(line string) bool { return strings.HasPrefix(line, indented) })
	for name, lines := range map[string][]string{"without code": commonLines, "flat": flatLines, "with code": fenceLines} {
		t.Run(name, func(t *testing.T) {
			merges, all := 0, 0
			repeat(t, 6000, func(t *testing.T, random *rand.Rand) {
				line := func() string { return oneOf(random, lines) }
				common := ""
				for range random.IntN(12) {
					common += line()
				}
				theirs, mine := edit(random, common, line), edit(random, common, line)
				if random.IntN(8) == 0 {
					mine = strings.ReplaceAll(withoutLineEnds(mine), "\n", "\r\n")
				}
				checkMerge(t, common, theirs, mine)
				_, ok := Text(&common, theirs, mine)
				all++
				if ok {
					merges++
				}
				if name == "with code" || strings.Contains(theirs+mine, indented) {
					return // The order of two additions can matter: one of them may open a block, or own the other.
				}
				if _, isSameTheOtherWay := Text(&common, mine, theirs); isSameTheOtherWay != ok {
					t.Errorf("a conflict only on one side: %q, %q, %q", common, theirs, mine)
				}
			})
			if merges < all/10 || merges > all*9/10 {
				t.Errorf("%d of %d merged, so this test says little", merges, all)
			}
		})
	}
}

// Saving on Windows changes neither whether there is a conflict, nor the lines of the result.
func TestLineEndsDoNotMatter(t *testing.T) {
	repeat(t, 4000, func(t *testing.T, random *rand.Rand) {
		line := func() string { return strings.TrimRight(oneOf(random, fenceLines), "\r\n") + "\n" }
		common := line() + line() + line() + line() + line()
		theirs, mine := edit(random, common, line), edit(random, common, line)
		merged, ok := Text(&common, theirs, mine)
		onWindows, okOnWindows := Text(&common, theirs, strings.ReplaceAll(mine, "\n", "\r\n"))
		if ok != okOnWindows || withoutLineEnds(merged) != withoutLineEnds(onWindows) {
			t.Errorf("%q, %q, %q: got %q, %v and %q, %v", common, theirs, mine, merged, ok, onWindows, okOnWindows)
		}
	})
}

// If every line is different, there is only one way to compare, and a much simpler rule tells the result.
func TestDifferentLinesAreMergedByASimpleRule(t *testing.T) {
	conflicts := 0
	repeat(t, 6000, func(t *testing.T, random *rand.Rand) {
		number := 0
		line := func() string { number++; return fmt.Sprintf("%d\n", number) }
		common := ""
		for range random.IntN(12) {
			common += line()
		}
		theirs, mine := edit(random, common, line), edit(random, common, line)
		merged, ok := Text(&common, theirs, mine)

		before, theirLines, myLines := contents(common), contents(theirs), contents(mine)
		wantConflict, emptyLines := false, 0
		for _, their := range simpleChanges(before, theirLines) {
			for _, my := range simpleChanges(before, myLines) {
				isRemovedTwice := their.size() == 0 && my.size() == 0
				wantConflict = wantConflict || their.from < my.to && my.from < their.to && !isRemovedTwice
				if their.to == my.to && their.growth() > 0 && my.growth() > 0 {
					emptyLines++
				}
			}
		}
		if ok == wantConflict {
			t.Fatalf("%q, %q, %q: got %q, %v", common, theirs, mine, merged, ok)
		}
		if !ok {
			conflicts++
			return
		}
		lines := contents(merged)
		for position, line := range lines {
			if line == "" {
				emptyLines--
				if position == 0 || position == len(lines)-1 || slices.Contains(myLines, lines[position-1]) || slices.Contains(theirLines, lines[position+1]) {
					t.Errorf("%q, %q, %q: got %q, with an empty line in a wrong place", common, theirs, mine, merged)
				}
			}
		}
		if emptyLines != 0 {
			t.Errorf("%q, %q, %q: got %q, %d empty lines are missing", common, theirs, mine, merged, emptyLines)
		}
		for name, side := range map[string][]string{"theirs": theirLines, "mine": myLines} {
			isInBoth := func(line string) bool { return slices.Contains(side, line) }
			if got, want := only(lines, isInBoth), only(side, func(line string) bool { return slices.Contains(lines, line) }); !slices.Equal(got, want) {
				t.Errorf("%q, %q, %q: got %q, in another order than %s", common, theirs, mine, merged, name)
			}
		}
		for _, line := range slices.Concat(before, theirLines, myLines) {
			isWanted := slices.Contains(theirLines, line) && slices.Contains(myLines, line) || !slices.Contains(before, line)
			if slices.Contains(lines, line) != isWanted {
				t.Errorf("%q, %q, %q: got %q, wrong for %q", common, theirs, mine, merged, line)
			}
		}
	})
	if conflicts == 0 {
		t.Error("no conflict, so this test says little")
	}
}

func only(lines []string, isWanted func(string) bool) (kept []string) {
	for _, line := range lines {
		if isWanted(line) {
			kept = append(kept, line)
		}
	}
	return kept
}

func simpleChanges(common, other []string) (found []change) {
	from, start := 0, 0
	for position := 0; position <= len(common); position++ {
		end := len(other)
		if position < len(common) {
			if end = slices.Index(other, common[position]); end < 0 {
				continue
			}
		}
		if position > from || end > start {
			found = append(found, change{from, position, start, end})
		}
		from, start = position+1, end+1
	}
	return found
}

// The number of differences must be the smallest possible, or a small change could look like a conflict.
func TestChangesAreTheFewestPossible(t *testing.T) {
	repeat(t, 6000, func(t *testing.T, random *rand.Rand) {
		kinds := int32(1 + random.IntN(5))
		some := func() (keys []int32) {
			for range random.IntN(30) {
				keys = append(keys, random.Int32N(kinds))
			}
			return keys
		}
		common, other := some(), some()
		found, ok := changes(common, other, int(kinds))
		if !ok {
			t.Fatal("over the limit")
		}
		var rebuilt []int32
		position, differences := 0, 0
		for _, change := range found {
			rebuilt = append(append(rebuilt, common[position:change.from]...), other[change.start:change.end]...)
			position = change.to
			differences += change.to - change.from + change.size()
		}
		rebuilt = append(rebuilt, common[position:]...)
		fewest := len(common) + len(other) - 2*longestShared(common, other)
		if !slices.Equal(rebuilt, other) || differences != fewest {
			t.Errorf("%v and %v: %d differences, not %d, in %v", common, other, differences, fewest, found)
		}
	})
}

func longestShared(first, second []int32) int {
	table := make([][]int, len(first)+1)
	for row := range table {
		table[row] = make([]int, len(second)+1)
		for column := 1; row > 0 && column <= len(second); column++ {
			table[row][column] = max(table[row-1][column], table[row][column-1])
			if first[row-1] == second[column-1] {
				table[row][column] = table[row-1][column-1] + 1
			}
		}
	}
	return table[len(first)][len(second)]
}

// The parser of the library, without any change, must see the same blocks.
func TestCodeBlocksAreThoseOfTheParser(t *testing.T) {
	repeat(t, 6000, func(t *testing.T, random *rand.Rand) {
		body := ""
		for range random.IntN(14) {
			body += oneOf(random, fenceLines)
		}
		checkBlocks(t, body)
	})
}

func checkBlocks(t *testing.T, body string) {
	t.Helper()
	found, ok := codeBlocks(body)
	if !ok {
		t.Fatalf("too much in lists: %q", body)
	}
	position := 0
	document := goldmark.DefaultParser().Parse(text.NewReader([]byte(body)))
	err := ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || node.Kind() != ast.KindFencedCodeBlock {
			return ast.WalkContinue, nil
		}
		if position == len(found) {
			t.Fatalf("a block is missing in %v of %q", found, body)
		}
		block := found[position]
		position++
		lines := node.Lines()
		first := body[block.start:endOfLine(body, block.start)]
		isWhole := hasFence(first) && (block.end == len(body) || body[block.end-1] == '\n') && (position == 1 || found[position-2].end <= block.start)
		if lines.Len() > 0 {
			isWhole = isWhole && lines.At(0).Start >= block.start+len(first) && lines.At(lines.Len()-1).Stop <= block.end
			after := body[lines.At(lines.Len()-1).Stop:block.end] // Nothing, or the line with the closing fence.
			isWhole = isWhole && (after == "" || hasFence(after)) && strings.Count(withoutLineEnds(after), "\n") == 0
		}
		if !isWhole {
			t.Errorf("block %v is wrong in %q", block, body)
		}
		return ast.WalkContinue, nil
	})
	if err != nil || position != len(found) {
		t.Errorf("%d blocks instead of %d in %q", len(found), position, body)
	}
}

func FuzzText(f *testing.F) {
	for _, c := range textCases {
		f.Add(c.common, c.theirs, c.mine)
	}
	f.Add("a\xff\r\r\n\x00", "a\xff\r\n\x00", "\r")
	f.Add("0", "a\n\r", "0\n0")
	f.Add("```\n- ```\n>", "\t```\n", "- \t~~~\n\t\t~~~")
	f.Fuzz(func(t *testing.T, common, theirs, mine string) {
		checkMerge(t, common, theirs, mine)
	})
}
