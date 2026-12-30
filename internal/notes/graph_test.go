package notes

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func graphAround(t *testing.T, notebook *Notebook, viewer Viewer, id string, depth int) Graph {
	t.Helper()
	started := time.Now()
	graph, err := notebook.Graph(t.Context(), viewer, id, depth, BothDirections)
	must(t, graph, err)
	t.Logf("%d notes, %d links, %v", len(graph.Nodes), len(graph.Edges), time.Since(started))
	return graph
}

// requireConnected fails unless the links that are left still lead from the first note to every other one.
func requireConnected(t *testing.T, graph Graph) {
	t.Helper()
	reached := map[string]bool{graph.Nodes[0].ID: true}
	for range MaxGraphDepth {
		for _, edge := range graph.Edges {
			if reached[edge.From] || reached[edge.To] {
				reached[edge.From], reached[edge.To] = true, true
			}
		}
	}
	if len(reached) != len(graph.Nodes) {
		t.Errorf("the links lead to %d of %d notes", len(reached), len(graph.Nodes))
	}
}

func TestGraphHasLimits(t *testing.T) {
	notebook := newNotebook(t)
	var links strings.Builder
	for number := range MaxGraphNodes {
		fmt.Fprintf(&links, "[[n%03d]] ", number)
	}
	first := createNote(t, notebook, "n000", links.String())
	for number := 1; number < MaxGraphNodes; number++ {
		createNote(t, notebook, fmt.Sprintf("n%03d", number), links.String())
	}
	dense := graphAround(t, notebook, Owner(), first.ID, 1)
	if len(dense.Nodes) != MaxGraphNodes || dense.MoreNodes || len(dense.Edges) != MaxGraphEdges || !dense.MoreEdges {
		t.Errorf("%d notes (more: %v), %d links (more: %v)", len(dense.Nodes), dense.MoreNodes, len(dense.Edges), dense.MoreEdges)
	}
	requireConnected(t, dense)

	createNote(t, notebook, "One more", "[[n000]]")
	cut := graphAround(t, notebook, Owner(), first.ID, 1)
	if len(cut.Nodes) != MaxGraphNodes || !cut.MoreNodes {
		t.Errorf("with one note more: %d notes (more: %v)", len(cut.Nodes), cut.MoreNodes)
	}
	small := graphAround(t, notebook, Owner(), createNote(t, notebook, "Alone", "[[Alone]]").ID, 5)
	if len(small.Nodes) != 1 || len(small.Edges) != 1 || small.MoreNodes || small.MoreEdges {
		t.Errorf("a small graph: %+v", small)
	}
}

func TestGraphKeepsTheNearestNotes(t *testing.T) {
	notebook := newNotebook(t)
	middle := createNote(t, notebook, "Middle", "[[Near]] [[Hub]]")
	createNote(t, notebook, "Hub", "")
	for number := range MaxGraphNodes {
		createNote(t, notebook, fmt.Sprint("Far ", number), "[[Hub]]")
	}
	createNote(t, notebook, "Near", "")
	graph := graphAround(t, notebook, Owner(), middle.ID, 5)
	if len(graph.Nodes) != MaxGraphNodes || !graph.MoreNodes || graph.MoreEdges {
		t.Errorf("%d notes (more: %v), more links: %v", len(graph.Nodes), graph.MoreNodes, graph.MoreEdges)
	}
	nearest := []string{graph.Nodes[0].Title, graph.Nodes[1].Title, graph.Nodes[2].Title}
	if !slices.Equal(nearest, []string{"Middle", "Near", "Hub"}) || graph.Nodes[3].Distance != 2 {
		t.Errorf("the first notes are %q, then one at distance %d", nearest, graph.Nodes[3].Distance)
	}
	requireConnected(t, graph)
}

// Links that lead nowhere are in no limit. A graph with many of them is complete, or says that it takes too long.
func TestGraphWithManyLinksToNowhere(t *testing.T) {
	notebook := newNotebook(t)
	var nowhere strings.Builder
	for number := range MaxEntries - 10 {
		fmt.Fprintf(&nowhere, "[[x%d]] ", number)
	}
	first := createNote(t, notebook, "n0", nowhere.String()+"[[n1]]")
	for number := 1; number < 12; number++ {
		createNote(t, notebook, fmt.Sprint("n", number), fmt.Sprintf("%s[[n%d]]", nowhere.String(), number+1))
	}
	createNote(t, notebook, "Source", nowhere.String()+"[[n0]]")
	started := time.Now()
	graph, err := notebook.Graph(t.Context(), Owner(), first.ID, 5, BothDirections)
	if elapsed := time.Since(started); elapsed > longestSearch+5*time.Second {
		t.Errorf("the graph took %v", elapsed)
	}
	t.Logf("%d notes, %v, %v", len(graph.Nodes), time.Since(started), err)
	if errors.Is(err, ErrTooSlow) {
		return
	}
	must(t, graph, err)
	if graph.MoreNodes || graph.MoreEdges || len(graph.Nodes) != 7 {
		t.Errorf("%d notes (more: %v), more links: %v", len(graph.Nodes), graph.MoreNodes, graph.MoreEdges)
	}
	requireConnected(t, graph)
}

func TestGraphWithJustAsManyLinksAsAllowed(t *testing.T) {
	const notes, linksOfEach = 50, MaxGraphEdges / 50
	notebook := newNotebook(t)
	var first Note
	for number := range notes {
		var links strings.Builder
		for next := range linksOfEach {
			fmt.Fprintf(&links, "[[n%d]] ", (number+next+1)%notes)
		}
		note := createNote(t, notebook, fmt.Sprint("n", number), links.String())
		if number == 0 {
			first = note
		}
	}
	if full := graphAround(t, notebook, Owner(), first.ID, 5); len(full.Edges) != MaxGraphEdges || full.MoreEdges {
		t.Errorf("%d links (more: %v)", len(full.Edges), full.MoreEdges)
	}
	edit(t, notebook, first.ID, Change{Body: pointer(first.Body + "[[n0]]")})
	if cut := graphAround(t, notebook, Owner(), first.ID, 5); len(cut.Edges) != MaxGraphEdges || !cut.MoreEdges {
		t.Errorf("with one link more: %d links (more: %v)", len(cut.Edges), cut.MoreEdges)
	}
}

// A graph and the list of backlinks leave out the same notes.
func TestSourcesOfANote(t *testing.T) {
	notebook := newNotebook(t)
	earlier := createAs(t, notebook, Owner(), Content{Title: "Earlier", Aliases: []string{"Shared"}}, false)
	later := createAs(t, notebook, Owner(), Content{Title: "Later", Aliases: []string{"Shared"}}, false)
	createNote(t, notebook, "By alias", "[[Shared]]")
	createNote(t, notebook, "By title", "[[Earlier]] [[Later]]")
	deleteNote(t, notebook, createNote(t, notebook, "Deleted", "[[Earlier]] [[Later]]").ID)
	createAs(t, notebook, Owner(), Content{Title: "Hidden", Body: "[[Earlier]] [[Shared]]"}, true)
	resolved, err := notebook.Resolve(t.Context(), Owner(), "Shared")
	if must(t, resolved, err).ID != later.ID {
		earlier, later = later, earlier // Both were made in the same millisecond.
	}
	for _, test := range []struct {
		viewer Viewer
		id     string
		want   []string
	}{
		{Agent("robot", ReadAccess), earlier.ID, []string{"By title"}},
		{Agent("robot", ReadAccess), later.ID, []string{"By alias", "By title"}},
	} {
		graph, err := notebook.Graph(t.Context(), test.viewer, test.id, 1, IntoNotes)
		inGraph := []string{}
		for _, node := range must(t, graph, err).Nodes[1:] {
			inGraph = append(inGraph, node.Title)
		}
		backlinks, err := notebook.Backlinks(t.Context(), test.viewer, test.id, WholeList)
		if listed := titles(must(t, backlinks, err).Notes); !slices.Equal(inGraph, test.want) || !slices.Equal(listed, test.want) {
			t.Errorf("the graph has %q and the list %q, want %q", inGraph, listed, test.want)
		}
	}
}

// At a limit, one hidden note more or less must not change what an agent gets.
func TestGraphLimitsTellNothingOfHiddenNotes(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", ReadAccess)
	middle := createNote(t, notebook, "Middle", "[[Secret]] [[Middle]]")
	for number := range MaxGraphNodes - 1 {
		createNote(t, notebook, fmt.Sprintf("n%03d", number), "[[Middle]] [[Secret]]")
	}
	before := graphAround(t, notebook, agent, middle.ID, 2)
	if len(before.Nodes) != MaxGraphNodes || before.MoreNodes || before.MoreEdges {
		t.Fatalf("the graph is not just at its limit: %d notes, %v, %v", len(before.Nodes), before.MoreNodes, before.MoreEdges)
	}
	createAs(t, notebook, Owner(), Content{Title: "Secret", Body: "[[Middle]] [[n001]]"}, true)
	createAs(t, notebook, Owner(), Content{Title: "A secret source", Body: "[[Middle]]"}, true)
	if after := graphAround(t, notebook, agent, middle.ID, 2); !reflect.DeepEqual(after, before) {
		t.Errorf("hidden notes change the graph of an agent: %d notes (more: %v), %d links (more: %v)",
			len(after.Nodes), after.MoreNodes, len(after.Edges), after.MoreEdges)
	}
	if owned := graphAround(t, notebook, Owner(), middle.ID, 2); !owned.MoreNodes {
		t.Error("the owner is not told of more notes, so this test proves nothing")
	}
}
