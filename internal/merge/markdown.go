package merge

import "strings"

// What Markdown makes of a single line. These are guesses, because only the whole text tells: a wrong one costs a conflict or an
// empty line, never a text.

func isEmpty(line string) bool { return strings.TrimSpace(line) == "" }

// lineKind is what decides which lines belong to a line. It is found once for each line, because a line can be very long.
type lineKind struct {
	isEmpty, isRow, isTableDelimiter bool
	headingLevel, indentation        int
}

func kindOf(line string) lineKind {
	return lineKind{isEmpty(line), isRow(line), isTableDelimiter(line), headingLevel(line), indentation(line)}
}

// owns tells whether a line that is added somewhere below this one belongs to it.
func (k lineKind) owns(added lineKind) bool {
	if k.isEmpty || added.isEmpty {
		return false
	}
	return k.headingLevel < added.headingLevel || k.indentation < added.indentation || k.isTableDelimiter && added.isRow
}

// needEmptyLine tells whether an added text would become part of the line before it, such as a quote or a paragraph.
func needEmptyLine(before, added string) bool {
	first := added[:endOfLine(added, 0)]
	second := added[len(first):]
	second = second[:endOfLine(second, 0)]
	isSameTable := isRow(before) && isRow(first) && !isTableDelimiter(second)
	return !isEmpty(before) && !isEmpty(first) && !(isItem(before) && isItem(first)) && !isSameTable
}

const noHeading = 7

// headingLevel is 1 to 6 for a heading that starts with "#", and noHeading for any other line.
func headingLevel(line string) int {
	line = strings.TrimSpace(line)
	text := strings.TrimLeft(line, "#")
	level := len(line) - len(text)
	if level == 0 || level >= noHeading || text != "" && text[0] != ' ' && text[0] != '\t' {
		return noHeading
	}
	return level
}

// underlineLevel is the level of the heading that a line of only "=" or "-" makes of a text above it, and noHeading for any
// other line.
func underlineLevel(line string) int {
	line = strings.TrimSpace(line)
	switch {
	case line == "":
		return noHeading
	case strings.Trim(line, "=") == "":
		return 1
	case strings.Trim(line, "-") == "":
		return 2
	}
	return noHeading
}

func canBeUnderlined(line string) bool {
	return !isEmpty(line) && headingLevel(line) == noHeading && underlineLevel(line) == noHeading && !isItem(line) && !isRow(line)
}

func indentation(line string) int {
	columns := 0
	for position := range len(line) {
		switch line[position] {
		case ' ':
			columns++
		case '\t':
			columns += 4 - columns%4
		default:
			return columns
		}
	}
	return columns
}

func isItem(line string) bool {
	line = strings.TrimSpace(line)
	text := strings.TrimLeft(line, "0123456789")
	markers := ".)"
	if text == line {
		markers = "-*+"
	}
	return text != "" && strings.Contains(markers, text[:1]) && (len(text) == 1 || text[1] == ' ' || text[1] == '\t')
}

func isRow(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "|") }

// isTableDelimiter finds the second line of a table.
func isTableDelimiter(line string) bool {
	return strings.Contains(line, "|") && strings.Contains(line, "-") && strings.Trim(line, "|:- \t\r\n") == ""
}

// definedName returns the name in "[name]: address" or "[^name]: footnote", or nothing.
func definedName(line string) string {
	line = strings.TrimSpace(line)
	name, rest, isClosed := strings.Cut(line, "]")
	if !isClosed || len(name) < 2 || name[0] != '[' || !strings.HasPrefix(rest, ":") {
		return ""
	}
	_, title, _ := strings.Cut(strings.TrimSpace(rest[1:]), " ")
	if title = strings.TrimSpace(title); name[1] != '^' && title != "" && !strings.Contains("\"'(", title[:1]) {
		return "" // Only text, such as "[Ana]: see you there".
	}
	return strings.ToLower(name[1:])
}
