package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/notes"
)

const (
	inboxKind = "fleeting"
	inboxTag  = "inbox"
)

var inboxFilter = notes.Filter{Kind: inboxKind, Tag: inboxTag}

func (p *program) inboxCommand() *cobra.Command {
	return p.groupCommand("inbox", "Capture something now and sort it later", p.inboxAddCommand(), p.inboxListCommand())
}

func (p *program) inboxAddCommand() *cobra.Command {
	var isText, isFile, isURL bool
	var bodyFile optional
	command := p.command("add [TEXT|FILE|URL]", "Make a note from a text, a file or a web address",
		func(ctx context.Context, caller caller, arguments []string) (result, error) {
			choices := 0
			for _, isChosen := range []bool{isText, isFile, isURL, bodyFile.isSet} {
				if isChosen {
					choices++
				}
			}
			if choices > 1 || (len(arguments) == 1) == bodyFile.isSet {
				return result{}, usageError("give a text, a file or a web address, or else --body-file, and at most one --as flag")
			}
			var subject, text string
			switch {
			case bodyFile.isSet:
				given, err := p.readText(ctx, bodyFile.value, notes.MaxBodySize)
				if err != nil {
					return result{}, err
				}
				subject, text = given, given
			case isFile || !isText && !isURL && isRegularFile(arguments[0]):
				return p.withVault(ctx, caller, func(v *vault) (result, error) {
					file, err := v.upload(ctx, arguments[0], "")
					if err != nil {
						return result{}, err
					}
					return v.capture(ctx, strings.TrimSuffix(file.Name, filepath.Ext(file.Name)), attachmentLink(file))
				})
			case isURL || !isText && webAddress.MatchString(arguments[0]):
				address, err := url.Parse(arguments[0])
				if err != nil || !webAddress.MatchString(arguments[0]) {
					return result{}, usageError("%q is not a web address", arguments[0])
				}
				subject, text = address.Host+address.Path, arguments[0]
			default:
				subject, text = arguments[0], arguments[0]
			}
			if strings.TrimSpace(text) == "" {
				return result{}, usageError("there is nothing to capture: the text is empty")
			}
			return p.withVault(ctx, caller, func(v *vault) (result, error) { return v.capture(ctx, subject, text) })
		})
	flags := command.Flags()
	flags.BoolVar(&isText, "as-text", false, "it is a text, even if a file has this name")
	flags.BoolVar(&isFile, "as-file", false, "it is a file")
	flags.BoolVar(&isURL, "as-url", false, "it is a web address")
	flags.Var(&bodyFile, "body-file", "take the text from the file at `PATH`, or from standard input for -")
	return command
}

var webAddress = regexp.MustCompile(`^https?://\S+$`)

// capture puts the tag first: after the text, an open block of code could swallow it.
func (v *vault) capture(ctx context.Context, subject, text string) (result, error) {
	title := fmt.Sprintf("%s inbox %s", v.program.now().Format("2006-01-02 1504"), slug(subject))
	content := notes.Content{Title: title, Kind: inboxKind, Body: "#" + inboxTag + "\n\n" + text}
	const attempts = 100
	for number := 2; ; number++ {
		note, err := v.notes.Create(ctx, v.viewer, content, false)
		if errors.Is(err, notes.ErrTitleTaken) && number <= attempts {
			content.Title = fmt.Sprintf("%s %d", title, number)
			continue
		}
		if err != nil {
			return result{}, err
		}
		return saved("Captured", note, ""), nil
	}
}

// slug makes the first words of a text fit in a title.
func slug(text string) string {
	const longest = 40 // In characters.
	line, _, _ := strings.Cut(strings.TrimSpace(strings.ToValidUTF8(text, "")), "\n")
	words := strings.FieldsFunc(strings.ToLower(line), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
	joined := strings.Join(words, "-")
	if characters := []rune(joined); len(characters) > longest {
		joined = string(characters[:longest])
		if end := strings.LastIndex(joined, "-"); end > 0 { // Not in the middle of a word.
			joined = joined[:end]
		}
	}
	return cmp.Or(joined, "note")
}

func (p *program) inboxListCommand() *cobra.Command {
	var pages pageFlags
	command := p.notesCommand("list", "List the captured notes that still have the tag #inbox, the last changed first",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			return v.listPage(pages, func(page notes.Page) (notes.NoteList, error) { return v.notes.List(ctx, v.viewer, inboxFilter, page) })
		})
	pages.addTo(command.Flags())
	return command
}
