package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func (p *program) convertCommand() *cobra.Command {
	var isDryRun bool
	command := forOwner(p.notesCommand("convert", "Give the notes of knoten 1 the kinds and types of knoten 2. Do it once, on one device",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			run := v.notes.Convert
			if isDryRun {
				run = v.notes.PlanConversion
			}
			done, err := run(ctx, v.viewer)
			if err != nil && isDryRun {
				return result{}, err
			}
			if err != nil {
				return result{}, extend(err, fmt.Sprintf("Converted until then: %s. Run `knoten convert` again for the others", countOf(&done.Notes)), nil)
			}
			outcome := result{data: exchange.NewConversion(done, isDryRun), text: describeConversion(done, isDryRun)}
			if len(done.Refused) > 0 {
				outcome.code = exitUserError
			}
			return outcome, nil
		}))
	command.Flags().BoolVar(&isDryRun, "dry-run", false, "only report what would happen")
	return command
}

func describeConversion(done notes.Conversion, isDryRun bool) string {
	var text strings.Builder
	switch {
	case done.Notes == 0 && len(done.Refused) == 0:
		text.WriteString("Nothing to convert: no note has a kind of knoten 1. If another device has converted them, sync brought the result\n")
	case isDryRun:
		fmt.Fprintf(&text, "Nothing was changed. A conversion would change %s:\n", countOf(&done.Notes))
	default:
		fmt.Fprintf(&text, "Converted %s:\n", countOf(&done.Notes))
	}
	for _, change := range done.Changes {
		became := change.Kind
		if change.Type != "" {
			became += " of the type " + change.Type
		}
		fmt.Fprintf(&text, "  %6d  %s → %s\n", change.Notes, change.OldKind, became)
	}
	if done.Hidden > 0 {
		fmt.Fprintf(&text, "Hidden, and they stay hidden: %d of them\n", done.Hidden)
	}
	if done.InTrash > 0 {
		fmt.Fprintf(&text, "In the trash, and they stay there: %d of them\n", done.InTrash)
	}
	if done.OldValues > 0 {
		fmt.Fprintf(&text, "With a type or a date that did not fit, which is kept as old-type or old-date: %d of them\n", done.OldValues)
	}
	for _, name := range done.MissingTypes {
		fmt.Fprintf(&text, "The schema has no type %s any more, so these notes go to the inbox. To avoid that, add the type before the conversion\n", name)
	}
	if len(done.Refused) > 0 {
		fmt.Fprintf(&text, "\nNOT CONVERTED: %s\n", countOf(new(len(done.Refused))))
		for _, refused := range done.Refused {
			fmt.Fprintf(&text, "%s    %s\n", summaryLine(refused.Summary), refused.Reason)
		}
	}
	if done.ToRepair.Total > 0 {
		describeToRepair(&text, done.ToRepair, isDryRun)
	}
	return text.String()
}

func describeToRepair(text *strings.Builder, toRepair notes.PageOf[notes.Misfit], isDryRun bool) {
	fmt.Fprintf(text, "\nTo repair, because something is missing or does not fit the schema: %s\n", countOf(&toRepair.Total))
	shown := toRepair.Items[:min(shownPerKind, len(toRepair.Items))]
	for _, misfit := range shown {
		text.WriteString(misfitText(misfit))
	}
	if more := toRepair.Total - len(shown); more > 0 {
		advice := "`knoten problems` lists them"
		if isDryRun {
			advice = "--json lists them"
		}
		fmt.Fprintf(text, "and %d more. %s\n", more, advice)
	}
}
