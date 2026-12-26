package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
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

// writeJSON writes one document on one line.
func writeJSON(output io.Writer, document any) error {
	encoded, err := exchange.Encode(document)
	if err != nil {
		return err
	}
	_, err = io.WriteString(output, encoded)
	return err
}

// printable makes a text safe for a terminal. Everything that is printed for people goes through it.
func printable(text string) string {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n")
	return exchange.ReplaceRunes(text, func(r rune) string {
		if r != '\n' && r != '\t' && isUnsafe(r) {
			return "\uFFFD"
		}
		return ""
	})
}

var isUnsafe = exchange.IsUnsafe

func localTime(date time.Time) string { return date.Local().Format("2006-01-02 15:04") }

// saved is the result of a command that changed one note, which had the revision before, or none.
func saved(done string, note notes.Note, before string) result {
	document := exchange.NewSaved(note, before)
	if !document.Changed {
		done = "Nothing changed, so nothing was saved:"
	}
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
	var text strings.Builder
	for _, note := range found {
		text.WriteString(summaryLine(note))
	}
	return result{data: exchange.NewPage(found, total), text: text.String() + pageLine(len(found), total, page)}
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
