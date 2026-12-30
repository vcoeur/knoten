package merge

import (
	"slices"
	"strings"
	"testing"
)

const conflicting = "\x00conflict"

const drawing = "```excalidraw\n{\n  \"a\": 1,\n  \"b\": 2\n}\n```\n"

var textCases = []struct {
	name                         string
	common, theirs, mine, merged string
}{
	{"two additions to a journal",
		"# Journal\n\nMonday: rain\n",
		"# Journal\n\nMonday: rain\n\nTuesday: sun\n",
		"# Journal\n\nMonday: rain\n\nTuesday: a letter\n",
		"# Journal\n\nMonday: rain\n\nTuesday: sun\n\nTuesday: a letter\n"},
	{"two additions under the same new heading",
		"Monday\n",
		"Monday\n\n## Tuesday\n\nsun\n",
		"Monday\n\n## Tuesday\n\na letter\n",
		"Monday\n\n## Tuesday\n\nsun\n\na letter\n"},
	{"two items under the same new heading",
		"Monday\n",
		"Monday\n## Tuesday\n- sun\n",
		"Monday\n## Tuesday\n- a letter\n",
		"Monday\n## Tuesday\n- sun\n- a letter\n"},
	{"my addition is the start of theirs",
		"a\n", "a\n\nb\n\nc\n", "a\n\nb\n", "a\n\nb\n\nc\n"},
	{"their addition is the start of mine",
		"a\n", "a\n\nb\n", "a\n\nb\n\nc\n", "a\n\nb\n\nc\n"},
	{"two additions, no line end after the last line",
		"a\nb", "a\nb\ntheirs", "a\nb\nmine", "a\nb\ntheirs\n\nmine"},
	{"two additions to an empty note", "", "theirs", "mine", "theirs\n\nmine"},
	{"two paragraphs between the same two",
		"a\n\nz\n", "a\n\ntheirs\n\nz\n", "a\n\nmine\n\nz\n", "a\n\ntheirs\n\nmine\n\nz\n"},
	{"empty lines that can belong to either change",
		"a\n\na\n\na\n\n", "a\n\nP\na\n\n", "\n\n\na\n\na\n\n\n", "\n\nP\n\na\n\n\n"},
	{"their addition is the start of the same paragraph",
		"a\n", "a\n\nb\n", "a\n\nb\nc\n", "a\n\nb\nc\n"},
	{"their addition is the start of mine and ends with an empty line",
		"a\n", "a\n\nb\n\n", "a\n\nb\n\nc\n", "a\n\nb\n\nc\n"},
	{"my addition is the start of theirs and ends with an empty line",
		"a\n", "a\n\nb\n\nc\n", "a\n\nb\n\n", "a\n\nb\n\nc\n"},
	{"the same addition at the start and at the end",
		"b\n", "a\nb\n", "b\nc\n", "a\nb\nc\n"},

	{"a paragraph after a quote", "# T\n\n", "# T\n\n> theirs\n", "# T\n\nmine\n", "# T\n\n> theirs\n\nmine\n"},
	{"a paragraph after a table", "# T\n\n", "# T\n\n| a |\n|---|\n", "# T\n\nmine\n", "# T\n\n| a |\n|---|\n\nmine\n"},
	{"a paragraph after an item", "# T\n\n", "# T\n\n- theirs\n", "# T\n\nmine\n", "# T\n\n- theirs\n\nmine\n"},
	{"a paragraph after HTML", "# T\n\n", "# T\n\n<div>\n</div>\n", "# T\n\nmine\n", "# T\n\n<div>\n</div>\n\nmine\n"},
	{"a line that would make a heading of theirs", "# T\n\n", "# T\n\ntheirs\n", "# T\n\n---\nmine\n", "# T\n\ntheirs\n\n---\nmine\n"},
	{"two items", "# T\n\n", "# T\n\n1. theirs\n", "# T\n\n1. mine\n", "# T\n\n1. theirs\n1. mine\n"},
	{"two items with a bracket", "# T\n\n", "# T\n\n1) theirs\n", "# T\n\n1) mine\n", "# T\n\n1) theirs\n1) mine\n"},
	{"two items with a plus", "# T\n\n", "# T\n\n+ theirs\n", "# T\n\n+ mine\n", "# T\n\n+ theirs\n+ mine\n"},
	{"two items after an empty line", "# T\n", "# T\n\n- theirs\n", "# T\n\n* mine\n", "# T\n\n- theirs\n* mine\n"},
	{"two rows", "| a |\n|---|\n", "| a |\n|---|\n| 1 |\n", "| a |\n|---|\n| 2 |\n", "| a |\n|---|\n| 1 |\n| 2 |\n"},
	{"two tables", "# T\n\n", "# T\n\n| a |\n|---|\n", "# T\n\n| b |\n|---|\n", conflicting},
	{"a line like a row, and a table", "# T\n\n", "# T\n\n| a |\n", "# T\n\n| b |\n|---|\n", "# T\n\n| a |\n\n| b |\n|---|\n"},
	{"a number and a link are neither an item nor a row", "", "2026 was good\n", "[[Ana|she]]\n", "2026 was good\n\n[[Ana|she]]\n"},
	{"an empty line in a note from Windows", "a\r\n", "a\r\n> b\r\n", "a\r\nc\r\n", "a\r\n> b\r\n\r\nc\r\n"},

	{"a line added under an item that was removed",
		"- Ana\n- Bo\n", "- Ana\n", "- Ana\n- Bo\n  - phone 123\n", conflicting},
	{"the same with a tab", "- Ana\n- Bo\n", "- Ana\n", "- Ana\n- Bo\n\t- phone 123\n", conflicting},
	{"a tab reaches further than three spaces",
		"- Ana\n   - Bo\n", "- Ana\n", "- Ana\n   - Bo\n\t- phone 123\n", conflicting},
	{"the same, removed here", "- Ana\n- Bo\n", "- Ana\n- Bo\n  - phone 123\n", "- Ana\n", conflicting},
	{"a paragraph added to an item that was removed",
		"- Ana\n- Bo\n", "- Ana\n", "- Ana\n- Bo\n\n  He is kind.\n", conflicting},
	{"an item removed, a line of spaces after it", "- Ana\n- Bo\n", "- Ana\n", "- Ana\n- Bo\n  \n", "- Ana\n  \n"},
	{"an item removed, a new one after it",
		"- [ ] milk\n- [x] eggs\n", "- [ ] milk\n", "- [ ] milk\n- [x] eggs\n- [ ] salt\n", "- [ ] milk\n- [ ] salt\n"},
	{"the last of several children removed, a new one after it",
		"- Ana\n  - a\n  - b\n", "- Ana\n  - a\n", "- Ana\n  - a\n  - b\n  - c\n", "- Ana\n  - a\n  - c\n"},
	{"a line added under an item that was renamed",
		"- Ana\n- Bo\n", "- Ana\n- Bob\n", "- Ana\n- Bo\n  - phone 123\n", "- Ana\n- Bob\n  - phone 123\n"},
	{"a line added to a section that was removed",
		"## Ana\n\na\n\n## Bo\n\nb\n", "## Ana\n\na\n", "## Ana\n\na\n\n## Bo\n\nb\n\nnew\n", conflicting},
	{"a line added to a section in the middle that was removed",
		"## Ana\n\na\n\n## Bo\n\nb\n\n## Cy\n", "## Ana\n\na\n\n## Cy\n", "## Ana\n\na\n\n## Bo\n\nb\n\nnew\n\n## Cy\n", conflicting},
	{"a line added to a section that was made shorter and lost its heading",
		"a\n## Bo\nb\nc\n", "a\nshort\n", "a\n## Bo\nb\nc\nnew\n", conflicting},
	{"a line added to a section with an underlined heading that was removed",
		"a\n\nBo\n---\nb\n", "a\n", "a\n\nBo\n---\nb\nnew\n", conflicting},
	{"a line added after a divider that was removed", "a\n\n---\n", "a\n", "a\n\n---\n\nnew\n", "a\n\nnew\n"},
	{"an underline added to the last line of a section that was removed",
		"a\n\n## Bo\n\nb\n", "a\n", "a\n\n## Bo\n\nb\n---\n", conflicting},
	{"a smaller heading added to a section underlined with = that was removed",
		"a\n\nBo\n===\nb\n", "a\n", "a\n\nBo\n===\nb\n\n## Phone\n", conflicting},
	{"a section removed, a new one after it",
		"## Ana\n\na\n\n## Bo\n\nb\n", "## Ana\n\na\n", "## Ana\n\na\n\n## Bo\n\nb\n\n## Cy\n", "## Ana\n\na\n\n## Cy\n"},
	{"a section removed, a part of it added",
		"## Ana\n\na\n\n## Bo\n\nb\n", "## Ana\n\na\n", "## Ana\n\na\n\n## Bo\n\nb\n\n### Phone\n", conflicting},
	{"a line added to a section that was moved",
		"## Ana\na\n## Bo\nb\nc\n", "## Bo\nb\nc\n## Ana\na\n", "## Ana\na\nnew for Ana\n## Bo\nb\nc\n", conflicting},
	{"a line added to an item that was moved",
		"- Ana\n  - a\n- Bo\n  - b\n  - c\n", "- Bo\n  - b\n  - c\n- Ana\n  - a\n", "- Ana\n  - a\n  - new for Ana\n- Bo\n  - b\n  - c\n", conflicting},
	{"a row added to a table that was removed",
		"x\n\n| a | b |\n|---|---|\n| 1 | 2 |\n", "x\n", "x\n\n| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n", conflicting},
	{"a table removed, a paragraph after it",
		"x\n\n| a |\n|---|\n", "x\n", "x\n\n| a |\n|---|\n\nnew\n", "x\n\nnew\n"},
	{"an item removed, and an addition elsewhere",
		"- Ana\n- Bo\n- Cy\n", "- Ana\n- Cy\n", "- Ana\n- Bo\n- Cy\n  - phone 123\n", "- Ana\n- Cy\n  - phone 123\n"},

	{"an addition, and an item removed further down",
		"- Ana\n- Bo\n- Cy\n", "- Ana\n- Bo\n", "- Ana\n  - phone 123\n- Bo\n- Cy\n", "- Ana\n  - phone 123\n- Bo\n"},

	{"a new item there, a child of the one before it here",
		"- Ana\n", "- Ana\n- Bo\n", "- Ana\n  - phone 123\n", conflicting},
	{"the same with the sides exchanged",
		"- Ana\n", "- Ana\n  - phone 123\n", "- Ana\n- Bo\n", "- Ana\n  - phone 123\n- Bo\n"},
	{"a new section there, a line of the one before it here",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\nmore about Monday\n", conflicting},
	{"the same section with the sides exchanged",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\nmore about Monday\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n",
		"## Mon\n\nrain\n\nmore about Monday\n\n## Tue\n\nsun\n"},
	{"the same heading added on both sides, then a new one there and a line here",
		"## Mon\n", "## Mon\n## Tue\n## Wed\nsnow\n", "## Mon\n## Tue\nsun\n", conflicting},
	{"each side adds a line and then a section",
		"## Mon\n", "## Mon\nrain\n## Tue\nsun\n", "## Mon\na letter\n## Wed\nsnow\n", conflicting},
	{"additions before another line, and a change after it",
		"- Ana\n- Cy\n- Di\n", "- Ana\n  - phone 123\n  - street\n- Cy\n- Di\n", "- Ana\n- Bo\n- Cy\n- Dina\n",
		"- Ana\n  - phone 123\n  - street\n- Bo\n- Cy\n- Dina\n"},
	{"a divider there, a smaller section here",
		"### Mon\n\nrain\n", "### Mon\n\nrain\n\n---\n\nwalked home\n", "### Mon\n\nrain\n\n### Tue\n\nsun\n",
		"### Mon\n\nrain\n\n---\n\nwalked home\n\n### Tue\n\nsun\n"},
	{"a divider there, a line and a section here",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n---\n\nwalked home\n", "## Mon\n\nrain\n\nmore\n\n## Tue\n\nsun\n",
		"## Mon\n\nrain\n\n---\n\nwalked home\n\nmore\n\n## Tue\n\nsun\n"},
	{"a list that starts with an empty item there, a smaller section here",
		"### Mon\n\n", "### Mon\n\n- \n- eggs\n", "### Mon\n\n### Tue\n\nsun\n",
		"### Mon\n\n- \n- eggs\n\n### Tue\n\nsun\n"},
	{"a task added above one that is also checked there, a part of it here",
		"- [ ] task 1\n", "- [ ] task 2\n- [x] task 1\n", "- [ ] task 1\n  - [ ] part 3\n", conflicting},

	{"two new days",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n## Tue\n\nsun\n\n## Wed\n\nsnow\n"},
	{"two new tasks with parts",
		"- [ ] a\n", "- [ ] a\n- [ ] b\n  - [ ] b1\n", "- [ ] a\n- [ ] c\n  - [ ] c1\n",
		"- [ ] a\n- [ ] b\n  - [ ] b1\n- [ ] c\n  - [ ] c1\n"},
	{"two new items", "- a\n", "- a\n- b\n", "- a\n- c\n", "- a\n- b\n- c\n"},
	{"two new paragraphs", "a\n", "a\n\nb\n", "a\n\nc\n", "a\n\nb\n\nc\n"},

	{"a smaller section there, a divider here",
		"### Mon\n\nrain\n", "### Mon\n\nrain\n\n### Tue\n\nsun\n", "### Mon\n\nrain\n\n---\n\nwalked home\n", conflicting},
	{"a line and a section there, a divider here",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\nmore\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n---\n\nwalked home\n", conflicting},
	{"a section there, a divider here",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n---\n\nwalked home\n", conflicting},
	{"a divider there, a section here",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n---\n\nwalked home\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n",
		"## Mon\n\nrain\n\n---\n\nwalked home\n\n## Tue\n\nsun\n"},
	{"a smaller section there, a list that starts with an empty item here",
		"### Mon\n\n", "### Mon\n\n### Tue\n\nsun\n", "### Mon\n\n- \n- eggs\n", conflicting},
	{"a section underlined with one dash there, a line here",
		"Mon\n---\nrain\n", "Mon\n---\nrain\n\nTue\n-\nsun\n", "Mon\n---\nrain\n\nmore about Monday\n", conflicting},
	{"the same underlined section with the sides exchanged",
		"Mon\n---\nrain\n", "Mon\n---\nrain\n\nmore about Monday\n", "Mon\n---\nrain\n\nTue\n-\nsun\n",
		"Mon\n---\nrain\n\nmore about Monday\n\nTue\n-\nsun\n"},

	// My change looks like a corrected task with another one after it, so nothing shows that task 1 is further down.
	{"known fault: a part of a task there, a task added above it and the box checked here",
		"- [ ] task 1\n", "- [ ] task 1\n  - [ ] part 3\n", "- [ ] task 2\n- [x] task 1\n",
		"- [ ] task 2\n  - [ ] part 3\n- [x] task 1\n"},

	{"one name for two links",
		"[1]\n\n[1]: http://a\n", "[1] [2]\n\n[1]: http://a\n[2]: http://b\n", "[1]\n\nSo [2].\n\n[1]: http://a\n[2]: http://c \"C\"\n", conflicting},
	{"one name for two footnotes",
		"a\n\nz\n", "a[^n]\n\nz\n\n[^n]: first note\n", "a\n\nz[^N]\n\n[^N]: second note\n", conflicting},
	{"the same link on both sides", "a\n", "a\n[2]: http://b\nx\n", "a\n[2]: http://b\ny\n", "a\n[2]: http://b\nx\n\ny\n"},
	{"an address corrected here", "[1]: http://a\n\nb\n", "[1]: http://a\n\nB\n", "[1]: http://c\n\nb\n", "[1]: http://c\n\nB\n"},
	{"two messages of one person", "", "[Ana]: see you there\n", "[Ana]: bring the book\n", "[Ana]: see you there\n\n[Ana]: bring the book\n"},

	{"two checkboxes that follow each other",
		"- [ ] milk\n- [ ] bread\n", "- [x] milk\n- [ ] bread\n", "- [ ] milk\n- [x] bread\n", "- [x] milk\n- [x] bread\n"},
	{"the same checkbox",
		"- [ ] milk\n- [ ] bread\n", "- [x] milk\n- [ ] bread\n", "- [x] milk\n- [ ] bread\n", "- [x] milk\n- [ ] bread\n"},
	{"one checkbox here, the same and the next one there",
		"- [ ] milk\n- [ ] bread\n", "- [x] milk\n- [x] bread\n", "- [x] milk\n- [ ] bread\n", "- [x] milk\n- [x] bread\n"},
	{"the last checkbox and new items after it",
		"- [ ] milk\n", "- [x] milk\n- [ ] eggs\n", "- [ ] milk\n- [ ] salt\n", "- [x] milk\n- [ ] eggs\n- [ ] salt\n"},
	{"the same checkbox and other new items after it",
		"- [ ] milk\n", "- [x] milk\n- [ ] eggs\n", "- [x] milk\n- [ ] salt\n", "- [x] milk\n- [ ] eggs\n- [ ] salt\n"},
	{"an item added in the middle, another one removed",
		"- a\n- b\n- c\n- d\n", "- a\n- new\n- b\n- c\n- d\n", "- a\n- b\n- d\n", "- a\n- new\n- b\n- d\n"},
	{"an item removed, its neighbour corrected",
		"- a\n- b\n- c\n", "- a\n- c\n", "- a\n- b\n- C\n", "- a\n- C\n"},
	{"an item removed on one side and corrected on the other",
		"- a\n- b\n- c\n", "- a\n- c\n", "- a\n- B\n- c\n", conflicting},
	{"one of the lines that the other side removed",
		"a\nb\nc\nd\n", "a\nd\n", "a\nc\nd\n", "a\nd\n"},
	{"a line added inside what the other side removed",
		"a\nb\nc\nd\n", "a\nd\n", "a\nb\nnew\nc\nd\n", conflicting},
	{"many small changes inside what the other side removed",
		"a\nb\nc\nd\ne\nf\ng\nh\n", "a\nh\n", "a\nc\ne\nnew\nf\ng\nh\n", conflicting},
	{"the same, removed here",
		"a\nb\nc\nd\ne\nf\ng\nh\n", "a\nc\ne\nnew\nf\ng\nh\n", "a\nh\n", conflicting},
	{"many small changes inside what the other side removed, an addition after it",
		"a\nb\nc\nd\ne\nf\ng\nh\n", "a\nh\n", "a\nc\ne\ng\nnew\nh\n", "a\nnew\nh\n"},
	{"the same, the long removal here",
		"a\nb\nc\nd\ne\nf\ng\nh\n", "a\nc\ne\ng\nnew\nh\n", "a\nh\n", "a\nnew\nh\n"},
	{"a line added inside what the other side rewrote",
		"a\nb\nc\nd\n", "a\nB\nC\nd\n", "a\nb\nnew\nc\nd\n", conflicting},
	{"a line added inside a longer text that replaced the lines",
		"a\nb\nc\nd\n", "a\nB\nC\nC2\nd\n", "a\nb\nnew\nc\nd\n", conflicting},

	{"a new row and a corrected row in a table",
		"| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n",
		"| a | b |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n| 5 | 6 |\n",
		"| a | b |\n|---|---|\n| 1 | two |\n| 3 | 4 |\n",
		"| a | b |\n|---|---|\n| 1 | two |\n| 3 | 4 |\n| 5 | 6 |\n"},
	{"a new column and a new row in a table",
		"| a |\n|---|\n| 1 |\n", "| a | b |\n|---|---|\n| 1 | 2 |\n", "| a |\n|---|\n| 1 |\n| 3 |\n", "| a | b |\n|---|---|\n| 1 | 2 |\n| 3 |\n"},
	{"a heading renamed, its text corrected on the other side",
		"## Plan\n\nGo by train.\n", "## Travel\n\nGo by train.\n", "## Plan\n\nGo by bus.\n", "## Travel\n\nGo by bus.\n"},
	{"a paragraph corrected on both sides",
		"Intro\n\nWe met Ana in Rome.\n", "Intro\n\nWe met Anna in Rome.\n", "Intro\n\nWe met Ana in Paris.\n", conflicting},
	{"one conflict and changes that would fit",
		"a\n\nb\n\nc\n", "A1\n\nb\n\nc\nd\n", "A2\n\nB\n\nc\n", conflicting},

	{"a drawing changed on one side, text on the other",
		"Text\n\n" + drawing, "Text\n\n" + strings.Replace(drawing, "1", "10", 1), "More text\n\n" + drawing,
		"More text\n\n" + strings.Replace(drawing, "1", "10", 1)},
	{"the line above a drawing changed there, the drawing here",
		"a\n" + drawing, "A\n" + drawing, "a\n" + strings.Replace(drawing, "1", "10", 1), "A\n" + strings.Replace(drawing, "1", "10", 1)},
	{"different lines of a drawing changed on both sides",
		drawing, strings.Replace(drawing, "1", "10", 1), strings.Replace(drawing, "2", "20", 1), conflicting},
	{"different lines of a drawing in a list",
		"- a\n\n  ```\n  1\n\n  2\n  ```\n- b\n", "- a\n\n  ```\n  10\n\n  2\n  ```\n- b\n", "- a\n\n  ```\n  1\n\n  20\n  ```\n- b\n", conflicting},
	{"a drawing in a list and the next item",
		"- a\n\n  ```\n  1\n  2\n  ```\n- b\n", "- a\n\n  ```\n  10\n  2\n  ```\n- b\n", "- a\n\n  ```\n  1\n  2\n  ```\n- B\n", "- a\n\n  ```\n  10\n  2\n  ```\n- B\n"},
	{"different lines of a drawing in a quote",
		"> ~~~\n> 1\n> 2\n> ~~~\n", "> ~~~\n> 10\n> 2\n> ~~~\n", "> ~~~\n> 1\n> 20\n> ~~~\n", conflicting},
	{"after a block that is never closed in a quote",
		"> ```\n> 1\n\na\n\nb\n", "> ```\n> 1\n\nA\n\nb\n", "> ```\n> 1\n\na\n\nB\n", "> ```\n> 1\n\nA\n\nB\n"},
	{"after a block that is never closed",
		"```\n1\n\na\n\nb\n", "```\n1\n\nA\n\nb\n", "```\n1\n\na\n\nB\n", conflicting},
	{"before a block that is never closed",
		"a\n\n```\n1\n", "A\n\n```\n1\n", "a\n\n```\n1\n2\n", "A\n\n```\n1\n2\n"},
	{"their addition would swallow mine",
		"a\n", "a\n```\ntheirs\n", "a\nmine\n", conflicting},
	{"lines put into a block that the other side corrected",
		"a\nb\nc\n", "```\na\nb\nc\n```\n", "a\nB\nc\n", conflicting},
	{"four spaces make a fence plain text",
		"a\n\n    ```\n    1\n    2\n", "a\n\n    ```\n    10\n    2\n", "a\n\n    ```\n    1\n    20\n", "a\n\n    ```\n    10\n    20\n"},
	{"a comment removed around a fence",
		"<!--\n```\n-->\na\n\nb\n", "```\na\n\nb\n", "<!--\n```\n-->\na\n\nB\n", conflicting},

	{"saved on Windows, corrected elsewhere",
		"a\nb\nc\n", "a\nB\nc\n", "a\r\nb\r\nc\r\n", "a\r\nB\nc\r\n"},
	{"saved on Windows with a correction, and an addition",
		"a\nb\nc\n", "a\nb\nc\nd\n", "A\r\nb\r\nc\r\n", "A\r\nb\r\nc\r\nd\n"},
	{"saved on Windows with the same correction",
		"a\nb\nc\n", "a\nB\nc\nd\n", "a\r\nB\r\nc\r\n", "a\r\nB\r\nc\r\nd\n"},
	{"line ends changed on both sides",
		"a\nb\nc\n", "a\r\nb\r\nc", "a\r\nb\r\nc\r\nd\r\n", "a\r\nb\r\nc\r\nd\r\n"},
	{"additions to a note from Windows without a last line end",
		"a\r\nb", "a\r\nb\r\ntheirs", "a\r\nb\r\nmine", "a\r\nb\r\ntheirs\r\n\r\nmine"},
	{"a drawing saved on Windows, text corrected elsewhere",
		drawing + "a\n", drawing + "A\n", strings.ReplaceAll(drawing+"a\n", "\n", "\r\n"), strings.ReplaceAll(drawing, "\n", "\r\n") + "A\n"},
	{"the last line end removed, and an addition at the start",
		"a\nb\n", "a\nb", "new\na\nb\n", "new\na\nb"},
	{"a divider as the first line", "x\n", "---\n\nx\n", "b\n\nx\n", "---\n\nb\n\nx\n"},
	{"a divider right below a small heading", "x\n\n", "x\n\n### b\n---\n", "x\n\n### d\n", "x\n\n### b\n---\n\n### d\n"},
	{"a divider right below a row", "x\n\n", "x\n\n| c |\n---\n", "x\n\n### d\n", "x\n\n| c |\n---\n\n### d\n"},
	{"a divider right below another", "x\n\n", "x\n\n---\n---\n", "x\n\n### d\n", "x\n\n---\n---\n\n### d\n"},
	{"text right below a divider", "x\n", "x\n\n---\nsun\n", "x\n\n### d\n", "x\n\n---\nsun\n\n### d\n"},
	{"a small heading below an underlined one", "x\n", "x\n\nTue\n---\nsun\n", "x\n\n### d\n", conflicting},
}

// additionCase has two additions at the same place, and the result with each of them as theirs.
type additionCase struct {
	name, common, one, other string
	oneFirst, otherFirst     string
}

// dayCases have headings of level 2, and must give the same with other levels.
var dayCases = []additionCase{
	{"new days",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n## Tue\n\nsun\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n## Wed\n\nsnow\n\n## Tue\n\nsun\n"},
	{"dividers between",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n---\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n---\n\n## Wed\n\nsnow\n\n## Tue\n\nsun\n"},
	{"dividers after each",
		"## Mon\n\nrain\n\n---\n", "## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n\n---\n", "## Mon\n\nrain\n\n---\n\n## Wed\n\nsnow\n\n---\n",
		"## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Wed\n\nsnow\n\n---\n",
		"## Mon\n\nrain\n\n---\n\n## Wed\n\nsnow\n\n---\n\n## Tue\n\nsun\n\n---\n"},
	{"dividers between, two days and one",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Thu\n\nfog\n", "## Mon\n\nrain\n\n---\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Thu\n\nfog\n\n## Wed\n\nsnow\n",
		"## Mon\n\nrain\n\n---\n\n## Wed\n\nsnow\n\n## Tue\n\nsun\n\n---\n\n## Thu\n\nfog\n"},
	{"the same new day",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n## Tue\n\nletter\n",
		"## Mon\n\nrain\n\n## Tue\n\nsun\n\nletter\n",
		"## Mon\n\nrain\n\n## Tue\n\nletter\n\nsun\n"},
	{"the same new day after a divider",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\n---\n\n## Tue\n\nletter\n",
		"## Mon\n\nrain\n\n---\n\n## Tue\n\nsun\n\nletter\n",
		"## Mon\n\nrain\n\n---\n\n## Tue\n\nletter\n\nsun\n"},
	{"a new day and a line for the last one",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n", "## Mon\n\nrain\n\nmore\n",
		conflicting,
		"## Mon\n\nrain\n\nmore\n\n## Tue\n\nsun\n"},
	{"a divider with text and a new day",
		"## Mon\n\nrain\n", "## Mon\n\nrain\n\n---\n\nwalked home\n", "## Mon\n\nrain\n\n## Tue\n\nsun\n",
		"## Mon\n\nrain\n\n---\n\nwalked home\n\n## Tue\n\nsun\n",
		conflicting},
	{"newest first, new days",
		"Journal\n\n## Mon\n\nrain\n", "Journal\n\n## Tue\n\nsun\n\n## Mon\n\nrain\n", "Journal\n\n## Wed\n\nsnow\n\n## Mon\n\nrain\n",
		"Journal\n\n## Tue\n\nsun\n\n## Wed\n\nsnow\n\n## Mon\n\nrain\n",
		"Journal\n\n## Wed\n\nsnow\n\n## Tue\n\nsun\n\n## Mon\n\nrain\n"},
	{"newest first, dividers between",
		"Journal\n\n## Mon\n\nrain\n", "Journal\n\n## Tue\n\nsun\n\n---\n\n## Mon\n\nrain\n", "Journal\n\n## Wed\n\nsnow\n\n---\n\n## Mon\n\nrain\n",
		"Journal\n\n## Tue\n\nsun\n\n---\n\n## Wed\n\nsnow\n\n---\n\n## Mon\n\nrain\n",
		"Journal\n\n## Wed\n\nsnow\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Mon\n\nrain\n"},
	{"newest first, dividers before each",
		"Journal\n\n---\n\n## Mon\n\nrain\n", "Journal\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Mon\n\nrain\n", "Journal\n\n---\n\n## Wed\n\nsnow\n\n---\n\n## Mon\n\nrain\n",
		"Journal\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Wed\n\nsnow\n\n---\n\n## Mon\n\nrain\n",
		"Journal\n\n---\n\n## Wed\n\nsnow\n\n---\n\n## Tue\n\nsun\n\n---\n\n## Mon\n\nrain\n"},
}

var additionCases = []additionCase{
	{"days without headings, dividers between",
		"Mon\nrain\n", "Mon\nrain\n\n---\n\nTue\nsun\n", "Mon\nrain\n\n---\n\nWed\nsnow\n",
		"Mon\nrain\n\n---\n\nTue\nsun\n\nWed\nsnow\n",
		"Mon\nrain\n\n---\n\nWed\nsnow\n\nTue\nsun\n"},
	{"days without headings, newest first, dividers between",
		"Mon\nrain\n", "Tue\nsun\n\n---\n\nMon\nrain\n", "Wed\nsnow\n\n---\n\nMon\nrain\n",
		"Tue\nsun\n\n---\n\nWed\nsnow\n\n---\n\nMon\nrain\n",
		"Wed\nsnow\n\n---\n\nTue\nsun\n\n---\n\nMon\nrain\n"},
	{"tasks",
		"- [ ] a\n", "- [ ] a\n- [ ] b\n", "- [ ] a\n- [ ] c\n",
		"- [ ] a\n- [ ] b\n- [ ] c\n",
		"- [ ] a\n- [ ] c\n- [ ] b\n"},
	{"tasks with parts",
		"- [ ] a\n", "- [ ] a\n- [ ] b\n  - [ ] b1\n", "- [ ] a\n- [ ] c\n  - [ ] c1\n",
		"- [ ] a\n- [ ] b\n  - [ ] b1\n- [ ] c\n  - [ ] c1\n",
		"- [ ] a\n- [ ] c\n  - [ ] c1\n- [ ] b\n  - [ ] b1\n"},
	{"items",
		"- a\n", "- a\n- b\n", "- a\n- c\n",
		"- a\n- b\n- c\n",
		"- a\n- c\n- b\n"},
	{"numbered items",
		"1. a\n", "1. a\n2. b\n", "1. a\n2. c\n",
		"1. a\n2. b\n2. c\n",
		"1. a\n2. c\n2. b\n"},
	{"nested items",
		"- a\n  - b\n", "- a\n  - b\n  - c\n", "- a\n  - b\n  - d\n",
		"- a\n  - b\n  - c\n  - d\n",
		"- a\n  - b\n  - d\n  - c\n"},
	{"a nested item and an item",
		"- a\n  - b\n", "- a\n  - b\n  - c\n", "- a\n  - b\n- d\n",
		"- a\n  - b\n  - c\n- d\n",
		conflicting},
	{"items, and an empty one after one of them",
		"- a\n", "- a\n- b\n- \n", "- a\n- c\n",
		"- a\n- b\n- \n- c\n",
		"- a\n- c\n- b\n- \n"},
	{"items, and an empty one after each",
		"- a\n", "- a\n- b\n- \n", "- a\n- c\n- \n",
		"- a\n- b\n- \n- c\n- \n",
		"- a\n- c\n- \n- b\n- \n"},
	{"tasks, and an empty one after one of them",
		"- [ ] a\n", "- [ ] a\n- [ ] b\n- [ ] \n", "- [ ] a\n- [ ] c\n",
		"- [ ] a\n- [ ] b\n- [ ] \n- [ ] c\n",
		"- [ ] a\n- [ ] c\n- [ ] b\n- [ ] \n"},
	{"an empty item and an item",
		"- a\n", "- a\n- \n", "- a\n- c\n",
		"- a\n- \n- c\n",
		"- a\n- c\n- \n"},
	{"items after an empty one",
		"- a\n- \n", "- a\n- \n- b\n", "- a\n- \n- c\n",
		"- a\n- \n- b\n- c\n",
		"- a\n- \n- c\n- b\n"},
	{"paragraphs",
		"a\n", "a\n\nb\n", "a\n\nc\n",
		"a\n\nb\n\nc\n",
		"a\n\nc\n\nb\n"},
	{"paragraphs without a last line end",
		"a", "a\n\nb", "a\n\nc",
		"a\n\nb\n\nc",
		"a\n\nc\n\nb"},
	{"lines",
		"a\n", "a\nb\n", "a\nc\n",
		"a\nb\n\nc\n",
		"a\nc\n\nb\n"},
	{"lines without a last line end",
		"a", "a\nb", "a\nc",
		"a\nb\n\nc",
		"a\nc\n\nb"},
	{"items without a last line end",
		"- a", "- a\n- b", "- a\n- c",
		"- a\n- b\n- c",
		"- a\n- c\n- b"},
	{"an item and a paragraph",
		"a\n", "a\n\n- b\n", "a\n\nc\n",
		"a\n\n- b\n\nc\n",
		"a\n\nc\n\n- b\n"},
	{"dividers with text",
		"a\n", "a\n\n---\n\nb\n", "a\n\n---\n\nc\n",
		"a\n\n---\n\nb\n\nc\n",
		"a\n\n---\n\nc\n\nb\n"},
	{"a divider with text and a paragraph",
		"a\n", "a\n\n---\n\nb\n", "a\n\nc\n",
		"a\n\n---\n\nb\n\nc\n",
		"a\n\nc\n\n---\n\nb\n"},
	{"a divider with text and an item",
		"- a\n", "- a\n\n---\n\nb\n", "- a\n- c\n",
		"- a\n\n---\n\nb\n\n- c\n",
		"- a\n- c\n\n---\n\nb\n"},
	{"lines at the top",
		"x\n", "b\nx\n", "c\nx\n",
		"b\n\nc\nx\n",
		"c\n\nb\nx\n"},
	{"items at the top",
		"# Inbox\n\n- x\n", "# Inbox\n\n- b\n- x\n", "# Inbox\n\n- c\n- x\n",
		"# Inbox\n\n- b\n- c\n- x\n",
		"# Inbox\n\n- c\n- b\n- x\n"},
	{"paragraphs at the top",
		"# Inbox\n\nx\n", "# Inbox\n\nb\n\nx\n", "# Inbox\n\nc\n\nx\n",
		"# Inbox\n\nb\n\nc\n\nx\n",
		"# Inbox\n\nc\n\nb\n\nx\n"},
	{"blocks with dividers at the top",
		"# Inbox\n\nx\n", "# Inbox\n\nb\n\n---\n\nx\n", "# Inbox\n\nc\n\n---\n\nx\n",
		"# Inbox\n\nb\n\n---\n\nc\n\n---\n\nx\n",
		"# Inbox\n\nc\n\n---\n\nb\n\n---\n\nx\n"},
	{"items with a second line at the top",
		"- x\n", "- b\n  see b\n- x\n", "- c\n  see c\n- x\n",
		"- b\n  see b\n\n- c\n  see c\n- x\n",
		"- c\n  see c\n\n- b\n  see b\n- x\n"},
	{"headings in an empty note",
		"", "# T\n\na\n", "# U\n\nb\n",
		"# T\n\na\n\n# U\n\nb\n",
		"# U\n\nb\n\n# T\n\na\n"},
	{"a heading and a line in an empty note",
		"", "# T\n\na\n", "b\n",
		conflicting,
		"b\n\n# T\n\na\n"},
	{"sections with parts",
		"# P\n", "# P\n\n## A\n\n### A1\n\na\n", "# P\n\n## B\n\n### B1\n\nb\n",
		"# P\n\n## A\n\n### A1\n\na\n\n## B\n\n### B1\n\nb\n",
		"# P\n\n## B\n\n### B1\n\nb\n\n## A\n\n### A1\n\na\n"},
	{"a new section and an item for the last one",
		"## L\n\n- a\n", "## L\n\n- a\n\n## M\n\n- m\n", "## L\n\n- a\n- b\n",
		conflicting,
		"## L\n\n- a\n- b\n\n## M\n\n- m\n"},
	{"a section underlined with --- and a line",
		"Mon\n", "Mon\n\nTue\n---\nsun\n", "Mon\n\nmore\n",
		conflicting,
		"Mon\n\nmore\n\nTue\n---\nsun\n"},
	{"a line above --- is no heading if it is an item",
		"- a\n", "- a\n- b\n---\n", "- a\nc\n",
		"- a\n- b\n---\n\nc\n",
		"- a\nc\n\n- b\n---\n"},
	{"only --- under the last line, and a line",
		"Mon\n", "Mon\n---\nsun\n", "Mon\nmore\n",
		conflicting,
		"Mon\nmore\n\n---\nsun\n"},
	{"a section underlined with === and a line",
		"Mon\n", "Mon\n\nTue\n===\nsun\n", "Mon\n\nmore\n",
		conflicting,
		"Mon\n\nmore\n\nTue\n===\nsun\n"},
	{"a line above === is no heading if it is an item",
		"- a\n", "- a\n- b\n===\n", "- a\nc\n",
		"- a\n- b\n===\n\nc\n",
		"- a\nc\n\n- b\n===\n"},
	{"only === under the last line, and a line",
		"Mon\n", "Mon\n===\nsun\n", "Mon\nmore\n",
		conflicting,
		"Mon\nmore\n\n===\nsun\n"},
	{"a divider after each block, and a heading underlined with ---",
		"x\n\n", "x\n\nTue\n---\nsun\n\n---\n", "x\n\nb\n\n---\n",
		conflicting,
		"x\n\nb\n\n---\n\nTue\n---\nsun\n\n---\n"},
	{"a divider after a heading, a row and another divider",
		"x\n\n", "x\n\n### b\n---\n| c |\n---\n---\n", "x\n\n### d\n",
		"x\n\n### b\n---\n| c |\n---\n---\n\n### d\n",
		"x\n\n### d\n\n### b\n---\n| c |\n---\n---\n"},
}

func TestText(t *testing.T) {
	check := func(name, common, theirs, mine, want string) {
		t.Run(name, func(t *testing.T) {
			merged, ok := Text(&common, theirs, mine)
			if !ok {
				merged = conflicting
			}
			if merged != want {
				t.Errorf("got\n%q, want\n%q", merged, want)
			}
		})
	}
	for _, c := range textCases {
		check(c.name, c.common, c.theirs, c.mine, c.merged)
	}
	cases := slices.Clone(additionCases)
	for _, heading := range []string{"# ", "## ", "### "} {
		for _, c := range dayCases {
			level := func(text string) string { return strings.ReplaceAll(text, "## ", heading) }
			cases = append(cases, additionCase{heading + c.name, level(c.common), level(c.one), level(c.other), level(c.oneFirst), level(c.otherFirst)})
		}
	}
	onWindows := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	for _, c := range cases {
		check(c.name, c.common, c.one, c.other, c.oneFirst)
		check(c.name+", exchanged", c.common, c.other, c.one, c.otherFirst)
		check(c.name+", on Windows", onWindows(c.common), onWindows(c.one), onWindows(c.other), onWindows(c.oneFirst))
		check(c.name+", exchanged, on Windows", onWindows(c.common), onWindows(c.other), onWindows(c.one), onWindows(c.otherFirst))
	}
}

func TestTextWithoutCommonVersion(t *testing.T) {
	for _, c := range []struct {
		theirs, mine string
		ok           bool
	}{{"a\nb\n", "a\nb\n", true}, {"a\nb\n", "a\r\nb", true}, {"a\nb\n", "a\n", false}, {"", "a", false}} {
		merged, ok := Text(nil, c.theirs, c.mine)
		if ok != c.ok || ok && merged != c.theirs {
			t.Errorf("%q and %q: got %q, %v", c.theirs, c.mine, merged, ok)
		}
	}
}

func TestTheSameLinesMovedByBothSides(t *testing.T) {
	common := "x\n\na\n\nb\n"
	merged, ok := Text(&common, "a\n\nb\n\nx\n", "a\n\nb\n\nx\n\nmine\n")
	if !ok || merged != "a\n\nb\n\nx\n\nmine\n" {
		t.Errorf("got %q, %v", merged, ok)
	}
}

func TestTheSameChangeGetsTheSamePlace(t *testing.T) {
	const empty, first, second, last = 0, 1, 2, 3
	for _, c := range []struct {
		name          string
		common, other []int32
		found, want   []change
	}{
		{"added", []int32{first, empty, last}, []int32{first, empty, second, empty, last}, []change{{1, 1, 1, 3}}, []change{{2, 2, 2, 4}}},
		{"removed", []int32{first, empty, second, empty, last}, []int32{first, empty, last}, []change{{1, 3, 1, 1}}, []change{{2, 4, 2, 2}}},
		{"added at the end", []int32{first, empty}, []int32{first, empty, second, empty}, []change{{1, 1, 1, 3}}, []change{{2, 2, 2, 4}}},
		{"next to another change", []int32{empty, first}, []int32{empty, empty, second}, []change{{0, 0, 0, 1}, {1, 2, 2, 3}}, []change{{1, 2, 1, 3}}},
	} {
		if got := moveDown(c.found, c.common, c.other); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// internal/notes reads what is nested more deeply as text too.
func TestVeryDeepBlocksAreText(t *testing.T) {
	for depth, want := range map[int]int{deepestNesting: 1, deepestNesting + 1: 0} {
		if found, ok := codeBlocks(strings.Repeat("- ", depth) + "```\na\n"); len(found) != want || !ok {
			t.Errorf("%d lists: %d blocks, %v, want %d", depth, len(found), ok, want)
		}
	}
}
