package vault

import (
	"bytes"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// reference is a place in a body that names a note or a file.
type reference struct {
	start, end int // Of the part to replace.
	form       referenceForm
	// target is a title or a path.
	target string
	// inner is all that stands between [[ and ]].
	inner string
}

type referenceForm int

const (
	noteReference    referenceForm = iota // [[target]]
	embedReference                        // ![[target]]
	addressReference                      // The address in [text](address), or in [name]: address
)

var (
	// A title can have single brackets, as in [[Plan [draft]]].
	doubleBrackets = regexp.MustCompile(`!?\[\[((?:[^\[\]\n]|\[[^\[\]\n]*\])+)\]\]`)
	address        = `(<[^<>\n]*>|[^\s()<>]+(?:\([^\s()<>]*\)[^\s()<>]*)*)`
	inlineAddress  = regexp.MustCompile(`\]\([ \t]*` + address)
	definedAddress = regexp.MustCompile(`(?m)^ {0,3}\[[^\[\]\n]+\]:[ \t]*` + address)
)

// findReferences lists the links in a body that are not in code, in the order of the text.
func findReferences(body string) (found []reference) {
	text := withoutCode(body)
	for _, match := range doubleBrackets.FindAllSubmatchIndex(text, -1) {
		inner := body[match[2]:match[3]]
		target, _, hasLabel := strings.Cut(inner, "|")
		if hasLabel {
			target = strings.TrimSuffix(target, `\`) // Inside a table, | is written \|
		}
		target, _, _ = strings.Cut(target, "#")
		if target = strings.TrimSpace(target); target == "" {
			continue
		}
		form := noteReference
		if body[match[0]] == '!' {
			form = embedReference
		}
		found = append(found, reference{match[0], match[1], form, target, inner})
	}
	for _, pattern := range []*regexp.Regexp{inlineAddress, definedAddress} {
		for _, match := range pattern.FindAllSubmatchIndex(text, -1) {
			start, end := match[2], match[3]
			if body[start] == '<' {
				start, end = start+1, end-1
			}
			found = append(found, reference{start: start, end: end, form: addressReference, target: body[start:end]})
		}
	}
	slices.SortFunc(found, func(a, b reference) int { return a.start - b.start })
	// An address can hold double brackets. The first of two that overlap counts.
	last := 0
	return slices.DeleteFunc(found, func(candidate reference) bool {
		if candidate.start < last {
			return true
		}
		last = candidate.end
		return false
	})
}

// withoutCode replaces code by spaces, so that places in the text stay the same.
func withoutCode(body string) []byte {
	text := []byte(body)
	fence := ""
	for start := 0; start < len(text); {
		end := len(text)
		if index := bytes.IndexByte(text[start:], '\n'); index >= 0 {
			end = start + index
		}
		line := text[start:end]
		marker := fenceOf(line)
		switch {
		case fence == "" && marker != "":
			fence = marker
			blank(line)
		case fence != "":
			isEnd := strings.HasPrefix(marker, fence) && len(bytes.TrimSpace(line)) == len(marker)
			blank(line)
			if isEnd {
				fence = ""
			}
		default:
			blankCodeSpans(line)
		}
		start = end + 1
	}
	return text
}

// fenceOf returns the ``` or ~~~ at the start of a line, with all its characters.
func fenceOf(line []byte) string {
	trimmed := bytes.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 || trimmed[0] != '`' && trimmed[0] != '~' {
		return ""
	}
	length := len(trimmed) - len(bytes.TrimLeft(trimmed, string(trimmed[:1])))
	if length < 3 || trimmed[0] == '`' && bytes.IndexByte(trimmed[length:], '`') >= 0 {
		return ""
	}
	return string(trimmed[:length])
}

func blank(text []byte) {
	for position := range text {
		text[position] = ' '
	}
}

var backticks = regexp.MustCompile("`+")

// blankCodeSpans removes what stands between two groups of as many backticks.
func blankCodeSpans(line []byte) {
	groups := backticks.FindAllIndex(line, -1)
	next := make([]int, len(groups)) // For each group, the next one of the same length, or 0.
	latest := map[int]int{}
	for position := len(groups) - 1; position >= 0; position-- {
		length := groups[position][1] - groups[position][0]
		next[position] = latest[length]
		latest[length] = position
	}
	for position := 0; position < len(groups); position++ {
		if closing := next[position]; closing > 0 {
			blank(line[groups[position][0]:groups[closing][1]])
			position = closing
		}
	}
}

var addressScheme = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*:|//|#)`)

// pathOf returns the path in the folder that an address in a file means, and what follows the path, such as #page=2. The path is
// empty for an address on the web or in the same note.
func pathOf(file, target string) (name, rest string) {
	if addressScheme.MatchString(target) {
		return "", ""
	}
	if key, isServer := strings.CutPrefix(target, "/api/attachments/"); isServer { // From the web version of the Python vault.
		return path.Join(pythonAttachmentsFolder, key), ""
	}
	if position := strings.IndexAny(target, "#?"); position >= 0 {
		target, rest = target[:position], target[position:]
	}
	if decoded, err := url.PathUnescape(target); err == nil {
		target = decoded
	}
	if after, isAbsolute := strings.CutPrefix(target, "/"); isAbsolute {
		return path.Clean(after), rest
	}
	return path.Join(path.Dir(file), target), rest
}

// markdownImage is the standard form of ![[inner]]. The text between the brackets stays, so nothing of it is lost.
func markdownImage(form referenceForm, inner, hash string) string {
	if strings.HasSuffix(inner, `\`) {
		inner += `\`
	}
	mark := ""
	if form == embedReference {
		mark = "!"
	}
	return mark + "[" + inner + "](" + attachmentPrefix + hash + ")"
}

const attachmentPrefix = "attachment:"
