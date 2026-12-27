package notes

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// datesForward computes the dates in the simplest way: for every revision, those of all its aliases. It needs far more memory.
func datesForward(history []lineage, headID string) map[string]int64 {
	since := map[string]map[string]int64{}
	for _, revision := range history {
		before := map[string]int64{}
		for _, parent := range revision.parents {
			before = earliest(before, since[parent])
		}
		since[revision.id] = followAliases(before, revision.aliases, revision.created)
	}
	return since[headID]
}

func walkBackward(history []lineage) lineageWalk {
	return func(visit func(lineage) (bool, error)) error {
		for _, revision := range slices.Backward(history) {
			if goOn, err := visit(revision); err != nil || !goOn {
				return err
			}
		}
		return nil
	}
}

func TestAliasSearchOnRandomHistories(t *testing.T) {
	seed := rand.Uint64()
	random := rand.New(rand.NewPCG(seed, 0))
	usual := mostFollowed
	t.Cleanup(func() { mostFollowed = usual })
	for round := range 3000 {
		history := []lineage{}
		for number := range 1 + random.IntN(40) {
			revision := lineage{id: fmt.Sprint("r", number), created: int64(random.IntN(1000))} // Clocks differ.
			for range min(number, random.IntN(3)) {
				if parent := fmt.Sprint("r", max(random.IntN(number), random.IntN(number))); !slices.Contains(revision.parents, parent) {
					revision.parents = append(revision.parents, parent)
				}
			}
			if random.IntN(20) == 0 {
				revision.parents = append(revision.parents, "withheld")
			}
			for _, alias := range random.Perm(100)[:random.IntN(100)] {
				revision.aliases = append(revision.aliases, fmt.Sprint([]string{"a", "A"}[random.IntN(2)], alias))
			}
			history = append(history, revision)
		}
		head := history[len(history)-1]
		want := datesForward(history, head.id)
		followed := int64(-1)
		for _, most := range []int64{1, 1000, usual} { // One alias at a time, some, and all.
			mostFollowed = most
			search := aliasSearch{since: map[string]int64{}}
			err := search.run(head.id, head.aliases, len(history), walkBackward(history))
			if must(t, 0, err); !maps.Equal(search.since, want) {
				t.Fatalf("seed %d, round %d, limit %d: got %v, want %v", seed, round, most, search.since, want)
			}
			if atOnce := int64(len(search.keys)); atOnce > 1 && atOnce*int64(len(history)) > most {
				t.Fatalf("limit %d: %d aliases at once in %d revisions", most, atOnce, len(history))
			}
			if most == usual {
				followed = search.followed
			}
		}
		// The limit must not depend on the order in which the revisions arrived.
		if other := inAnotherOrder(random, history); followed >= 0 {
			search := aliasSearch{since: map[string]int64{}}
			if err := search.run(head.id, head.aliases, len(history), walkBackward(other)); err != nil || search.followed != followed {
				t.Fatalf("seed %d, round %d: in another order it needs %d instead of %d", seed, round, search.followed, followed)
			}
		}
	}
}

// inAnotherOrder keeps each revision after its parents.
func inAnotherOrder(random *rand.Rand, history []lineage) []lineage {
	left, ordered, isDone := slices.Clone(history), []lineage{}, map[string]bool{"withheld": true}
	for len(left) > 0 {
		position := random.IntN(len(left))
		if slices.ContainsFunc(left[position].parents, func(parent string) bool { return !isDone[parent] }) {
			continue
		}
		isDone[left[position].id] = true
		ordered = append(ordered, left[position])
		left = slices.Delete(left, position, position+1)
	}
	return ordered
}

// A device sends many revisions with many aliases, then merges that need the early ones again in the other order.
func TestAHistoryThatNeedsTooMuchMemory(t *testing.T) {
	const chain, aliasCount = 30, 200
	notebook := newNotebook(t)
	now := time.UnixMilli(1_700_000_000_000).UTC()
	aliases := make([]string, aliasCount)
	for number := range aliases {
		aliases[number] = fmt.Sprint("alias ", number)
	}
	id := func(kind string, number int) string {
		return kind + strings.Repeat("A", 23) + string(rune('A'+number/26)) + string(rune('A'+number%26))
	}
	make := func(name, parentID, secondParentID, author string) SharedRevision {
		return rehashed(SharedRevision{ID: name, NoteID: "00000000-0000-4000-8000-000000000001", ParentID: parentID, SecondParentID: secondParentID,
			Created: now, NoteCreated: now, Author: author, Content: Content{Title: "T", Kind: "note", Aliases: aliases}})
	}
	sent := []SharedRevision{make(id("C", 0), "", "", "owner")}
	for number := 1; number < chain; number++ {
		sent = append(sent, make(id("C", number), id("C", number-1), "", "owner"))
	}
	last := id("C", chain-1)
	for number := chain - 2; number >= 0; number-- {
		sent = append(sent, make(id("M", number), last, id("C", number), "sync"))
		last = id("M", number)
	}
	other := sent[0]
	other.ID, other.NoteID = id("X", 0), "00000000-0000-4000-8000-000000000002"
	receive := func() {
		problems, err := notebook.Receive(t.Context(), Owner(), "laptop", append(slices.Clone(sent), rehashed(other)), Position{})
		if must(t, problems, err); len(problems) > 0 {
			t.Fatal(problems)
		}
	}
	accept := func(revision SharedRevision) error {
		_, err := notebook.Accept(t.Context(), Owner(), "laptop", revision.NoteID, revision.ID, Position{})
		return err
	}
	usual := mostFollowed
	t.Cleanup(func() { mostFollowed = usual })
	const needed = (chain - 1) * (aliasCount + mergeCost)
	receive()
	mostFollowed = needed - 1
	requireError(t, "over the limit", accept(sent[len(sent)-1]), ErrTooLong)
	if err := accept(other); err != nil {
		t.Errorf("another note was stopped too: %v", err)
	}
	if waiting := countIn(t, notebook, `waiting_revisions`); waiting > 0 {
		t.Errorf("%d revisions still wait", waiting)
	}
	receive()
	mostFollowed = needed
	must(t, 0, accept(sent[len(sent)-1]))
	// A note that is here stays usable whatever its history needs.
	mostFollowed = 1
	requireHealthy(t, notebook)
	must(t, 0, notebook.Repair(t.Context(), Owner()))
	requireHealthy(t, notebook)
	mostFollowed = usual
	requireHealthy(t, notebook)
	if errors.Is(accept(sent[len(sent)-1]), ErrTooLong) {
		t.Error("what is here already is refused")
	}
}
