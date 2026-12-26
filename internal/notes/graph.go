package notes

import "context"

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

const (
	// MaxGraphNodes is the most notes in a graph.
	MaxGraphNodes = 300
	// MaxGraphEdges is the most links in a graph.
	MaxGraphEdges = 2000
)

// Graph is the notes around a note, and the links between them.
type Graph struct {
	// Nodes are in the order of their distance. The first one is the note itself.
	Nodes []GraphNode
	Edges []GraphEdge
	// MoreNodes tells that a limit has kept notes out, and MoreEdges the same of links between the notes that are here.
	MoreNodes bool
	MoreEdges bool
}

// GraphNode is a note in a graph.
type GraphNode struct {
	Summary
	// Distance is the number of links from the first note.
	Distance int
}

// GraphEdge is one or more links from a note to another one, by their ids.
type GraphEdge struct{ From, To string }

// Graph follows links step by step, then returns the links between the notes that it met. It stops at the limits above:
// the nearest notes come first, and each of them keeps the link by which it was met. It can return ErrTooSlow.
func (n *Notebook) Graph(ctx context.Context, viewer Viewer, id string, depth int, direction Direction) (graph Graph, err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		start, err := s.locate(id)
		if err != nil {
			return err
		}
		walk := graphWalk{session: s, positions: map[int64]int{}, targets: map[int64][]int64{}, connecting: map[numberedEdge]bool{}}
		if err := walk.add(start, 0); err != nil {
			return err
		}
		if err := walk.follow(depth, direction); err != nil {
			return err
		}
		err = walk.addEdges()
		graph = walk.graph
		return err
	})
	return graph, err
}

type numberedEdge struct{ from, to int64 }

// graphWalk collects a graph. Its numbers are those of the notes in this database.
type graphWalk struct {
	*session
	graph      Graph
	numbers    []int64       // Of graph.Nodes.
	positions  map[int64]int // In graph.Nodes.
	targets    map[int64][]int64
	connecting map[numberedEdge]bool // The links by which the notes were met.
}

func (w *graphWalk) add(number int64, distance int) error {
	note, err := scanSummary(w.queryRow(`SELECT `+summaryColumns+` FROM notes n WHERE n.number = ?`, number))
	w.positions[number] = len(w.numbers)
	w.numbers = append(w.numbers, number)
	w.graph.Nodes = append(w.graph.Nodes, GraphNode{note, distance})
	return err
}

// meet adds a note that a link has led to, if it is new and there is room.
func (w *graphWalk) meet(number int64, distance int, link numberedEdge) error {
	if _, isKnown := w.positions[number]; isKnown {
		return nil
	}
	if len(w.numbers) == MaxGraphNodes {
		w.graph.MoreNodes = true
		return nil
	}
	w.connecting[link] = true
	return w.add(number, distance)
}

// follow meets the notes up to a distance, until a limit is reached.
func (w *graphWalk) follow(depth int, direction Direction) error {
	for position := 0; position < len(w.numbers) && !w.graph.MoreNodes; position++ {
		number, distance := w.numbers[position], w.graph.Nodes[position].Distance
		if distance == depth {
			return nil // The nodes are in the order of their distance.
		}
		if direction != IntoNotes {
			targets, err := w.targetsOf(number)
			if err != nil {
				return err
			}
			for _, target := range targets {
				if err := w.meet(target, distance+1, numberedEdge{number, target}); err != nil {
					return err
				}
			}
		}
		if direction != OutOfNotes && !w.graph.MoreNodes {
			sources, err := w.sourcesOf(number)
			if err != nil {
				return err
			}
			for _, source := range sources {
				if err := w.meet(source, distance+1, numberedEdge{source, number}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// addEdges adds the links between the notes. Those by which they were met always have room.
func (w *graphWalk) addEdges() error {
	w.graph.Edges = []GraphEdge{}
	room := MaxGraphEdges - len(w.connecting)
	for position, number := range w.numbers {
		targets, err := w.targetsOf(number)
		if err != nil {
			return err
		}
		for _, target := range targets {
			targetPosition, isKnown := w.positions[target]
			if !isKnown {
				continue
			}
			if !w.connecting[numberedEdge{number, target}] {
				if room == 0 {
					w.graph.MoreEdges = true
					continue
				}
				room--
			}
			w.graph.Edges = append(w.graph.Edges, GraphEdge{w.graph.Nodes[position].ID, w.graph.Nodes[targetPosition].ID})
		}
	}
	return nil
}

// targetsOf returns the notes to which the links of a note lead, in the order of its text.
func (w *graphWalk) targetsOf(number int64) ([]int64, error) {
	if targets, isRead := w.targets[number]; isRead {
		return targets, nil
	}
	targets, err := queryAll(w.session, scanNumber, `SELECT target FROM (
			SELECT `+w.viewer.resolved("l.target_key")+` AS target, min(l.position) AS position
			FROM note_links l WHERE l.note = ? GROUP BY l.target_key)
		WHERE target IS NOT NULL GROUP BY target ORDER BY min(position)`, number)
	w.targets[number] = targets
	return targets, err
}

// sourcesOf returns the notes with a link that leads to a note, but no more than a graph can have.
func (w *graphWalk) sourcesOf(number int64) ([]int64, error) {
	return queryAll(w.session, scanNumber, `SELECT n.number FROM notes n WHERE `+w.viewer.isSource()+` ORDER BY n.title_key, n.id LIMIT ?2`, number, MaxGraphNodes+1)
}

func scanNumber(row scanner) (number int64, err error) {
	err = row.Scan(&number)
	return number, err
}
