package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// find returns the note with this id, or the live one with this title or alias. There is no other guess: a wrong one
// would change the wrong note.
func (v *vault) find(ctx context.Context, name string) (notes.Note, error) {
	note, err := v.findByID(ctx, name)
	if !errors.Is(err, notes.ErrNotFound) {
		return note, err
	}
	found, err := v.notes.Resolve(ctx, v.viewer, name)
	if errors.Is(err, notes.ErrNotFound) {
		return notes.Note{}, v.addHints(ctx, name, err)
	}
	if err != nil {
		return notes.Note{}, err
	}
	return v.notes.Get(ctx, v.viewer, found.ID)
}

func (v *vault) findByID(ctx context.Context, id string) (notes.Note, error) {
	return v.notes.Get(ctx, v.viewer, strings.ToLower(id))
}

// addHints tells where a note could be that was not found: in the trash, or under a close title.
func (v *vault) addHints(ctx context.Context, name string, err error) error {
	if v.hintsLeft == 0 {
		return err
	}
	v.hintsLeft--
	inTrash, trashErr := v.notes.ResolveTrashed(ctx, v.viewer, name)
	similar, similarErr := v.notes.CloseTitles(ctx, v.viewer, name)
	if err := errors.Join(trashErr, similarErr); err != nil {
		return err
	}
	if len(inTrash) > 0 {
		candidates, ids := []exchange.Candidate{}, []string{}
		for _, note := range inTrash {
			candidates = append(candidates, exchange.NewCandidate(note))
			ids = append(ids, note.ID)
		}
		err = extend(err, fmt.Sprintf("It is in the trash. `knoten read` shows it by its id, and `knoten restore` brings it back: %s", strings.Join(ids, ", ")),
			map[string]any{"in_trash": candidates})
	}
	candidates, titles := []exchange.Candidate{}, []string{}
	for _, note := range similar {
		candidates = append(candidates, exchange.NewCandidate(note))
		titles = append(titles, fmt.Sprintf("%q", note.Title))
	}
	sentence := ""
	if len(titles) > 0 {
		sentence = "Close titles: " + strings.Join(titles, ", ")
	}
	return extend(err, sentence, map[string]any{"close_titles": candidates})
}

// findInTrash is find for the notes in the trash, where several can have one title.
func (v *vault) findInTrash(ctx context.Context, name string) (notes.Note, error) {
	note, err := v.findByID(ctx, name)
	if !errors.Is(err, notes.ErrNotFound) {
		return note, err
	}
	found, err := v.notes.ResolveTrashed(ctx, v.viewer, name)
	if err != nil {
		return notes.Note{}, err
	}
	switch len(found) {
	case 0:
		return notes.Note{}, fmt.Errorf("a note named %q in the trash: %w", name, notes.ErrNotFound)
	case 1:
		return v.notes.Get(ctx, v.viewer, found[0].ID)
	}
	candidates, ids := []exchange.Candidate{}, []string{}
	for _, note := range found {
		candidates = append(candidates, exchange.NewCandidate(note))
		ids = append(ids, fmt.Sprintf("%s (deleted %s)", note.ID, localTime(note.Deleted)))
	}
	return notes.Note{}, &failure{kind: kindAmbiguous, details: map[string]any{"candidates": candidates},
		cause: fmt.Errorf("%d notes in the trash are named %q. Use the id: %s", len(found), name, strings.Join(ids, ", "))}
}

func (p *program) readCommand() *cobra.Command {
	return p.notesCommand("read NOTE", "Show a note, named by its id, its exact title or an alias",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			note, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			return result{data: exchange.NewNote(note), text: noteText(note)}, nil
		})
}

func noteText(note notes.Note) string {
	var text strings.Builder
	line := func(name, value string) { fmt.Fprintf(&text, "%-11s %s\n", name, value) }
	fmt.Fprintf(&text, "%s\n\n", note.Title)
	line("id", note.ID)
	line("revision", note.RevisionID)
	line("kind", note.Kind)
	line("created", localTime(note.Created))
	line("updated", localTime(note.Updated))
	if note.InTrash() {
		line("deleted", localTime(note.Deleted))
	}
	if note.Hidden {
		line("hidden", "agents do not see it")
	}
	if len(note.Aliases) > 0 {
		line("aliases", strings.Join(note.Aliases, "; "))
	}
	if note.Properties != (notes.Properties{}) {
		line("properties", note.Properties.String())
	}
	fmt.Fprintf(&text, "\n%s", note.Body)
	if note.Body != "" && !strings.HasSuffix(note.Body, "\n") {
		text.WriteString("\n")
	}
	return text.String()
}

type pageFlags struct {
	limit, offset int
}

func (f *pageFlags) addTo(flags *pflag.FlagSet) {
	flags.IntVar(&f.limit, "limit", notes.UsualPageSize, fmt.Sprintf("show at most `COUNT` results, up to %d", notes.MaxPageSize))
	flags.IntVar(&f.offset, "offset", 0, "skip the first `COUNT` results")
}

func (f *pageFlags) page() (notes.Page, error) {
	if f.limit < 1 || f.limit > notes.MaxPageSize {
		return notes.Page{}, usageError("--limit must be from 1 to %d", notes.MaxPageSize)
	}
	if f.offset < 0 {
		return notes.Page{}, usageError("--offset cannot be negative")
	}
	return notes.Page{Offset: f.offset, Limit: f.limit}, nil
}

type filterFlags struct {
	plain      notes.Filter
	properties []string
}

func (f *filterFlags) addTo(flags *pflag.FlagSet) {
	flags.StringVar(&f.plain.Kind, "kind", "", "only notes of this `KIND`")
	flags.StringVar(&f.plain.Type, "type", "", "only notes of this `TYPE`")
	flags.StringVar(&f.plain.Tag, "tag", "", "only notes with this `TAG`")
	flags.StringArrayVar(&f.properties, "property", nil, "only notes whose property has this value, as `NAME=VALUE`. A link is found by the title of its note, and a date by its year or month. Can be repeated")
}

func (f *filterFlags) filter() (notes.Filter, error) {
	filter := f.plain
	for _, given := range f.properties {
		property, err := exchange.PropertyFilter(given)
		if err != nil {
			return filter, usageError("--property: %w", err)
		}
		filter.Properties = append(filter.Properties, property)
	}
	return filter, nil
}

func (p *program) listCommand() *cobra.Command {
	var filters filterFlags
	var pages pageFlags
	command := p.notesCommand("list", "List notes, the last changed first", func(ctx context.Context, v *vault, _ []string) (result, error) {
		filter, err := filters.filter()
		if err != nil {
			return result{}, err
		}
		return v.listPage(pages, func(page notes.Page) (notes.NoteList, error) { return v.notes.List(ctx, v.viewer, filter, page) })
	})
	filters.addTo(command.Flags())
	pages.addTo(command.Flags())
	return command
}

func (v *vault) listPage(pages pageFlags, read func(notes.Page) (notes.NoteList, error)) (result, error) {
	page, err := pages.page()
	if err != nil {
		return result{}, err
	}
	found, err := read(page)
	if err != nil {
		return result{}, err
	}
	return summaries(found.Notes, found.Total, page), nil
}

func (p *program) searchCommand() *cobra.Command {
	var filters filterFlags
	var pages pageFlags
	command := p.notesCommand("search QUERY", `Find notes with every word. The last word may be incomplete, and "double quotes" keep words together`,
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			page, err := pages.page()
			if err != nil {
				return result{}, err
			}
			filter, err := filters.filter()
			if err != nil {
				return result{}, err
			}
			found, err := v.notes.Search(ctx, v.viewer, arguments[0], filter, page)
			if err != nil {
				return result{}, err
			}
			var text strings.Builder
			for _, match := range found.Results {
				text.WriteString(summaryLine(match.Summary))
				if excerpt := strings.Join(strings.Fields(match.Excerpt), " "); excerpt != "" {
					fmt.Fprintf(&text, "    %s\n", excerpt)
				}
			}
			return result{data: exchange.NewSearchResults(found), text: text.String() + pageLine(len(found.Results), found.Total, page)}, nil
		})
	filters.addTo(command.Flags())
	pages.addTo(command.Flags())
	return command
}

func (p *program) linksCommand() *cobra.Command {
	return p.notesCommand("links NOTE", "List the links in a note, and where they lead",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			note, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			links, err := v.notes.Links(ctx, v.viewer, note.ID)
			if err != nil {
				return result{}, err
			}
			var text strings.Builder
			for _, link := range links {
				where := "leads nowhere"
				if link.Note != nil {
					where = fmt.Sprintf("%s  %s", link.Note.ID, link.Note.Title)
				}
				fmt.Fprintf(&text, "[[%s]]  →  %s\n", link.Target, where)
			}
			return result{data: exchange.ListOf(links, exchange.NewLink), text: orNothing(text.String())}, nil
		})
}

func orNothing(text string) string {
	if text == "" {
		return "Nothing was found.\n"
	}
	return text
}

func (p *program) backlinksCommand() *cobra.Command {
	return p.notesCommand("backlinks NOTE", "List the notes that link to a note",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			note, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			sources, err := v.notes.Backlinks(ctx, v.viewer, note.ID, notes.WholeList)
			if err != nil {
				return result{}, err
			}
			return summaries(sources.Notes, sources.Total, notes.Page{}), nil
		})
}

func (p *program) unresolvedCommand() *cobra.Command {
	return p.notesCommand("unresolved", "List the links that lead to no note", func(ctx context.Context, v *vault, _ []string) (result, error) {
		links, err := v.notes.UnresolvedLinks(ctx, v.viewer, notes.WholeList)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		for _, link := range links.Items {
			fmt.Fprintf(&text, "[[%s]]  in  %s  %s\n", link.Target, link.From.ID, link.From.Title)
		}
		return result{data: exchange.PageOf(links, exchange.NewUnresolvedLink), text: orNothing(text.String())}, nil
	})
}

func (p *program) tagsCommand() *cobra.Command {
	return p.notesCommand("tags", "List the tags, and how many notes have each", func(ctx context.Context, v *vault, _ []string) (result, error) {
		tags, err := v.notes.Tags(ctx, v.viewer, notes.WholeList)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		for _, tag := range tags.Items {
			fmt.Fprintf(&text, "%6d  #%s\n", tag.Notes, tag.Tag)
		}
		return result{data: exchange.PageOf(tags, exchange.NewTagCount), text: orNothing(text.String())}, nil
	})
}

func (p *program) kindsCommand() *cobra.Command {
	return p.notesCommand("kinds", "List the kinds, and how many notes have each", func(ctx context.Context, v *vault, _ []string) (result, error) {
		kinds, err := v.notes.Kinds(ctx, v.viewer, notes.WholeList)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		for _, kind := range kinds.Items {
			fmt.Fprintf(&text, "%6d  %s\n", kind.Notes, kind.Kind)
		}
		return result{data: exchange.PageOf(kinds, exchange.NewKindCount), text: orNothing(text.String())}, nil
	})
}

func (p *program) duplicatesCommand() *cobra.Command {
	return p.notesCommand("duplicates", "List the notes that share a title. Links lead to the first of each group",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			groups, err := v.notes.EqualTitles(ctx, v.viewer)
			if err != nil {
				return result{}, err
			}
			var text strings.Builder
			for _, group := range groups {
				if text.Len() > 0 {
					text.WriteString("\n")
				}
				for _, note := range group {
					text.WriteString(summaryLine(note))
				}
			}
			return result{data: exchange.ListOf(groups, exchange.NewDuplicate), text: orNothing(text.String())}, nil
		})
}

var directions = []string{string(notes.BothDirections), string(notes.OutOfNotes), string(notes.IntoNotes)}

func (p *program) graphCommand() *cobra.Command {
	var depth int
	var direction string
	const deepest = notes.MaxGraphDepth
	command := p.notesCommand("graph NOTE", "Show the notes around a note, and the links between them",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			if depth < 0 || depth > deepest {
				return result{}, usageError("--depth must be from 0 to %d", deepest)
			}
			if !slices.Contains(directions, direction) {
				return result{}, usageError("--direction must be both, out or in, not %q", direction)
			}
			start, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			found, err := v.notes.Graph(ctx, v.viewer, start.ID, depth, notes.Direction(direction))
			return result{data: exchange.NewGraph(found), text: graphText(found)}, err
		})
	command.Flags().IntVar(&depth, "depth", 1, fmt.Sprintf("follow at most `COUNT` links in a row, up to %d", deepest))
	command.Flags().StringVar(&direction, "direction", directions[0], "follow links out of notes, into them, or both: `out, in or both`")
	return command
}

func graphText(g notes.Graph) string {
	var text strings.Builder
	titles := map[string]string{}
	for _, node := range g.Nodes {
		titles[node.ID] = node.Title
		fmt.Fprintf(&text, "%d  %s  %s\n", node.Distance, node.ID, node.Title)
	}
	for _, edge := range g.Edges {
		fmt.Fprintf(&text, "%s  →  %s\n", titles[edge.From], titles[edge.To])
	}
	if g.MoreNodes {
		fmt.Fprintf(&text, "Only the %d nearest notes are shown.\n", len(g.Nodes))
	}
	if g.MoreEdges {
		text.WriteString("Some links between these notes are left out.\n")
	}
	return text.String()
}
