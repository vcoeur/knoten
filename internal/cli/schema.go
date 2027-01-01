package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// schemaCommand is about the notes, and its child about the commands.
func (p *program) schemaCommand(root *cobra.Command) *cobra.Command {
	command := p.notesCommand("schema", "Show the types and properties that notes can have, and how many notes have each type",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			schema, revisionID, err := v.notes.Schema(ctx, v.viewer)
			if err != nil {
				return result{}, err
			}
			counts, err := v.notes.CountBySchema(ctx, v.viewer)
			document, err := exchange.NewCountedSchema(schema, revisionID, counts, err)
			if err != nil {
				return result{}, err
			}
			return result{data: document, text: schemaText(document)}, nil
		})
	command.AddCommand(p.schemaCommandsCommand(root))
	return command
}

func schemaText(schema exchange.Schema) string {
	var text strings.Builder
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(&text, "    %-9s %s\n", name, value)
		}
	}
	for _, kind := range schema.Kinds {
		fmt.Fprintf(&text, "%s  (%s)\n", kind.Kind, countOf(kind.Notes))
		line("requires", strings.Join(kind.Requires, ", "))
		line("suggests", strings.Join(kind.Suggests, ", "))
		for _, one := range kind.Types {
			fmt.Fprintf(&text, "  %s  (%s)\n", one.Type, countOf(one.Notes))
			line("for", one.MeantFor)
			line("requires", strings.Join(one.Requires, ", "))
			line("suggests", strings.Join(one.Suggests, ", "))
		}
	}
	if slices.ContainsFunc(schema.Kinds, func(kind exchange.SchemaKind) bool { return kind.Notes == nil }) {
		text.WriteString("\nThe notes are not counted, because that takes too long\n")
	}
	if schema.Today != nil {
		fmt.Fprintf(&text, "\nThe note of the day has the type %s\n", *schema.Today)
	}
	text.WriteString("\nProperties\n")
	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		fmt.Fprintf(&text, "  %-14s %s\n", name, propertyText(schema.Properties[name]))
	}
	return text.String()
}

func countOf(notes *int) string {
	switch {
	case notes == nil:
		return "not counted"
	case *notes == 1:
		return "1 note"
	}
	return fmt.Sprintf("%d notes", *notes)
}

func propertyText(property exchange.SchemaProperty) string {
	text := property.Form
	if property.Several {
		text += ", one or several"
	}
	if property.To != nil {
		text += ", to " + property.To.Kind
		if len(property.To.Types) > 0 {
			text += ": " + strings.Join(property.To.Types, ", ")
		}
	}
	if property.Fixed {
		text += "  (used by knoten)"
	}
	return text
}

func (p *program) problemsCommand() *cobra.Command {
	var pages pageFlags
	command := p.notesCommand("problems", "List the notes that do not fit the schema, and why, the last created first",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			page, err := pages.page()
			if err != nil {
				return result{}, err
			}
			found, err := v.notes.Misfits(ctx, v.viewer, page)
			if err != nil {
				return result{}, err
			}
			var text strings.Builder
			for _, misfit := range found.Items {
				text.WriteString(misfitText(misfit))
			}
			return result{data: exchange.PageOf(found, exchange.NewMisfit), text: text.String() + pageLine(len(found.Items), found.Total, page)}, nil
		})
	pages.addTo(command.Flags())
	return command
}

func misfitText(misfit notes.Misfit) string {
	var text strings.Builder
	text.WriteString(summaryLine(misfit.Summary))
	for _, problem := range misfit.Problems {
		fmt.Fprintf(&text, "    %s\n", problem)
	}
	if misfit.MoreProblems > 0 {
		fmt.Fprintf(&text, "    and %d more\n", misfit.MoreProblems)
	}
	return text.String()
}
