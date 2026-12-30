package merge

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// version is a text of which every line is one of a few, so that comparing it has many equally good ways.
func version(lines int, line func(position int) string) string {
	var text strings.Builder
	for position := range lines {
		text.WriteString(line(position))
		text.WriteByte('\n')
	}
	return text.String()
}

func limitFor(linesTogether int) int { return min(maxDifferences, maxComparisons/linesTogether) }

// hostilePairs are a common version and a changed one. Anyone who may write notes can write these.
var hostilePairs = map[string]func(random *rand.Rand, lines int) (common, changed string){
	"equal lines": func(_ *rand.Rand, lines int) (string, string) {
		return strings.Repeat("a\n", lines), strings.Repeat("a\n", lines/2)
	},
	"two kinds of lines": func(random *rand.Rand, lines int) (string, string) {
		line := func(int) string { return string(rune('a' + random.IntN(2))) }
		return version(lines, line), version(lines, line)
	},
	"fifty kinds of lines": func(random *rand.Rand, lines int) (string, string) {
		line := func(int) string { return fmt.Sprint(random.IntN(50)) }
		return version(lines, line), version(lines, line)
	},
	// Just under the limit, and nearly every path can be followed very far.
	"equal lines with others between": func(random *rand.Rand, lines int) (string, string) {
		line := func(int) string {
			if random.IntN(lines) < limitFor(2*lines)*45/100 {
				return "b"
			}
			return "a"
		}
		return version(lines, line), version(lines, line)
	},
	"two lines that alternate, with gaps": func(random *rand.Rand, lines int) (string, string) {
		shift := 0
		line := func(position int) string {
			if random.IntN(lines) < limitFor(2*lines)*45/100 {
				shift++
			}
			return string(rune('a' + (position+shift)%2))
		}
		return version(lines, line), version(lines, line)
	},
	"the order turned around": func(_ *rand.Rand, lines int) (string, string) {
		return version(lines, func(position int) string { return fmt.Sprint(position) }),
			version(lines, func(position int) string { return fmt.Sprint(lines - position) })
	},
	"the halves exchanged": func(_ *rand.Rand, lines int) (string, string) {
		return version(lines, func(position int) string { return fmt.Sprint(position) }),
			version(lines, func(position int) string { return fmt.Sprint((position + lines/2) % lines) })
	},
	"every line new": func(_ *rand.Rand, lines int) (string, string) {
		return version(lines, func(position int) string { return fmt.Sprint(position) }),
			version(lines, func(position int) string { return fmt.Sprint("new ", position) })
	},
	"many blocks": func(_ *rand.Rand, lines int) (string, string) {
		block := "```\na\n```\nb\n"
		return strings.Repeat(block, lines/4), strings.Repeat(block, lines/4-1) + "c\n"
	},
	"a block after many items": func(_ *rand.Rand, lines int) (string, string) {
		return strings.Repeat("- a\n", lines-3) + "```\na\n```\n", strings.Repeat("- a\n", lines-3) + "```\nb\n```\n"
	},
	"blocks in deep lists": func(_ *rand.Rand, lines int) (string, string) {
		text := strings.Repeat("- ", 30) + "```\n" + strings.Repeat("\n", lines-2)
		return text + "a\n", text + "b\n"
	},
}

// mostSteps follows from the algorithm. There are at most as many paths as differences, and each looks at every line at most
// once. All the smaller problems together need as much again.
func mostSteps(lines int) int { return 2*maxDifferences*lines + maxDifferences*maxDifferences }

// tooDifferent are the pairs over the limit.
var tooDifferent = []string{"two kinds of lines", "fifty kinds of lines", "the order turned around", "the halves exchanged"}

func TestHostileTextsTakeLimitedStepsAndMemory(t *testing.T) {
	for name, pair := range hostilePairs {
		common, changed := pair(rand.New(rand.NewPCG(1, 2)), 40_000)
		numbers := numbering{}
		before, _ := numbers.read(common)
		after, _ := numbers.read(changed)
		c := newComparison(before.keys, after.keys, len(numbers))
		if ok := c.compare(); ok == slices.Contains(tooDifferent, name) {
			t.Errorf("%s: compared: %v", name, ok)
		}
		if limit := mostSteps(min(len(before.keys), len(after.keys))); c.steps > limit {
			t.Errorf("%s: %d steps, more than %d", name, c.steps, limit)
		}

		var start, end runtime.MemStats
		runtime.ReadMemStats(&start)
		mergeText(common, changed, common+"mine\n")
		runtime.ReadMemStats(&end)
		const mostPerLine = 5000 // Bytes in all, most of them only for a short time, in the Markdown parser.
		if used := (end.TotalAlloc - start.TotalAlloc) / 40_000; used > mostPerLine {
			t.Errorf("%s: %d bytes for each line", name, used)
		}
	}
}

// A list or a quote costs the parser much more than a drawing of the same length.
func TestLongListsAroundCodeAreLimited(t *testing.T) {
	const depth, largest = 8, 10 << 20
	block := "\n```\na\n```\n"
	line := strings.Repeat("- ", depth) + "a\n"
	for _, c := range []struct {
		name, common string
		ok           bool
	}{
		{"deep lists", strings.Repeat(line, maxNestedLines/depth/2) + block, true},
		{"too many deep lists", strings.Repeat(line, largest/len(line)-10) + block, false},
		{"the same in quotes", strings.Repeat(strings.ReplaceAll(line, "-", ">"), largest/len(line)-10) + block, false},
		{"empty lines in deep lists", line + strings.Repeat("\n", largest-100) + block, false},
		{"without code", strings.Repeat(line, largest/len(line)-10), true},
		{"a drawing of 500,000 lines", drawingOf(strings.Repeat("    \"x\": 123.456,\n", 500_000)), true},
	} {
		var start, end runtime.MemStats
		runtime.ReadMemStats(&start)
		merged, ok := mergeText("a\n"+c.common, "b\n"+c.common, "a\n"+c.common+"c\n")
		runtime.ReadMemStats(&end)
		if ok != c.ok || ok && merged != "b\n"+c.common+"c\n" {
			t.Errorf("%s: merged: %v", c.name, ok)
		}
		const most = 1200 // For at most four readings, most of it only for a short time.
		if used := (end.TotalAlloc - start.TotalAlloc) >> 20; used > most {
			t.Errorf("%s: %d MB", c.name, used)
		}
	}
}

// A fixed size below the limit of differences, which must not become smaller by accident.
func TestATableSortedAgainIsMerged(t *testing.T) {
	const rows = 2000
	order := rand.New(rand.NewPCG(1, 2)).Perm(rows)
	common := version(rows, func(position int) string { return fmt.Sprint("| ", order[position], " |") })
	sorted := version(rows, func(position int) string { return fmt.Sprint("| ", position, " |") })
	if merged, ok := Text(&common, sorted, "note\n\n"+common); !ok || merged != "note\n\n"+sorted {
		t.Errorf("merged: %v", ok)
	}
}

// Each difference can cost another look at every line, so a very long text may have fewer of them.
func TestLongTextsMayHaveFewerDifferences(t *testing.T) {
	const moved = 2000
	for lines, want := range map[int]bool{10_000: true, 400_000: false} {
		common := version(lines, func(position int) string { return fmt.Sprint(position) })
		cut := len(version(moved, func(position int) string { return fmt.Sprint(position) }))
		if _, ok := mergeText(common, common[cut:]+common[:cut], "mine\n"+common); ok != want {
			t.Errorf("%d lines: merged: %v", lines, ok)
		}
	}
}

// A line is read once and not again for each line of the other side. These take well under a second, and over a minute otherwise.
func TestALongLineIsReadOnce(t *testing.T) {
	const most = 10 * time.Second
	lines := version(40_000, func(position int) string { return fmt.Sprint("x", position) })
	long := strings.Repeat("#", 800_000) + "\n"
	for _, c := range []struct{ name, common, theirs, mine, merged string }{
		{"added after removed lines", "a\n" + lines, "a\n", "a\n" + lines + long, "a\n" + long},
		{"added where theirs adds lines", "a\n", "a\n" + lines, "a\n" + long, "a\n" + lines + "\n" + long},
		{"added by theirs, with a heading, where I add lines", "a\n", "a\n" + long + "# T\n", "a\n" + lines, conflicting},
	} {
		started := time.Now()
		merged, ok := Text(&c.common, c.theirs, c.mine)
		if elapsed := time.Since(started); elapsed > most {
			t.Errorf("%s: %v", c.name, elapsed)
		}
		if !ok {
			merged = conflicting
		}
		if merged != c.merged {
			t.Errorf("%s: merged: %v, or in the wrong order", c.name, ok)
		}
	}
}

// The largest texts that a note can have. The times are only printed, because they depend on the computer.
func TestLargestTexts(t *testing.T) {
	if !isFullGate() {
		t.Skip("only in the full gate")
	}
	const lines, size = 500_000, 10 << 20
	measure := func(name, common, theirs, mine string) {
		runtime.GC()
		var peak, before runtime.MemStats
		runtime.ReadMemStats(&before)
		done, highest := make(chan bool), make(chan uint64)
		go func() {
			most := uint64(0)
			for {
				runtime.ReadMemStats(&peak)
				most = max(most, peak.HeapInuse)
				select {
				case <-done:
					highest <- most
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
		}()
		started := time.Now()
		_, ok := mergeText(common, theirs, mine)
		elapsed := time.Since(started)
		done <- true
		numbers := numbering{}
		first, _ := numbers.read(common)
		second, _ := numbers.read(theirs)
		c := newComparison(first.keys, second.keys, len(numbers))
		c.compare()
		t.Logf("%-38s merged %-5v %8v, %4d MB more, %6.2f billion steps", name, ok, elapsed.Round(time.Millisecond),
			(<-highest-before.HeapInuse)>>20, float64(c.steps)/1e9)
	}
	for name, pair := range hostilePairs {
		common, changed := pair(rand.New(rand.NewPCG(1, 2)), lines)
		measure(name, common, changed, common+"mine\n")
	}
	random := rand.New(rand.NewPCG(3, 4))
	ordinary := version(lines, func(int) string { return fmt.Sprintf("%020x", random.Uint64())[1:] })
	middle := len(ordinary) / 2
	measure("ordinary lines, 10 MB", ordinary, "theirs\n"+ordinary, ordinary[:middle]+"mine\n"+ordinary[middle:])
	measure("one line of 10 MB", strings.Repeat("a", size), strings.Repeat("a", size-1)+"b", strings.Repeat("a", size-1)+"c")
	const depth = 8
	nested := maxNestedLines / (depth + 1) * 99 / 100
	headings := func() string {
		_, text := hostilePairs["two lines that alternate, with gaps"](random, lines-nested-10)
		return strings.Repeat(strings.Repeat("- ", depth)+"a\n", nested) + "\n# " + strings.ReplaceAll(text, "\n", "\n# ") + "\n" + drawingOf("a\n")
	}
	before, after := headings(), headings()
	measure("headings after deep lists", before, "theirs\n"+after, after+"mine\n")
	measure("one drawing of 10 MB", "a\n"+drawingOf(ordinary), "b\n"+drawingOf(ordinary), "a\n"+drawingOf(ordinary)+"mine\n")
}

func drawingOf(content string) string { return "```\n" + content + "```\n" }
