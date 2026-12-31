package notes

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"golang.org/x/text/unicode/norm"
)

// markdown is what knoten finds in the body of a note. It only reads the body, never writes it.
type markdown struct {
	links []noteLink
	tags  []string // Sorted, each once.
}

// noteLink is a [[link]] as written.
type noteLink struct {
	target  string
	heading string
	label   string
}

// blockParser follows CommonMark to divide a note into paragraphs, headings, lists, code and so on. The text inside them is
// for inlineReader: the library's own rules for it take far too long on some hostile texts.
var blockParser = parser.NewParser(
	parser.WithBlockParsers(shallowBlockParsers()...),
	parser.WithParagraphTransformers(util.Prioritized(definitionRemover{}, 100)))

// deepestNesting is how many lists can be inside each other, or twice as many quotes. Deeper ones are read as text. Each
// blank line costs time for each open list, so without a limit a text of "- " and blank lines would take very long.
const deepestNesting = 20

func shallowBlockParsers() []util.PrioritizedValue {
	parsers := parser.DefaultBlockParsers()
	for position, entry := range parsers {
		switch reflect.TypeOf(entry.Value) {
		case reflect.TypeOf(parser.NewListParser()), reflect.TypeOf(parser.NewBlockquoteParser()):
			parsers[position].Value = shallowParser{entry.Value.(parser.BlockParser)}
		}
	}
	return parsers
}

// shallowParser is the parser of a block that holds others, with a limit to the nesting.
type shallowParser struct{ parser.BlockParser }

func (p shallowParser) Open(parent ast.Node, reader text.Reader, context parser.Context) (ast.Node, parser.State) {
	const blocksPerLevel = 2 // A list and its item.
	if len(context.OpenedBlocks()) >= deepestNesting*blocksPerLevel {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, reader, context)
}

var definitionsKey = parser.NewContextKey()

// definitionRemover takes the lines [name]: address from the start of a paragraph and keeps their names. The library's own
// one copies the rest of the paragraph for each of them.
type definitionRemover struct{}

func (definitionRemover) Transform(paragraph *ast.Paragraph, reader text.Reader, context parser.Context) {
	definitions := context.Get(definitionsKey).(map[string]bool)
	lines := paragraph.Lines()
	content := lines.Value(reader.Source())
	rest := content
	for {
		name, length := readDefinition(rest)
		if length == 0 {
			break
		}
		definitions[util.ToLinkReference(name)] = true
		rest = rest[length:]
	}
	if len(rest) == len(content) {
		return
	}
	parent := paragraph.Parent()
	parent.InsertBefore(parent, paragraph, ast.NewLinkReferenceDefinition(nil, nil, nil)) // A list item must not look empty.
	if len(rest) == 0 {
		parent.RemoveChild(parent, paragraph)
		return
	}
	removed := content[:len(content)-len(rest)]
	lines.SetSliced(bytes.Count(removed, []byte("\n")), lines.Len())
}

func parseMarkdown(body string) markdown {
	source := []byte(body)
	definitions := map[string]bool{}
	context := parser.NewContext()
	context.Set(definitionsKey, definitions)
	document := blockParser.Parse(text.NewReader(source), parser.WithContext(context))
	var found markdown
	ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && node.Type() == ast.TypeBlock && !node.IsRaw() && node.Lines().Len() > 0 {
			reader := inlineReader{text: node.Lines().Value(source), definitions: definitions, found: &found,
				countTags: node.Kind() != ast.KindHeading}
			reader.read()
		}
		return ast.WalkContinue, nil
	})
	slices.Sort(found.tags)
	found.tags = slices.Compact(found.tags)
	return found
}

// linksInText finds the links in a text that is not Markdown, so nothing hides them.
func linksInText(text string) (found []noteLink) {
	const start = "[["
	rest := []byte(text)
	for {
		position := bytes.Index(rest, []byte(start))
		if position < 0 {
			return found
		}
		link, length := readNoteLink(rest[position:]) // It stops at the next [[, so no part of the text is read again and again.
		if link.target != "" {
			found = append(found, link)
		}
		rest = rest[position+max(length, 1):]
	}
}

// cleanTag gives a tag the form in which it is stored and compared.
func cleanTag(tag string) string {
	return norm.NFC.String(strings.ToLower(norm.NFC.String(tag)))
}

// isLetterOrDigit accepts combining marks, without which many alphabets cannot be written.
func isLetterOrDigit(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// attachmentHashes finds every attachment:<hash> in a body or in properties, even inside code or HTML. An attachment
// that is mentioned in any way must not be removed as unused.
func attachmentHashes(content Content) (hashes []string) {
	const mark, hashLength = "attachment:", 64
	for _, text := range []string{content.Body, content.Properties.String()} {
		for {
			colon := strings.IndexByte(text, ':')
			if colon < 0 {
				break
			}
			before, after := text[:colon+1], text[colon+1:]
			text = after
			if len(before) < len(mark) || !strings.EqualFold(before[len(before)-len(mark):], mark) || len(after) < hashLength {
				continue
			}
			hash := strings.ToLower(after[:hashLength])
			if strings.Trim(hash, "0123456789abcdef") == "" {
				hashes = append(hashes, hash)
			}
		}
	}
	slices.Sort(hashes)
	return slices.Compact(hashes)
}
