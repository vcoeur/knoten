package notes

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/util"
)

// inlineReader finds the links and tags of notes in the text of one paragraph or heading. It follows the rules of
// CommonMark for what hides them: code, HTML, web addresses and ordinary links.
//
// A note can come from anyone, so the time must grow in step with the length whatever the text. Every rule below
// reads a stretch of text once, or a limited number of times. The Markdown library does not promise this.
type inlineReader struct {
	text        []byte
	position    int
	definitions map[string]bool // The names of [name]: address, anywhere in the note.
	found       *markdown
	countTags   bool

	openers []bracket // The [ and ![ that have no ] yet.
	// deadOpeners is how many openers, from the first, stand before a finished link. Links cannot hold links, so of
	// these only ![ can still start something.
	deadOpeners int
	// lastBackticks gives the last place of a group of n backticks. It is filled when the first one is met.
	lastBackticks map[int]int
	// missingEnds are the ends of HTML, such as -->, that were looked for and are nowhere in the rest of the text.
	missingEnds map[string]bool
	// afterBreak means that a bare web address can start here.
	afterBreak bool
}

type bracket struct {
	textStart   int
	tagsBefore  int
	isImage     bool
	hasBrackets bool // Another [ follows inside, so the text cannot be the name of a definition.
}

func (r *inlineReader) read() {
	r.afterBreak = true
	for r.position < len(r.text) {
		canStartAddress := r.afterBreak
		r.afterBreak = true
		switch character := r.text[r.position]; character {
		case '\\':
			r.position++
			if r.position < len(r.text) && r.text[r.position] != '\n' {
				r.afterBreak = r.text[r.position] == ' '
				r.position++
			}
		case '`':
			r.skipCode()
		case '<':
			r.skipHTML()
		case '!', '[':
			r.readOpening()
		case ']':
			r.readClosing()
		case '#':
			r.readTag()
		case ' ', '\n', '*', '_', '~', '(':
			r.position++
		default:
			if canStartAddress && len(r.openers) == 0 {
				if length := webAddressLength(r.text[r.position:]); length > 0 {
					r.position += length
					continue
				}
			}
			r.position++
			r.afterBreak = false
		}
	}
}

func (r *inlineReader) skipCode() {
	length := runLength(r.text[r.position:], '`')
	if r.lastBackticks == nil {
		r.lastBackticks = map[int]int{}
		for position := r.position; position < len(r.text); position++ {
			if run := runLength(r.text[position:], '`'); run > 0 {
				r.lastBackticks[run] = position
				position += run
			}
		}
	}
	start := r.position
	r.position += length
	if r.lastBackticks[length] <= start {
		return
	}
	for {
		r.position += bytes.IndexByte(r.text[r.position:], '`')
		run := runLength(r.text[r.position:], '`')
		r.position += run
		if run == length {
			return
		}
	}
}

func runLength(text []byte, character byte) (length int) {
	for length < len(text) && text[length] == character {
		length++
	}
	return length
}

func (r *inlineReader) skipHTML() {
	rest := r.text[r.position:]
	if length := bracketedAddressLength(rest); length > 0 {
		r.position += length
		return
	}
	for _, kind := range []struct {
		start string
		inner int // Where to look for the end from. <!-->, <!---> and <?> are complete.
		end   string
	}{{"<!--", 2, "-->"}, {"<?", 1, "?>"}, {"<![CDATA[", 9, "]]>"}} {
		if bytes.HasPrefix(rest, []byte(kind.start)) {
			r.skipUntil(kind.inner, kind.end)
			return
		}
	}
	if len(rest) > 2 && rest[1] == '!' && rest[2] >= 'A' && rest[2] <= 'Z' {
		r.skipUntil(2, ">")
		return
	}
	r.position += max(tagLength(rest), 1)
	r.afterBreak = r.position > 1 && r.text[r.position-1] == '>'
}

// skipUntil looks for an end that is at least so many characters ahead and moves after it, or moves by one character if
// the end is missing.
func (r *inlineReader) skipUntil(ahead int, end string) {
	if !r.missingEnds[end] {
		if index := bytes.Index(r.text[r.position+ahead:], []byte(end)); index >= 0 {
			r.position += ahead + index + len(end)
			return
		}
		if r.missingEnds == nil {
			r.missingEnds = map[string]bool{}
		}
		r.missingEnds[end] = true
	}
	r.position++
	r.afterBreak = false
}

// bracketedAddressLength measures <http://address> or <name@address>, or returns 0.
func bracketedAddressLength(text []byte) int {
	length := util.FindEmailIndex(text[1:])
	if length < 0 {
		length = util.FindURLIndex(text[1:])
	}
	if length < 0 || 1+length >= len(text) || text[1+length] != '>' {
		return 0
	}
	return length + 2
}

// tagLength measures an HTML tag such as <a href="x"> or </a>, or returns 0.
func tagLength(text []byte) int {
	position := 1
	isClosing := position < len(text) && text[position] == '/'
	if isClosing {
		position++
	}
	isNamed := position < len(text) && isASCIILetter(text[position])
	if !isNamed {
		return 0
	}
	position += lengthOf(text[position:], func(c byte) bool { return util.IsAlphaNumeric(c) || c == '-' })
	for {
		spaces := lengthOf(text[position:], isHTMLSpace)
		position += spaces
		if position == len(text) {
			return 0
		}
		switch c := text[position]; {
		case c == '>':
			return position + 1
		case isClosing:
			return 0
		case c == '/' && position+1 < len(text) && text[position+1] == '>':
			return position + 2
		case spaces > 0 && (isASCIILetter(c) || c == '_' || c == ':'):
			length := attributeLength(text[position:])
			if length == 0 {
				return 0
			}
			position += length
		default:
			return 0
		}
	}
}

// attributeLength measures name, name=value, name='value' or name="value", or returns 0.
func attributeLength(text []byte) int {
	name := lengthOf(text, func(c byte) bool { return util.IsAlphaNumeric(c) || strings.IndexByte("_:.-", c) >= 0 })
	position := name + lengthOf(text[name:], isHTMLSpace)
	if position == len(text) || text[position] != '=' {
		return name
	}
	position++
	position += lengthOf(text[position:], isHTMLSpace)
	if position == len(text) {
		return 0
	}
	if quote := text[position]; quote == '"' || quote == '\'' {
		end := bytes.IndexByte(text[position+1:], quote)
		if end < 0 {
			return 0
		}
		return position + end + 2
	}
	value := lengthOf(text[position:], func(c byte) bool { return c > ' ' && strings.IndexByte("\"'=<>`", c) < 0 })
	if value == 0 {
		return 0
	}
	return position + value
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isHTMLSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

func lengthOf(text []byte, belongs func(byte) bool) (length int) {
	for length < len(text) && belongs(text[length]) {
		length++
	}
	return length
}

func (r *inlineReader) readOpening() {
	mark := 0
	if r.text[r.position] == '!' {
		mark = 1
	}
	rest := r.text[r.position+mark:]
	if link, length := readNoteLink(rest); length > 0 {
		if link.target != "" { // [[#heading]] stays inside the note.
			r.found.links = append(r.found.links, link)
		}
		r.position += mark + length
		return
	}
	if len(rest) == 0 || rest[0] != '[' {
		r.position++
		r.afterBreak = false
		return
	}
	if len(r.openers) > 0 {
		r.openers[len(r.openers)-1].hasBrackets = true
	}
	r.position += mark + 1
	r.openers = append(r.openers, bracket{textStart: r.position, tagsBefore: len(r.found.tags), isImage: mark == 1})
}

// readNoteLink reads [[Title#heading|text]] at the start of a text, and returns its length, or 0 if it is something
// else.
func readNoteLink(text []byte) (link noteLink, length int) {
	if !bytes.HasPrefix(text, []byte("[[")) {
		return noteLink{}, 0
	}
	inner := text[2:]
	end, unclosed := 0, 0
	for ; ; end++ {
		// A [[ inside starts another link. Stopping there also keeps the start of the text from being read again and again.
		if end+1 >= len(inner) || inner[end] == '\n' || inner[end] == '[' && inner[end+1] == '[' {
			return noteLink{}, 0
		}
		if inner[end] == ']' && inner[end+1] == ']' {
			break
		}
		switch inner[end] {
		case '[':
			unclosed++
		case ']':
			unclosed--
		}
	}
	// In [[Plan [draft]]], the first bracket after "draft" belongs to the title.
	for ; unclosed > 0 && end+2 < len(inner) && inner[end+2] == ']'; unclosed-- {
		end++
	}
	inner = inner[:end]
	if len(bytes.TrimSpace(inner)) == 0 {
		return noteLink{}, 0
	}
	address, label, hasLabel := strings.Cut(string(inner), "|")
	if hasLabel {
		address = strings.TrimSuffix(address, `\`) // Inside a table, | is written \|
	}
	target, heading, _ := strings.Cut(address, "#")
	link = noteLink{target: strings.TrimSpace(target), heading: strings.TrimSpace(heading), label: strings.TrimSpace(label)}
	return link, end + 4
}

// readClosing decides whether a ] ends the text of a link or an image. Tags in such a text do not count.
func (r *inlineReader) readClosing() {
	textEnd := r.position
	r.position++
	r.afterBreak = false
	if len(r.openers) == 0 {
		return
	}
	last := len(r.openers) - 1
	opener := r.openers[last]
	r.openers = r.openers[:last]
	isDead := !opener.isImage && last < r.deadOpeners
	r.deadOpeners = min(r.deadOpeners, last)
	if isDead {
		return
	}
	length := r.addressLength(opener, textEnd)
	if length < 0 {
		return
	}
	r.position += length
	r.afterBreak = true
	r.found.tags = r.found.tags[:opener.tagsBefore]
	if !opener.isImage {
		r.deadOpeners = last
	}
}

// addressLength measures what follows [text] when it makes a link: (address "title"), [name], [] or nothing. It returns
// -1 when there is no link.
func (r *inlineReader) addressLength(opener bracket, textEnd int) int {
	rest := r.text[r.position:]
	if length := inlineAddressLength(rest); length > 0 {
		return length
	}
	isDefined := !opener.hasBrackets && r.isDefined(r.text[opener.textStart:textEnd])
	if name, length := readDelimited(rest, '[', ']'); length > 0 {
		if util.IsBlank(name) && isDefined || !util.IsBlank(name) && r.isDefined(name) {
			return length
		}
		return -1
	}
	if isDefined {
		return 0
	}
	return -1
}

func (r *inlineReader) isDefined(name []byte) bool {
	const longest = 999 // By CommonMark.
	return len(r.definitions) > 0 && len(name) <= longest && r.definitions[util.ToLinkReference(name)]
}

// inlineAddressLength measures (address "title") after the text of a link, or returns 0.
func inlineAddressLength(text []byte) int {
	if len(text) == 0 || text[0] != '(' {
		return 0
	}
	position := 1 + lengthOf(text[1:], util.IsSpace)
	if position < len(text) && text[position] != ')' {
		length := destinationLength(text[position:])
		if length == 0 {
			return 0
		}
		position += length
		position += lengthOf(text[position:], util.IsSpace)
		if position < len(text) && text[position] != ')' {
			title := titleLength(text[position:])
			if title == 0 {
				return 0
			}
			position += title
			position += lengthOf(text[position:], util.IsSpace)
		}
	}
	if position >= len(text) || text[position] != ')' {
		return 0
	}
	return position + 1
}

// destinationLength measures the address of a link, or returns 0.
func destinationLength(text []byte) int {
	if len(text) > 0 && text[0] == '<' {
		for position := 1; position < len(text) && text[position] != '\n' && text[position] != '<'; position++ {
			switch {
			case text[position] == '>':
				return position + 1
			case isEscape(text[position:]):
				position++
			}
		}
		return 0
	}
	// Without this limit, the many addresses of [a](b[a](b[a](b would each be read to the end.
	const deepest = 32
	depth, position := 0, 0
	for ; position < len(text) && !util.IsSpace(text[position]); position++ {
		switch {
		case isEscape(text[position:]):
			position++
		case text[position] == '(':
			if depth++; depth > deepest {
				return 0
			}
		case text[position] == ')':
			if depth--; depth < 0 {
				return position
			}
		}
	}
	return position
}

func isEscape(text []byte) bool { return len(text) > 1 && text[0] == '\\' && util.IsPunct(text[1]) }

// titleLength measures "title", 'title' or (title), or returns 0.
func titleLength(text []byte) int {
	if len(text) == 0 {
		return 0
	}
	var length int
	switch text[0] {
	case '"', '\'':
		_, length = readDelimited(text, text[0], text[0])
	case '(':
		_, length = readDelimited(text, '(', ')')
	}
	return length
}

// readDelimited reads what stands between two characters, which cannot be nested. The length counts them, and is 0 if
// the text does not have this form.
func readDelimited(text []byte, start, end byte) (inner []byte, length int) {
	if len(text) == 0 || text[0] != start {
		return nil, 0
	}
	for position := 1; position < len(text); position++ {
		switch {
		case isEscape(text[position:]):
			position++
		case text[position] == end:
			return text[1:position], position + 1
		case text[position] == start:
			return nil, 0
		}
	}
	return nil, 0
}

// readTag reads #tag. The sign must not follow a letter, a digit or one of /&#- because it is then part of something
// else, such as C#, an address or an HTML entity.
func (r *inlineReader) readTag() {
	before, _ := utf8.DecodeLastRune(r.text[:r.position])
	r.position++
	r.afterBreak = false
	first, _ := utf8.DecodeRune(r.text[r.position:])
	if r.position > 1 && (isLetterOrDigit(before) || strings.ContainsRune("/&#-", before)) || !unicode.IsLetter(first) {
		return
	}
	end := r.position
	for end < len(r.text) {
		character, size := utf8.DecodeRune(r.text[end:])
		if !isLetterOrDigit(character) && !strings.ContainsRune("-_/", character) {
			break
		}
		end += size
	}
	name := strings.TrimRight(string(r.text[r.position:end]), "-_/") // As in _#tag_ or "#tag - text".
	r.position += len(name)
	if r.countTags {
		r.found.tags = append(r.found.tags, cleanTag(name))
	}
}

// webAddressLength measures an address written without any mark, such as http://example.org/#part, or returns 0. The part
// after its # is not a tag.
func webAddressLength(text []byte) int {
	position := 0
	for _, start := range []string{"http://", "https://", "ftp://", "www."} {
		if bytes.HasPrefix(text, []byte(start)) {
			position = len(start)
		}
	}
	if position == 0 {
		return 0
	}
	const longestHost = 256
	host := lengthOf(text[position:min(position+longestHost+1, len(text))], isHostCharacter)
	for ; host > 0; host-- { // The last dot before a letter starts the last part of the host name.
		if dot := position + host; dot+1 < len(text) && text[dot] == '.' && text[dot+1] >= 'a' && text[dot+1] <= 'z' {
			break
		}
	}
	if host == 0 {
		return 0
	}
	position += host + 1
	position += lengthOf(text[position:], func(c byte) bool { return c >= 'a' && c <= 'z' })
	if position < len(text) && text[position] == ':' {
		if port := lengthOf(text[position+1:], util.IsNumeric); port > 0 {
			position += 1 + port
		}
	}
	if position < len(text) && strings.IndexByte("/#?", text[position]) >= 0 {
		position += lengthOf(text[position:], func(c byte) bool { return isHostCharacter(c) || strings.IndexByte("$!?&/();,'\">^{}[]`", c) >= 0 })
	}
	return position
}

func isHostCharacter(c byte) bool {
	return util.IsAlphaNumeric(c) || strings.IndexByte("-@:%._+~#=", c) >= 0
}

// readDefinition measures [name]: address "title" at the start of a paragraph, and returns 0 if it is something else.
func readDefinition(text []byte) (name []byte, length int) {
	start := lengthOf(text, util.IsSpace)
	name, position := readDelimited(text[start:], '[', ']')
	position += start
	if util.IsBlank(name) || position >= len(text) || text[position] != ':' {
		return nil, 0
	}
	position++
	position += lengthOf(text[position:], util.IsSpace)
	destination := destinationLength(text[position:])
	if destination == 0 {
		return nil, 0
	}
	position += destination
	endOfLine := func(position int) (next int, isBlank bool) {
		next = len(text)
		if index := bytes.IndexByte(text[position:], '\n'); index >= 0 {
			next = position + index + 1
		}
		return next, util.IsBlank(text[position:next])
	}
	withoutTitle, isComplete := endOfLine(position)
	spaces := lengthOf(text[position:], util.IsSpace)
	if title := titleLength(text[position+spaces:]); title > 0 && spaces > 0 {
		if next, isBlank := endOfLine(position + spaces + title); isBlank {
			return name, next
		}
	}
	if !isComplete {
		return nil, 0
	}
	return name, withoutTitle
}
