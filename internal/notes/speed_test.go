package notes

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

// syntheticWords gives words with a frequency like that of a language: the first ones are in most notes.
func syntheticWords(random *rand.Rand, count int) string {
	const syllables = "la re mi co de su ta né pri vo cha lou gan tier ble œu ment sa po ri"
	parts := strings.Fields(syllables)
	var text strings.Builder
	for range count {
		number := int(float64(8000) * random.Float64() * random.Float64() * random.Float64())
		for ; number >= 0; number = number/len(parts) - 1 {
			text.WriteString(parts[number%len(parts)])
		}
		text.WriteString(" ")
	}
	return text.String()
}

func TestSpeed(t *testing.T) {
	notebook := newNotebook(t)
	random := rand.New(rand.NewPCG(1, 2))
	count, longest := 600, 250 // Words in a note.
	if isFullGate() {
		count, longest = 2600, 500
	}
	ids := make([]string, count)
	started := time.Now()
	err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error { // One transaction, to build it quickly.
		s := notebook.session(t.Context(), transaction, Owner(), nil)
		for number := range count {
			title := fmt.Sprintf("%s %d", strings.TrimSpace(syntheticWords(random, 3)), number)
			body := syntheticWords(random, 50+random.IntN(longest))
			for range random.IntN(8) {
				body += fmt.Sprintf("[[Alias %d]] #tag%d ", random.IntN(count), random.IntN(40))
			}
			content, err := Content{Title: title, Body: body, Aliases: []string{fmt.Sprint("Alias ", number)}}.clean()
			if err != nil {
				return err
			}
			note, err := s.create(revision{noteID: newNoteID(s.now), created: s.now, noteCreated: s.now, author: authorOwner,
				state: state{Content: content, hidden: number%50 == 0}})
			if err != nil {
				return err
			}
			ids[number] = note.ID
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d notes made in %v", count, time.Since(started).Round(time.Millisecond))

	const calls = 60
	measure := func(name string, action func(number int) error) (times []time.Duration) {
		t.Helper()
		for number := range calls {
			started := time.Now()
			if err := action(number); err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(started))
		}
		sorted := slices.Sorted(slices.Values(times))
		t.Logf("%-28s median %8v, p95 %8v", name, sorted[calls/2].Round(10*time.Microsecond), sorted[calls*95/100].Round(10*time.Microsecond))
		return times
	}
	// Only the fastest call of each query is judged: other work on the computer makes calls slower, but never faster.
	const limit = 60 * time.Millisecond
	measureEach := func(name string, choices []string, action func(choice string) error) {
		t.Helper()
		times := measure(name, func(number int) error { return action(choices[number%len(choices)]) })
		slowest := time.Duration(0)
		for choice := range choices {
			fastest := times[choice]
			for number := choice; number < calls; number += len(choices) {
				fastest = min(fastest, times[number])
			}
			slowest = max(slowest, fastest)
		}
		t.Logf("%-28s fastest call of the slowest query %v", name, slowest.Round(10*time.Microsecond))
		if slowest > limit {
			t.Errorf("%s takes at least %v, more than %v", name, slowest, limit)
		}
	}
	find := func(name string, viewer Viewer, queries ...string) {
		t.Helper()
		measureEach(name, queries, func(query string) error {
			_, err := notebook.Search(t.Context(), viewer, query, Filter{}, Page{})
			return err
		})
	}
	find("search, usual words", Owner(), "mico", "cha lou", "coeu", "lare mi", "tierne")
	find("search, words in most notes", Owner(), "la re mi", "la", "re", "mi co de")
	find("search, two letters", Owner(), "la", "co", "de", "ch", "oe")
	find("search, one letter", Owner(), "l", "c", "é", "a")
	find("search, word and one letter", Owner(), "la r", "mi c", "re l", "co p")
	find("search, phrase", Owner(), `"la re"`, `"mi co" la`)
	find("search by an agent", Agent("robot", ReadAccess), "la re mi", "cha", "la")
	measureEach("open a note", ids[:5], func(id string) error {
		_, err := notebook.Get(t.Context(), Owner(), id)
		return err
	})
	measure("open with links, backlinks", func(int) error {
		id := ids[random.IntN(count)]
		if _, err := notebook.Links(t.Context(), Owner(), id); err != nil {
			return err
		}
		_, err := notebook.Backlinks(t.Context(), Owner(), id, WholeList)
		return err
	})
	measure("list", func(int) error {
		_, err := notebook.List(t.Context(), Owner(), Filter{Tag: "tag3"}, Page{})
		return err
	})
	measure("all tags", func(int) error { _, err := notebook.Tags(t.Context(), Owner(), WholeList); return err })
	measure("links that lead nowhere", func(int) error { _, err := notebook.UnresolvedLinks(t.Context(), Owner(), WholeList); return err })
	measure("save an edit", func(position int) error {
		current, err := notebook.Get(t.Context(), Owner(), ids[position])
		if err != nil {
			return err
		}
		_, err = notebook.Edit(t.Context(), Owner(), current.ID, current.RevisionID, Change{Body: pointer(current.Body + "x")})
		return err
	})
	if !isFullGate() {
		return
	}
	started = time.Now()
	requireHealthy(t, notebook)
	t.Logf("check: %v", time.Since(started).Round(time.Millisecond))
	started = time.Now()
	repaired := make(chan error)
	go func() { repaired <- notebook.Repair(t.Context(), Owner()) }()
	longestWait := time.Duration(0)
	for number, isDone := 0, false; !isDone; number++ {
		saveStarted := time.Now()
		createNote(t, notebook, fmt.Sprint("During the repair ", number), "")
		longestWait = max(longestWait, time.Since(saveStarted))
		select {
		case err := <-repaired:
			isDone = true
			must(t, 0, err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	t.Logf("repair: %v, and other saves waited at most %v", time.Since(started).Round(time.Millisecond), longestWait.Round(time.Millisecond))
	if longestWait > 5*time.Second {
		t.Error("the repair keeps other programs waiting too long")
	}
	requireHealthy(t, notebook)
}
