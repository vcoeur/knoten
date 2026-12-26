package notes

import (
	"context"
	"errors"
)

// Direction says which links a graph follows.
type Direction string

const (
	// BothDirections follows links out of notes and into them.
	BothDirections Direction = "both"
	// OutOfNotes only follows the links that a note has.
	OutOfNotes Direction = "out"
	// IntoNotes only follows the links that lead to a note.
	IntoNotes Direction = "in"
)

// MaxGraphDepth is the most links in a row that a graph should follow. The callers enforce it.
const MaxGraphDepth = 5

// Graph is the notes around a note, and every link between them.
type Graph struct {
	// Nodes are in the order of their distance. The first one is the note itself.
	Nodes []GraphNode
	Edges []GraphEdge
}

// GraphNode is a note in a graph.
type GraphNode struct {
	Summary
	// Distance is the number of links from the first note.
	Distance int
}

// GraphEdge is one or more links from a note to another one, by their ids.
type GraphEdge struct{ From, To string }

// Graph follows links step by step, then returns every link between the notes that it met. A note that another program
// deletes meanwhile is treated as one without links.
func (n *Notebook) Graph(ctx context.Context, viewer Viewer, id string, depth int, direction Direction) (Graph, error) {
	start, err := n.summary(ctx, viewer, id)
	if err != nil {
		return Graph{}, err
	}
	graph := Graph{Edges: []GraphEdge{}}
	isKnown := map[string]bool{}
	meet := func(note Summary, distance int) {
		if !isKnown[note.ID] {
			isKnown[note.ID] = true
			graph.Nodes = append(graph.Nodes, GraphNode{note, distance})
		}
	}
	targetsOf := func(id string) (targets []Summary, err error) {
		links, err := n.Links(ctx, viewer, id)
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
		if direction != IntoNotes {
			targets, err := targetsOf(node.ID)
			if err != nil {
				return Graph{}, err
			}
			for _, target := range targets {
				meet(target, node.Distance+1)
			}
		}
		if direction != OutOfNotes {
			sources, err := n.Backlinks(ctx, viewer, node.ID)
			if ignoreNotFound(err) != nil {
				return Graph{}, err
			}
			for _, source := range sources {
				meet(source, node.Distance+1)
			}
		}
	}
	for _, node := range graph.Nodes {
		targets, err := targetsOf(node.ID)
		if err != nil {
			return Graph{}, err
		}
		for _, target := range targets {
			if isKnown[target.ID] {
				graph.Edges = append(graph.Edges, GraphEdge{node.ID, target.ID})
			}
		}
	}
	return graph, nil
}

func (n *Notebook) summary(ctx context.Context, viewer Viewer, id string) (found Summary, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		number, err := s.locate(id)
		if err != nil {
			return err
		}
		found, err = scanSummary(s.queryRow(`SELECT `+summaryColumns+` FROM notes n WHERE n.number = ?`, number))
		return err
	})
	return found, err
}

func ignoreNotFound(err error) error {
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
