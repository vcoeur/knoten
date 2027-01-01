package cli

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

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
					return v.capture(ctx, strings.TrimSuffix(file.Name, filepath.Ext(file.Name)), exchange.NewAttachment(file).Link)
				})
			case isURL || !isText && notes.LooksLikeWebAddress(arguments[0]):
				address, isAddress := notes.WebAddressSubject(arguments[0])
				if !isAddress {
					return result{}, usageError("%q is not a web address", arguments[0])
				}
				subject, text = address, arguments[0]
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

func (v *vault) capture(ctx context.Context, subject, text string) (result, error) {
	note, err := v.notes.Capture(ctx, v.viewer, subject, text)
	if err != nil {
		return result{}, err
	}
	return saved("Captured", note, ""), nil
}

func (p *program) inboxListCommand() *cobra.Command {
	var pages pageFlags
	command := p.notesCommand("list", "List the notes of the kind inbox, which nobody has sorted yet, the last changed first",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			return v.listPage(pages, func(page notes.Page) (notes.NoteList, error) { return v.notes.List(ctx, v.viewer, notes.Inbox, page) })
		})
	pages.addTo(command.Flags())
	return command
}
