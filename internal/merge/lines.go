package merge

import (
	"reflect"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// document is a text divided into units: its lines, but each fenced code block is one unit, because it can hold a drawing
// that a merge line by line would break.
type document struct {
	text   string
	starts []int // Of each unit, and the length of the text at the end.
	// keys are equal for units that are equal without their line ends.
	keys []int32
}

// unit returns the bytes of a unit, with its line end.
func (d document) unit(position int) string { return d.units(position, position+1) }

func (d document) units(start, end int) string { return d.text[d.starts[start]:d.starts[end]] }

// part is some units of a document.
type part struct {
	document
	start, end int
}

// owns tells whether what is added after this part belongs to one of its units. The first line with text decides. If that one
// is an underline, it is no heading here, because its text is not above it any more.
func (p part) owns(added part) bool {
	first := lineKind{isEmpty: true}
	for position := added.start; position < added.end && first.isEmpty; position++ {
		first = kindOf(added.unit(position))
	}
	for position := p.start; position < p.end; position++ {
		if p.kindOf(position).owns(first) {
			return true
		}
	}
	return false
}

// kindOf also finds the line below a heading that is written with "===" or "---". Without a text above it, such a line is a
// divider, an empty item or text.
func (d document) kindOf(position int) lineKind {
	kind := kindOf(d.unit(position))
	if level := underlineLevel(d.unit(position)); level != noHeading && position > 0 && canBeUnderlined(d.unit(position-1)) {
		kind.headingLevel = level
	}
	return kind
}

// definitions returns the key of the first line that defines each name of a link or a footnote.
func (d document) definitions() map[string]int32 {
	if !strings.Contains(d.text, "]:") {
		return nil
	}
	found := map[string]int32{}
	for position, key := range d.keys {
		if name := definedName(d.unit(position)); name != "" {
			if _, isKnown := found[name]; !isKnown {
				found[name] = key
			}
		}
	}
	return found
}

// numbering gives equal units the same number in all versions of a text.
type numbering map[string]int32

func (n numbering) of(unit string) int32 {
	key, isKnown := n[unit]
	if !isKnown {
		key = int32(len(n))
		n[unit] = key
	}
	return key
}

// read returns false if finding the code blocks takes too long.
func (n numbering) read(content string) (document, bool) {
	read := document{text: content}
	blocks, ok := codeBlocks(content)
	if !ok {
		return document{}, false
	}
	for start := 0; start < len(content); {
		end := endOfLine(content, start)
		if len(blocks) > 0 && blocks[0].start < end {
			end = blocks[0].end
			blocks = blocks[1:]
		}
		read.starts = append(read.starts, start)
		read.keys = append(read.keys, n.of(withoutLineEnds(content[start:end])))
		start = end
	}
	read.starts = append(read.starts, len(content))
	return read, true
}

func endOfLine(content string, start int) int {
	if length := strings.IndexByte(content[start:], '\n'); length >= 0 {
		return start + length + 1
	}
	return len(content)
}

// lineEnd returns the line end of the last line: LF, CRLF or nothing.
func lineEnd(lines string) string {
	switch {
	case strings.HasSuffix(lines, "\r\n"):
		return "\r\n"
	case strings.HasSuffix(lines, "\n"):
		return "\n"
	}
	return ""
}

// withoutLineEnds makes texts equal that differ only in their line ends, or in the line end after the last line.
func withoutLineEnds(lines string) string {
	return strings.ReplaceAll(strings.TrimSuffix(lines, lineEnd(lines)), "\r\n", "\n")
}

func hasFence(content string) bool {
	return strings.Contains(content, "```") || strings.Contains(content, "~~~")
}

// span is a part of a text. A block starts anywhere in its first line, such as after "- ", and ends with a whole line.
type span struct{ start, end int }

// codeBlocks finds the fenced code blocks, from the first to the last. A block that is never closed ends with the list item or
// the quote around it, or else with the text. It returns false if the text has too much in lists and quotes.
func codeBlocks(content string) ([]span, bool) {
	if !hasFence(content) { // Most notes.
		return nil, true
	}
	found := &search{}
	context := parser.NewContext()
	context.Set(searchKey, found)
	blockParser.Parse(text.NewReader([]byte(content)), parser.WithContext(context))
	for position := range found.blocks {
		block := &found.blocks[position]
		block.end = endOfLine(content, max(block.end-1, block.start))
	}
	return found.blocks, found.nestedLines <= maxNestedLines
}

// maxNestedLines is the most lines in lists and quotes in which code blocks are looked for. A line counts once for each list
// and quote around it. Those are what takes the parser long and needs memory, unlike long drawings.
const maxNestedLines = 250_000

// search is what the parsers below note.
type search struct {
	blocks      []span
	nestedLines int
}

var searchKey = parser.NewContextKey()

func searchIn(context parser.Context) *search { return context.Get(searchKey).(*search) }

// blockParser divides a note as internal/notes does, so that both agree on what is code. It does not read the text of
// paragraphs, which has no code blocks.
var blockParser = parser.NewParser(parser.WithBlockParsers(blockParsers()...))

func blockParsers() []util.PrioritizedValue {
	parsers := parser.DefaultBlockParsers()
	for position, entry := range parsers {
		inner := entry.Value.(parser.BlockParser)
		switch reflect.TypeOf(entry.Value) {
		case reflect.TypeOf(parser.NewListParser()), reflect.TypeOf(parser.NewBlockquoteParser()):
			parsers[position].Value = limitedParser{inner}
		case reflect.TypeOf(parser.NewFencedCodeBlockParser()):
			parsers[position].Value = fenceParser{inner}
		}
	}
	return parsers
}

// deepestNesting must be that of internal/notes, which says why there is a limit.
const deepestNesting = 20

// limitedParser reads a list or a quote. Over the limit there are none any more, so the parser is soon done.
type limitedParser struct{ parser.BlockParser }

func (p limitedParser) Open(parent ast.Node, reader text.Reader, context parser.Context) (ast.Node, parser.State) {
	const blocksPerLevel = 2 // A list and its item.
	search := searchIn(context)
	if len(context.OpenedBlocks()) >= deepestNesting*blocksPerLevel || search.nestedLines > maxNestedLines {
		return nil, parser.NoChildren
	}
	node, state := p.BlockParser.Open(parent, reader, context)
	if node != nil {
		search.nestedLines++
	}
	return node, state
}

func (p limitedParser) Continue(node ast.Node, reader text.Reader, context parser.Context) parser.State {
	search := searchIn(context)
	search.nestedLines++
	if search.nestedLines > maxNestedLines {
		return parser.Close
	}
	return p.BlockParser.Continue(node, reader, context)
}

// fenceParser notes where each code block starts and ends, which the finished tree does not tell for the lines with the fences.
type fenceParser struct{ parser.BlockParser }

func (p fenceParser) Open(parent ast.Node, reader text.Reader, context parser.Context) (ast.Node, parser.State) {
	_, line := reader.PeekLine()
	node, state := p.BlockParser.Open(parent, reader, context)
	if node != nil {
		search := searchIn(context)
		search.blocks = append(search.blocks, span{line.Start, line.Stop})
	}
	return node, state
}

func (p fenceParser) Continue(node ast.Node, reader text.Reader, context parser.Context) parser.State {
	_, line := reader.PeekLine()
	blocks := searchIn(context).blocks
	blocks[len(blocks)-1].end = line.Stop
	return p.BlockParser.Continue(node, reader, context)
}
