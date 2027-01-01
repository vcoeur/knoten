package notes

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// The kinds of notes. The owner defines the types of each of the first four: see Schema. Notes from before version 2 can have any other
// word made of lowercase letters, digits and hyphens.
const (
	// KindSource is for one content that exists outside.
	KindSource = "source"
	// KindLiterature is for what one source says, in the words of the user.
	KindLiterature = "literature"
	// KindNote is for what the user writes.
	KindNote = "note"
	// KindEntity is for a person, an organization, a topic or a thing.
	KindEntity = "entity"
	// KindInbox is for what nobody has sorted yet. It has no rules.
	KindInbox = "inbox"
)

var (
	// ErrBadTitle means that a title or an alias breaks the rules for titles.
	ErrBadTitle = errors.New("not a valid title")
	// ErrBadKind means that a kind is not a plain word.
	ErrBadKind = errors.New("not a valid kind: use lowercase letters, digits and hyphens")
	// ErrBadText means that a text is not valid UTF-8.
	ErrBadText = errors.New("the text is not valid UTF-8")
	// ErrTooLong means that a note, or the name of an attachment, is over one of the limits below. The error names the limit.
	ErrTooLong = errors.New("over a limit")
)

// Limits of a note. Without them, a note could make every later save slow, and other programs give up after waiting 10 s.
// They can be raised later. Lowering one would leave notes that can no longer be edited.
const (
	// MaxBodySize is the most bytes that the body can have: 10 MB, room for a note that holds a drawing.
	MaxBodySize = 10 << 20
	// MaxLines is the most lines that the body can have. The memory needed to read a note follows its lines.
	MaxLines = 500_000
	// MaxDetailsSize is the most bytes that the title, the aliases and the properties can have together.
	MaxDetailsSize = 1 << 20
	// MaxNameSize is the most bytes that a title, an alias, a kind, or the name or media type of an attachment can have. A longer link or tag stays in the text but is
	// not recorded. SQLite reads names in full to compare them, so a few very long ones would slow down every save.
	MaxNameSize = 1000
	// MaxEntries is the most links, tags, aliases and attachments that a note can have together. Links in its properties do not count.
	MaxEntries = 20_000
	// MaxPropertyLinks is how many links of the properties are recorded. Further ones are left out, and no note is refused for them.
	MaxPropertyLinks = 5000
	// MaxPropertyValues is how many values of the properties can be searched for. Further ones are left out, and no note is refused for them.
	MaxPropertyValues = 5000
	// MaxPropertyValuesSize is the most bytes that these values have together, each with its name. A list of short values under a long name would
	// otherwise take many times the size of the note.
	MaxPropertyValuesSize = 1 << 20
	// MaxWords is the most different words that the body can have. SQLite holds them in memory while it adds them to search.
	MaxWords = 100_000
	// MaxTotalWords is the most words that the body can have, repeated ones included. The time to save a note follows it.
	MaxTotalWords = 1_000_000
)

// Shorten cuts a text for a message. Every text that a visitor of the server chose goes through it before a message repeats it. A name
// that is allowed is never cut.
func Shorten(text string) string { return shortenTo(text, MaxNameSize) }

func shortenTo(text string, most int) string {
	if len(text) <= most {
		return text
	}
	return strings.ToValidUTF8(text[:most], "") + "…"
}

// cleanTitle removes the spaces around a title and refuses one that a link could not name.
func cleanTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("%w: it is empty", ErrBadTitle)
	}
	if !utf8.ValidString(title) {
		return "", fmt.Errorf("%w: it is not valid UTF-8", ErrBadTitle)
	}
	if !fitsIndex(title) {
		return "", fmt.Errorf("%w: a title or an alias can have at most %d bytes, also in the form used to compare it", ErrTooLong, MaxNameSize)
	}
	isLineBreakOrControl := func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }
	if strings.ContainsFunc(title, isLineBreakOrControl) {
		return "", fmt.Errorf("%w: it has a line break or a control character", ErrBadTitle)
	}
	for _, mark := range []string{"[[", "]]", "|", "#"} {
		if strings.Contains(title, mark) {
			return "", fmt.Errorf("%w: it contains %s", ErrBadTitle, mark)
		}
	}
	for _, link := range []string{"[[" + title + "]]", "[[" + title + "|text]]"} {
		if read, _ := readNoteLink([]byte(link)); read.target != title {
			return "", fmt.Errorf(`%w: a link cannot name it, because it ends with \ or with a ] that nothing opens`, ErrBadTitle)
		}
	}
	return title, nil
}

// titleKey is equal for titles that differ only in case or in Unicode composition. Accents count.
func titleKey(title string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFD.String(title)))
}

// fitsIndex tells whether a title, or the target of a link, is short enough. Its key can be longer than the title itself.
func fitsIndex(title string) bool {
	return len(title) <= MaxNameSize && len(titleKey(title)) <= MaxNameSize
}

var kindPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

// checkKind accepts more than the kinds above, because sync brings old revisions. Which kinds can be chosen is for judge.
func checkKind(kind string) error {
	if len(kind) > MaxNameSize {
		return fmt.Errorf("%w: its kind has %d bytes, and the most is %d", ErrTooLong, len(kind), MaxNameSize)
	}
	if !kindPattern.MatchString(kind) {
		return fmt.Errorf("%w: %q", ErrBadKind, Shorten(kind))
	}
	return nil
}

// cleanAliases drops repeated aliases and those that say the same as the title.
func cleanAliases(aliases []string, title string) ([]string, error) {
	seen := map[string]bool{titleKey(title): true}
	kept := []string{}
	for _, alias := range aliases {
		alias, err := cleanTitle(alias)
		if err != nil {
			return nil, fmt.Errorf("alias: %w", err)
		}
		if key := titleKey(alias); !seen[key] {
			seen[key] = true
			kept = append(kept, alias)
		}
	}
	return kept, nil
}

// clean applies the rules for the content of a note.
func (c Content) clean() (Content, error) {
	var err error
	if err := c.checkSize(); err != nil { // Before anything that takes long for a large note.
		return Content{}, err
	}
	if c.Title, err = cleanTitle(c.Title); err != nil {
		return Content{}, err
	}
	if c.Aliases, err = cleanAliases(c.Aliases, c.Title); err != nil {
		return Content{}, err
	}
	if c.Kind == "" {
		c.Kind = KindInbox
	}
	if err := checkKind(c.Kind); err != nil {
		return Content{}, err
	}
	if !utf8.ValidString(c.Body) {
		return Content{}, fmt.Errorf("body: %w", ErrBadText)
	}
	return c, nil
}

func (c Content) checkSize() error {
	if len(c.Body) > MaxBodySize {
		return fmt.Errorf("%w: its text has %d bytes, and the most is %d (10 MB)", ErrTooLong, len(c.Body), MaxBodySize)
	}
	lines := strings.Count(c.Body, "\n") // The only line ending for the Markdown reader.
	if c.Body != "" && !strings.HasSuffix(c.Body, "\n") {
		lines++
	}
	if lines > MaxLines {
		return fmt.Errorf("%w: its text has %d lines, and the most is %d", ErrTooLong, lines, MaxLines)
	}
	details := len(c.Title) + len(c.Properties.String())
	for _, alias := range c.Aliases {
		details += len(alias)
	}
	if details > MaxDetailsSize {
		return fmt.Errorf("%w: its title, aliases and properties have %d bytes, and the most is %d (1 MB)", ErrTooLong, details, MaxDetailsSize)
	}
	return nil
}
