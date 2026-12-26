package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func (p *program) historyCommand() *cobra.Command {
	command := p.notesCommand("history NOTE", "List the revisions of a note, the latest first",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			note, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			revisions, err := v.revisions(ctx, note.ID)
			if err != nil {
				return result{}, err
			}
			var text strings.Builder
			for _, revision := range revisions {
				marks := ""
				if revision.Deleted {
					marks += "  (in the trash)"
				}
				if revision.Hidden {
					marks += "  (hidden)"
				}
				fmt.Fprintf(&text, "%s  %s  %s  %s%s\n", revision.ID, localTime(revision.Created), revision.Title, revision.Author, marks)
			}
			return result{data: exchange.ListOf(revisions, exchange.NewRevisionSummary), text: text.String()}, nil
		})
	command.AddCommand(p.notesCommand("show REVISION", "Show a note as it was at a revision",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			revision, err := v.notes.Revision(ctx, v.viewer, strings.ToUpper(arguments[0]))
			if err != nil {
				return result{}, err
			}
			content := revision.Content
			asNote := notes.Note{RevisionID: revision.ID, Body: content.Body, Aliases: content.Aliases, Properties: content.Properties,
				Summary: notes.Summary{ID: revision.NoteID, Title: content.Title, Kind: content.Kind, Hidden: revision.Hidden}}
			return result{data: exchange.NewRevision(revision), text: revisionText(asNote, revision)}, nil
		}))
	return command
}

// revisions returns the whole history of a note.
func (v *vault) revisions(ctx context.Context, id string) (all []notes.RevisionSummary, err error) {
	for {
		found, err := v.notes.Revisions(ctx, v.viewer, id, notes.Page{Offset: len(all), Limit: notes.MaxPageSize})
		if err != nil {
			return nil, err
		}
		all = append(all, found.Revisions...)
		if len(found.Revisions) < notes.MaxPageSize {
			return all, nil
		}
	}
}

func revisionText(asNote notes.Note, revision notes.Revision) string {
	asNote.Created, asNote.Updated = revision.Created, revision.Created
	return fmt.Sprintf("As it was on %s:\n\n%s", localTime(revision.Created), noteText(asNote))
}

func (p *program) revertCommand() *cobra.Command {
	return p.changeCommand("revert NOTE REVISION", "Bring back the content of an earlier revision, as a new revision", "Reverted",
		(*vault).find, func(ctx context.Context, v *vault, note notes.Note, from string, arguments []string) (notes.Note, error) {
			return v.notes.Revert(ctx, v.viewer, note.ID, from, strings.ToUpper(arguments[1]))
		})
}
