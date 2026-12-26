package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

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

// candidate is a note that the user may have meant.
type candidate struct {
	ID    string `json:"id"`
	Title string `json:"title"`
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
		candidates, ids := []candidate{}, []string{}
		for _, note := range inTrash {
			candidates = append(candidates, candidate{note.ID, note.Title})
			ids = append(ids, note.ID)
		}
		err = extend(err, fmt.Sprintf("It is in the trash. `knoten read` shows it by its id, and `knoten restore` brings it back: %s", strings.Join(ids, ", ")),
			map[string]any{"in_trash": candidates})
	}
	candidates, titles := []candidate{}, []string{}
	for _, note := range similar {
		candidates = append(candidates, candidate{note.ID, note.Title})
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
	candidates, ids := []candidate{}, []string{}
	for _, note := range found {
		candidates = append(candidates, candidate{note.ID, note.Title})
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
			return result{data: describeNote(note), text: noteText(note)}, nil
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

func addFilter(filter *notes.Filter, flags *pflag.FlagSet) {
	flags.StringVar(&filter.Kind, "kind", "", "only notes of this `KIND`")
	flags.StringVar(&filter.Tag, "tag", "", "only notes with this `TAG`")
}

func (p *program) listCommand() *cobra.Command {
	var filter notes.Filter
	var pages pageFlags
	command := p.notesCommand("list", "List notes, the last changed first", func(ctx context.Context, v *vault, _ []string) (result, error) {
		return v.listPage(pages, func(page notes.Page) (notes.NoteList, error) { return v.notes.List(ctx, v.viewer, filter, page) })
	})
	addFilter(&filter, command.Flags())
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

type searchDocument struct {
	summaryDocument
	Excerpt string `json:"excerpt"`
}

func (p *program) searchCommand() *cobra.Command {
	var filter notes.Filter
	var pages pageFlags
	command := p.notesCommand("search QUERY", `Find notes with every word. The last word may be incomplete, and "double quotes" keep words together`,
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			page, err := pages.page()
			if err != nil {
				return result{}, err
			}
			found, err := v.notes.Search(ctx, v.viewer, arguments[0], filter, page)
			if err != nil {
				return result{}, err
			}
			document := listOf(found.Results, func(match notes.SearchResult) searchDocument {
				return searchDocument{describeSummary(match.Summary), match.Excerpt}
			})
			document.Total = found.Total
			var text strings.Builder
			for _, match := range found.Results {
				text.WriteString(summaryLine(match.Summary))
				if excerpt := strings.Join(strings.Fields(match.Excerpt), " "); excerpt != "" {
					fmt.Fprintf(&text, "    %s\n", excerpt)
				}
			}
			return result{data: document, text: text.String() + pageLine(len(found.Results), found.Total, page)}, nil
		})
	addFilter(&filter, command.Flags())
	pages.addTo(command.Flags())
	return command
}

type linkDocument struct {
	Target  string           `json:"target"`
	Heading string           `json:"heading"`
	Text    string           `json:"text"`
	Note    *summaryDocument `json:"note"` // Nil if it leads nowhere.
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
			document := listOf(links, func(link notes.Link) linkDocument {
				described := linkDocument{link.Target, link.Heading, link.Text, nil}
				where := "leads nowhere"
				if link.Note != nil {
					target := describeSummary(*link.Note)
					described.Note = &target
					where = fmt.Sprintf("%s  %s", target.ID, target.Title)
				}
				fmt.Fprintf(&text, "[[%s]]  →  %s\n", link.Target, where)
				return described
			})
			return result{data: document, text: orNothing(text.String())}, nil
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
			sources, err := v.notes.Backlinks(ctx, v.viewer, note.ID)
			if err != nil {
				return result{}, err
			}
			return summaries(sources, len(sources), notes.Page{}), nil
		})
}

type unresolvedDocument struct {
	Target string          `json:"target"`
	From   summaryDocument `json:"from"`
}

func (p *program) unresolvedCommand() *cobra.Command {
	return p.notesCommand("unresolved", "List the links that lead to no note", func(ctx context.Context, v *vault, _ []string) (result, error) {
		links, err := v.notes.UnresolvedLinks(ctx, v.viewer)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		document := listOf(links, func(link notes.UnresolvedLink) unresolvedDocument {
			fmt.Fprintf(&text, "[[%s]]  in  %s  %s\n", link.Target, link.From.ID, link.From.Title)
			return unresolvedDocument{link.Target, describeSummary(link.From)}
		})
		return result{data: document, text: orNothing(text.String())}, nil
	})
}

type tagDocument struct {
	Tag   string `json:"tag"`
	Notes int    `json:"notes"`
}

func (p *program) tagsCommand() *cobra.Command {
	return p.notesCommand("tags", "List the tags, and how many notes have each", func(ctx context.Context, v *vault, _ []string) (result, error) {
		tags, err := v.notes.Tags(ctx, v.viewer)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		document := listOf(tags, func(tag notes.TagCount) tagDocument {
			fmt.Fprintf(&text, "%6d  #%s\n", tag.Notes, tag.Tag)
			return tagDocument(tag)
		})
		return result{data: document, text: orNothing(text.String())}, nil
	})
}

type kindDocument struct {
	Kind  string `json:"kind"`
	Notes int    `json:"notes"`
}

func (p *program) kindsCommand() *cobra.Command {
	return p.notesCommand("kinds", "List the kinds, and how many notes have each", func(ctx context.Context, v *vault, _ []string) (result, error) {
		kinds, err := v.notes.Kinds(ctx, v.viewer)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		document := listOf(kinds, func(kind notes.KindCount) kindDocument {
			fmt.Fprintf(&text, "%6d  %s\n", kind.Notes, kind.Kind)
			return kindDocument(kind)
		})
		return result{data: document, text: orNothing(text.String())}, nil
	})
}

type duplicateDocument struct {
	Notes []summaryDocument `json:"notes"`
}

func (p *program) duplicatesCommand() *cobra.Command {
	return p.notesCommand("duplicates", "List the notes that share a title. Links lead to the first of each group",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			groups, err := v.notes.EqualTitles(ctx, v.viewer)
			if err != nil {
				return result{}, err
			}
			var text strings.Builder
			document := listOf(groups, func(group []notes.Summary) duplicateDocument {
				if text.Len() > 0 {
					text.WriteString("\n")
				}
				for _, note := range group {
					text.WriteString(summaryLine(note))
				}
				return duplicateDocument{listOf(group, describeSummary).Data}
			})
			return result{data: document, text: orNothing(text.String())}, nil
		})
}

var directions = []string{"both", "out", "in"}

func (p *program) graphCommand() *cobra.Command {
	var depth int
	var direction string
	const deepest = 5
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
			found, err := v.explore(ctx, start.Summary, depth, direction)
			return result{data: found, text: found.text()}, err
		})
	command.Flags().IntVar(&depth, "depth", 1, fmt.Sprintf("follow at most `COUNT` links in a row, up to %d", deepest))
	command.Flags().StringVar(&direction, "direction", directions[0], "follow links out of notes, into them, or both: `out, in or both`")
	return command
}

type graphDocument struct {
	Nodes []graphNode `json:"nodes"`
	Edges []graphEdge `json:"edges"`
}

type graphNode struct {
	summaryDocument
	Distance int `json:"distance"`
}

type graphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// explore follows links step by step, then returns every link between the notes that it met. A note that another program
// deletes meanwhile is treated as one without links.
func (v *vault) explore(ctx context.Context, start notes.Summary, depth int, direction string) (graphDocument, error) {
	graph := graphDocument{Edges: []graphEdge{}}
	isKnown := map[string]bool{}
	meet := func(note notes.Summary, distance int) {
		if !isKnown[note.ID] {
			isKnown[note.ID] = true
			graph.Nodes = append(graph.Nodes, graphNode{describeSummary(note), distance})
		}
	}
	targetsOf := func(id string) (targets []notes.Summary, err error) {
		links, err := v.notes.Links(ctx, v.viewer, id)
		isTarget := map[string]bool{}
		for _, link := range links {
			if link.Note != nil && !isTarget[link.Note.ID] {
				isTarget[link.Note.ID] = true
				targets = append(targets, *link.Note)
			}
		}
		return targets, ignoreNotFound(err)
	}
	meet(start, 0)
	for position := 0; position < len(graph.Nodes); position++ {
		node := graph.Nodes[position]
		if node.Distance == depth {
			break // The nodes are in the order of their distance.
		}
		if direction != "in" {
			targets, err := targetsOf(node.ID)
			if err != nil {
				return graphDocument{}, err
			}
			for _, target := range targets {
				meet(target, node.Distance+1)
			}
		}
		if direction != "out" {
			sources, err := v.notes.Backlinks(ctx, v.viewer, node.ID)
			if ignoreNotFound(err) != nil {
				return graphDocument{}, err
			}
			for _, source := range sources {
				meet(source, node.Distance+1)
			}
		}
	}
	for _, node := range graph.Nodes {
		targets, err := targetsOf(node.ID)
		if err != nil {
			return graphDocument{}, err
		}
		for _, target := range targets {
			if isKnown[target.ID] {
				graph.Edges = append(graph.Edges, graphEdge{node.ID, target.ID})
			}
		}
	}
	return graph, nil
}

func ignoreNotFound(err error) error {
	if errors.Is(err, notes.ErrNotFound) {
		return nil
	}
	return err
}

func (g graphDocument) text() string {
	var text strings.Builder
	titles := map[string]string{}
	for _, node := range g.Nodes {
		titles[node.ID] = node.Title
		fmt.Fprintf(&text, "%d  %s  %s\n", node.Distance, node.ID, node.Title)
	}
	for _, edge := range g.Edges {
		fmt.Fprintf(&text, "%s  →  %s\n", titles[edge.From], titles[edge.To])
	}
	return text.String()
}
