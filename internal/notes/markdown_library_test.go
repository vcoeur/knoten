package notes

import (
	"bytes"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// parseWithLibrary finds links and tags with all the rules of the Markdown library. It is too slow for hostile text, but it
// is a second opinion on ordinary text, to compare parseMarkdown with.
func parseWithLibrary(body string) markdown {
	var found markdown
	source := []byte(body)
	ast.Walk(libraryParser.Parse(text.NewReader(source)), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := node.(type) {
		case *libraryLinkNode:
			if node.link.target != "" { // [[#heading]] stays inside the note.
				found.links = append(found.links, node.link)
			}
		case *libraryTagNode:
			if !isInside(node, ast.KindHeading, ast.KindLink, ast.KindImage) {
				found.tags = append(found.tags, node.tag)
			}
		}
		return ast.WalkContinue, nil
	})
	slices.Sort(found.tags)
	found.tags = slices.Compact(found.tags)
	return found
}

func isInside(node ast.Node, kinds ...ast.NodeKind) bool {
	for parent := node.Parent(); parent != nil; parent = parent.Parent() {
		if slices.Contains(kinds, parent.Kind()) {
			return true
		}
	}
	return false
}

type libraryLinkNode struct {
	ast.BaseInline
	link noteLink
}

var libraryLinkKind = ast.NewNodeKind("LibraryNoteLink")

func (n *libraryLinkNode) Kind() ast.NodeKind            { return libraryLinkKind }
func (n *libraryLinkNode) Dump(source []byte, level int) { ast.DumpHelper(n, source, level, nil, nil) }

type libraryLinkParser struct{}

func (libraryLinkParser) Trigger() []byte { return []byte{'[', '!'} }

// Parse reads [[Title#heading|text]]. ![[Title]], which shows a note inside another, is a link too.
func (libraryLinkParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()
	rest := bytes.TrimPrefix(line, []byte("!"))
	if !bytes.HasPrefix(rest, []byte("[[")) {
		return nil
	}
	rest = rest[2:]
	end := bytes.Index(rest, []byte("]]"))
	if end < 0 {
		return nil
	}
	// In [[Plan [draft]]], the first bracket after "draft" belongs to the title.
	for bytes.Count(rest[:end], []byte("[")) > bytes.Count(rest[:end], []byte("]")) &&
		end+2 < len(rest) && rest[end+2] == ']' {
		end++
	}
	inner := string(rest[:end])
	if strings.TrimSpace(inner) == "" || strings.Contains(inner, "[[") {
		return nil
	}
	block.Advance(len(line) - len(rest) + end + 2)
	address, label, hasLabel := strings.Cut(inner, "|")
	if hasLabel {
		address = strings.TrimSuffix(address, `\`) // Inside a table, | is written \|
	}
	target, heading, _ := strings.Cut(address, "#")
	return &libraryLinkNode{link: noteLink{
		target: strings.TrimSpace(target), heading: strings.TrimSpace(heading), label: strings.TrimSpace(label)}}
}

type libraryTagNode struct {
	ast.BaseInline
	tag string
}

var libraryTagKind = ast.NewNodeKind("LibraryTag")

func (n *libraryTagNode) Kind() ast.NodeKind            { return libraryTagKind }
func (n *libraryTagNode) Dump(source []byte, level int) { ast.DumpHelper(n, source, level, nil, nil) }

type libraryTagParser struct{}

func (libraryTagParser) Trigger() []byte { return []byte{'#'} }

// Parse reads #tag. The sign must not follow a letter, a digit or one of /&#- because it is then part of
// something else, such as C#, an address or an HTML entity.
func (libraryTagParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	if isLetterOrDigit(before) || strings.ContainsRune("/&#-", before) {
		return nil
	}
	line, _ := block.PeekLine()
	name := string(line[1:])
	if first, _ := utf8.DecodeRuneInString(name); !unicode.IsLetter(first) {
		return nil
	}
	end := strings.IndexFunc(name, func(r rune) bool { return !isLetterOrDigit(r) && !strings.ContainsRune("-_/", r) })
	if end >= 0 {
		name = name[:end]
	}
	name = strings.TrimRight(name, "-_/") // As in _#tag_ or "#tag - text".
	block.Advance(1 + len(name))
	return &libraryTagNode{tag: cleanTag(name)}
}

var libraryParser = parser.NewParser(
	parser.WithBlockParsers(parser.DefaultBlockParsers()...),
	parser.WithInlineParsers(append(parser.DefaultInlineParsers(),
		util.Prioritized(libraryLinkParser{}, 50), // Before the parser of ordinary links.
		util.Prioritized(libraryTagParser{}, 60),
		util.Prioritized(extension.NewLinkifyParser(), 999))...),
	parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
)
