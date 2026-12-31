package notes

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// ordinaryPieces are what people write, whole. Random sequences of them give ordinary notes, with some mistakes.
var ordinaryPieces = []string{
	"word ", "Été ", "a", " ", " ", "\n", "\n", "\n\n", "\n\n", "# ", "\n## ", "\n- ", "\n  - ", "\n    ", "\n1. ", "\n> ", "\n>> ", "\n---\n", "\n===\n",
	"\n```\n", "\n~~~ go\n", "\n\t", "\r\n", "  \n", "\\\n",
	"#tag", "#other-tag ", " #é/b", "[[Plan]]", "[[Plan#part|text]]", "![[Plan]]", "[[Plan [draft]]]", "[[", "]]", "[[A|", "|",
	"[", "]", "![", "](", "](u)", "](http://x.org/a#b \"title\")", "](<a b#c> 'x')", "](u (t))", "][ref]", "][]", "[ref]", "[ref]: http://x.org/#d\n", "\n\n[ref]: <u> \"t\"\n",
	"(", ")", "\"", "'", "`", "``", "`#code`", "`` ` [[Code]] ``", "\\", "\\[", "\\#", "\\`", "*", "**", "_", "~", "&amp;", "&#35;", "C#", "!", ":", ".", "/", "-", "=",
	"<b>", "</b>", "<a href=\"#x\" title='[[A]]'>", "<br/>", "<!-- #c [[B]] -->", "<!--", "-->", "<?", "?>", "<http://x.org/#e>", "<", ">", "\n<div>\n", "\n</div>\n",
	"http://x.org/a#b", "http://x.org/?q=#b ", "www.example.org/?#c", "https://x.org:80/(a)#d.", "ftp://x.org",
}

// libraryIsWrong finds three things that the library does not read as CommonMark says: a backslash before a space can change
// what comes much later, an address in < > can hold another <, and the library loses a line that starts with what could be the title
// of the definition before it, if another definition follows on that line.
var libraryIsWrong = regexp.MustCompile(`\\ |[(:]\s*<[^>]*<|` +
	`\[[^\[\]]+\]:\s*(?:<[^>\n]*>|\S+)[ \t\r]*\n[ \t>]*` + // A definition, and the end of its line.
	`(?:"(?:[^"\n]|\n[^"\n])*\n?"|'(?:[^'\n]|\n[^'\n])*\n?'|\((?:[^)\n]|\n[^)\n])*\n?\))[ \t]*` + // What could be its title.
	`\[[^\[\]]+\]:\s*(?:<[^>\n]*>|\S+)[ \t\r]*(?:$|[\n"'(])`)

// The reader of this package must agree with the library, which is slow but has all its rules, on ordinary notes.
func TestMarkdownIsReadLikeTheLibrary(t *testing.T) {
	count := 40_000
	if isFullGate() {
		count = 1_000_000
	}
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 0))
	links, tags := 0, 0
	for range count {
		body := ""
		for range 1 + random.IntN(14) {
			body += ordinaryPieces[random.IntN(len(ordinaryPieces))]
		}
		if libraryIsWrong.MatchString(body) {
			continue
		}
		got, want := parseMarkdown(body), parseWithLibrary(body)
		if !slices.Equal(got.links, want.links) || !slices.Equal(got.tags, want.tags) {
			t.Fatalf("%q: got %+v, the library finds %+v", body, got, want)
		}
		links, tags = links+len(got.links), tags+len(got.tags)
	}
	t.Logf("%d notes, %d links, %d tags", count, links, tags)
}

func repeated(piece string) func(int) string {
	return func(size int) string { return strings.Repeat(piece, size/len(piece)) }
}

func nested(opening, closing string) func(int) string {
	return func(size int) string {
		depth := size / (len(opening) + len(closing))
		return strings.Repeat(opening, depth) + strings.Repeat(closing, depth)
	}
}

// before puts one text in front of many copies of another.
func before(first func(int) string, piece string) func(int) string {
	return func(size int) string { return first(size/2) + repeated(piece)(size/2) }
}

// growing joins pieces that get longer and longer.
func growing(piece func(length int) string) func(int) string {
	return func(size int) string {
		var text strings.Builder
		for length := 1; text.Len() < size; length++ {
			text.WriteString(piece(length))
		}
		return text.String()
	}
}

var hostileTexts = map[string]func(size int) string{
	"nested [ ]": nested("[", "]"), "nested [[ ]]": nested("[[", "]]"), "nested ](b)": nested("[", "](b)"), "nested ![ ](b)": nested("![", "](b)"),
	"[[ then one ]]":     func(size int) string { return repeated("[[a")(size) + "]]" },
	"[ then many ](":     before(repeated("["), "]("),
	"nested *_":          nested("*_", "_*"),
	"growing backticks":  growing(func(length int) string { return strings.Repeat("`", length) + "a" }),
	"growing indent":     growing(func(length int) string { return strings.Repeat("  ", length) + "- a\n" }),
	"deep list, blank":   before(func(size int) string { return repeated("- ")(size) + "a\n" }, "\n"),
	"deep list, lines":   before(func(size int) string { return repeated("- ")(min(size, 2000)) + "a\n" }, "a\n"),
	"deep quote, lines":  before(func(size int) string { return repeated("> ")(size) + "a\n" }, "> a\n"),
	"list, then blanks":  before(func(int) string { return strings.Repeat("- ", deepestNesting) + "a\n" }, "\n"),
	"quoted lines":       repeated(strings.Repeat(">", 200) + "a\n"),
	"definitions, used":  func(size int) string { return repeated("[a]: b\n")(size/2) + "\n" + repeated("[a]")(size/2) },
	"definition, titles": repeated("[a]: b\n\"x\n"),
	"long host":          repeated("http://" + strings.Repeat("a", 260) + " "),
	"long name":          repeated("[" + strings.Repeat("a", 998) + "]"),
	"spaces in a tag":    func(size int) string { return "<a" + strings.Repeat(" ", size) },
	"one long word":      repeated("a"),
}

func init() {
	for _, piece := range []string{
		"[", "[[", "[[a", "[[a ]] ", "[[a|", "[[a]] ", "![[", "]", "![", "[a](", "[a](b", "[a](<", "[a](b \"", "[a](b (", "[a](b 'c\" ", "![a](", "[a][", "[a]:", "[a]: b\n",
		"[a]: b (\n", "[a](b)", "[a\n", "[a](\n", "[[a\n", "<", "<a ", "<a b=\"", "<a b='c\" ", "<a\n", "<!--", "<!A ", "<?", "<![CDATA[", "<div>\n", "<ab:", "<a>", "</a", "<a/", ">", "> ", ">\n",
		"**a_", "*a**b", "a*", "*a ", "_", "_a *", "`", "`a``", "\\", "\\`", "~~~\n", "```a\n", "- ", "- a\n", "-\n", "1. ", "* * *\n", "+ +", "# a\n", "a\n===\n", "a\n", "a\n\n", "\n", " ", "\t", "\r",
		"http://a", "http://a. ", "http://a.b/ ", "http: ", "www.", "www.a.", "a@", "a@b.c ", "a.", "#a ", "#a/", "#a*", "#a", "#", "# ", "&amp;", "&a", "|a", "(", "\x00", "é", "attachment:",
	} {
		hostileTexts["repeated "+piece] = repeated(piece)
	}
}

// timeToRead returns the best of a few times, because other programs run too.
func timeToRead(read func()) time.Duration {
	best := time.Hour
	for range 2 {
		started := time.Now()
		read()
		best = min(best, time.Since(started))
	}
	return best
}

// Anyone who may add text can write these. The time to read them must grow in step with their length.
func TestHostileMarkdownIsReadInStepWithItsLength(t *testing.T) {
	requireReadInStep(t, hostileTexts, func(body string) func() { return func() { parseMarkdown(body) } })
}

// requireReadInStep reads each text in two sizes. What prepare does with a text does not count.
func requireReadInStep(t *testing.T, texts map[string]func(size int) string, prepare func(text string) (read func())) {
	t.Helper()
	const small, large = 20_000, 8 * 20_000 // For short texts, some regular expressions of the library work in a faster way.
	const mostPerByte = 10 * time.Microsecond
	for name, text := range texts {
		first := timeToRead(prepare(text(small)))
		if first > small*mostPerByte {
			t.Errorf("%q: %v for %d KB", name, first, small/1000)
			continue // The large one could take minutes.
		}
		second := timeToRead(prepare(text(large)))
		for retry := 0; retry < 5 && second > 32*first; retry++ { // Another program may have taken the processor.
			second = min(second, timeToRead(prepare(text(large))))
		}
		// Growth with the square of the length would give 64 times.
		if second > large*mostPerByte || second > 10*time.Millisecond && second > 32*first {
			t.Errorf("%q: %v for %d KB, but %v for %d KB", name, first, small/1000, second, large/1000)
		}
	}
}

func FuzzMarkdown(f *testing.F) {
	for _, piece := range ordinaryPieces {
		f.Add(piece)
	}
	for _, text := range hostileTexts {
		f.Add(text(60))
	}
	f.Fuzz(func(t *testing.T, body string) {
		if !utf8.ValidString(body) {
			t.Skip()
		}
		started := time.Now()
		found := parseMarkdown(body)
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Errorf("%d bytes took %v", len(body), elapsed)
		}
		for _, link := range found.links {
			if link.target == "" || !strings.Contains(body, link.target) {
				t.Errorf("a link to %q, which is not in the text", link.target)
			}
		}
		for _, tag := range found.tags {
			if tag == "" {
				t.Error("an empty tag")
			}
		}
	})
}
