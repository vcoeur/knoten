package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/notes"
)

type revisionDocument struct {
	ID       string  `json:"id"` // Of the note, as everywhere.
	Revision string  `json:"revision"`
	Parent   *string `json:"parent"` // Nil for the first revision.
	Created  moment  `json:"created"`
	Author   *string `json:"author"` // Nil for an agent, which is never told.
	Title    string  `json:"title"`
	Hidden   bool    `json:"hidden"`
	Deleted  bool    `json:"deleted"`
}

func describeRevision(revision notes.RevisionSummary) revisionDocument {
	return revisionDocument{revision.NoteID, revision.ID, nilIfEmpty(revision.ParentID), moment(revision.Created),
		nilIfEmpty(revision.Author), revision.Title, revision.Hidden, revision.Deleted}
}

func nilIfEmpty(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func (p *program) historyCommand() *cobra.Command {
	command := p.notesCommand("history NOTE", "List the revisions of a note, the latest first",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			note, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			revisions, err := v.notes.Revisions(ctx, v.viewer, note.ID)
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
			return result{data: listOf(revisions, describeRevision), text: text.String()}, nil
		})
	command.AddCommand(p.notesCommand("show REVISION", "Show a note as it was at a revision",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			revision, err := v.notes.Revision(ctx, v.viewer, strings.ToUpper(arguments[0]))
			if err != nil {
				return result{}, err
			}
			content := revision.Content
			document := struct {
				revisionDocument
				Kind string `json:"kind"`
				contentDocument
			}{describeRevision(revision.RevisionSummary), content.Kind, contentDocument{content.Body, content.Aliases, content.Properties}}
			asNote := notes.Note{RevisionID: revision.ID, Body: content.Body, Aliases: content.Aliases, Properties: content.Properties,
				Summary: notes.Summary{ID: revision.NoteID, Title: content.Title, Kind: content.Kind, Hidden: revision.Hidden}}
			return result{data: document, text: revisionText(asNote, revision)}, nil
		}))
	return command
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
