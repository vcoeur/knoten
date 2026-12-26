package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/vcoeur/knoten/internal/notes"
)

// result is what a command that ended has to say.
type result struct {
	data any    // For --json.
	text string // For people.
	code int
}

func (p *program) reportResult(outcome result) int {
	var err error
	if p.json {
		err = writeJSON(p.output, outcome.data)
	} else {
		_, err = io.WriteString(p.output, printable(outcome.text))
	}
	if err != nil {
		fmt.Fprintln(p.errors, printable(fmt.Sprintf("Error: the command has ended, but its result cannot be written: %v", err)))
		return exitSystemError
	}
	return outcome.code
}

func (p *program) reportFailure(ctx context.Context, failure error) int {
	kind := kindWhen(ctx, failure)
	if !p.json {
		fmt.Fprintln(p.errors, printable("Error: "+p.message(failure)))
		return kind.code
	}
	if err := writeJSON(p.output, p.errorDocument(ctx, failure)); err != nil {
		return exitSystemError
	}
	return kind.code
}

// writeJSON writes one document on one line. The control characters that JSON allows in texts are escaped, because a
// terminal would obey them.
func writeJSON(output io.Writer, document any) error {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(document); err != nil {
		return err
	}
	_, err := io.WriteString(output, replaceRunes(encoded.String(), func(r rune) string {
		if r != '\n' && isUnsafe(r) {
			return fmt.Sprintf(`\u%04x`, r)
		}
		return ""
	}))
	return err
}

// printable makes a text safe for a terminal. Everything that is printed for people goes through it.
func printable(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n")
	return replaceRunes(text, func(r rune) string {
		if r != '\n' && r != '\t' && isUnsafe(r) {
			return "\uFFFD"
		}
		return ""
	})
}

// isUnsafe tells the characters that change a terminal, or the order in which it shows a text.
func isUnsafe(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }

// replaceRunes replaces the characters for which replacement returns something.
func replaceRunes(text string, replacement func(rune) string) string {
	var replaced strings.Builder
	replaced.Grow(len(text))
	for _, r := range text {
		if other := replacement(r); other != "" {
			replaced.WriteString(other)
		} else {
			replaced.WriteRune(r)
		}
	}
	return replaced.String()
}

// moment is a date in JSON: RFC 3339, UTC, always with milliseconds.
type moment time.Time

func (m moment) MarshalJSON() ([]byte, error) {
	return []byte(time.Time(m).UTC().Format(`"2006-01-02T15:04:05.000Z"`)), nil
}

func localTime(date time.Time) string { return date.Local().Format("2006-01-02 15:04") }

type list[T any] struct {
	Data  []T `json:"data"`
	Total int `json:"total"`
}

// listOf describes every item of a complete list.
func listOf[From, To any](items []From, describe func(From) To) list[To] {
	described := make([]To, 0, len(items))
	for _, item := range items {
		described = append(described, describe(item))
	}
	return list[To]{described, len(described)}
}

type summaryDocument struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Kind    string  `json:"kind"`
	Hidden  bool    `json:"hidden"`
	Created moment  `json:"created"`
	Updated moment  `json:"updated"`
	Deleted *moment `json:"deleted"`
}

func describeSummary(note notes.Summary) summaryDocument {
	document := summaryDocument{note.ID, note.Title, note.Kind, note.Hidden, moment(note.Created), moment(note.Updated), nil}
	if !note.Deleted.IsZero() {
		deleted := moment(note.Deleted)
		document.Deleted = &deleted
	}
	return document
}

type revisedDocument struct {
	summaryDocument
	Revision string `json:"revision"`
}

// savedDocument answers a change. It leaves out the body, which the caller has just written.
type savedDocument struct {
	revisedDocument
	Changed bool `json:"changed"` // False if the note was already like that, so nothing was saved.
}

type contentDocument struct {
	Body       string           `json:"body"`
	Aliases    []string         `json:"aliases"`
	Properties notes.Properties `json:"properties"`
}

type noteDocument struct {
	revisedDocument
	contentDocument
}

func describeNote(note notes.Note) noteDocument {
	return noteDocument{revisedDocument{describeSummary(note.Summary), note.RevisionID}, contentDocument{note.Body, note.Aliases, note.Properties}}
}

// saved is the result of a command that changed one note, which had the revision before, or none.
func saved(done string, note notes.Note, before string) result {
	isChanged := note.RevisionID != before
	if !isChanged {
		done = "Nothing changed, so nothing was saved:"
	}
	document := savedDocument{revisedDocument{describeSummary(note.Summary), note.RevisionID}, isChanged}
	return result{data: document, text: fmt.Sprintf("%s %q\n  id        %s\n  revision  %s\n", done, note.Title, note.ID, note.RevisionID)}
}

func summaryLine(note notes.Summary) string {
	mark := ""
	if note.Hidden {
		mark = "  (hidden)"
	}
	return fmt.Sprintf("%s  %s  %-10s  %s%s\n", note.ID, localTime(note.Updated), note.Kind, note.Title, mark)
}

// summaries is a page of a list of notes.
func summaries(found []notes.Summary, total int, page notes.Page) result {
	document := listOf(found, describeSummary)
	document.Total = total
	var text strings.Builder
	for _, note := range found {
		text.WriteString(summaryLine(note))
	}
	return result{data: document, text: text.String() + pageLine(len(found), total, page)}
}

// pageLine says that a list goes on.
func pageLine(shown, total int, page notes.Page) string {
	switch {
	case total == 0:
		return "Nothing was found.\n"
	case shown == total:
		return ""
	}
	return fmt.Sprintf("%d of %d, from number %d. Use --limit and --offset for the others.\n", shown, total, page.Offset+1)
}
