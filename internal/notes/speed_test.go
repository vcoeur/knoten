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

	const limit = 100 * time.Millisecond
	measure := func(name string, hasLimit bool, action func(number int) error) {
		t.Helper()
		var times []time.Duration
		for number := range 60 {
			started := time.Now()
			if err := action(number); err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(started))
		}
		slices.Sort(times)
		p95 := times[len(times)*95/100]
		t.Logf("%-28s median %8v, p95 %8v", name, times[len(times)/2].Round(10*time.Microsecond), p95.Round(10*time.Microsecond))
		measured := times[len(times)/2]
		if isFullGate() { // Otherwise other tests run at the same time, and a few slow calls say nothing.
			measured = p95
		}
		if hasLimit && measured > limit {
			t.Errorf("%s takes %v, more than %v", name, measured, limit)
		}
	}
	find := func(viewer Viewer, queries ...string) func(int) error {
		return func(number int) error {
			_, err := notebook.Search(t.Context(), viewer, queries[number%len(queries)], Filter{}, Page{})
			return err
		}
	}
	measure("search, usual words", true, find(Owner(), "mico", "cha lou", "coeu", "lare mi", "tierne"))
	measure("search, words in most notes", true, find(Owner(), "la re mi", "la", "re", "mi co de"))
	measure("search, two letters", true, find(Owner(), "la", "co", "de", "ch", "oe"))
	measure("search, one letter", true, find(Owner(), "l", "c", "é", "a"))
	measure("search, word and one letter", true, find(Owner(), "la r", "mi c", "re l", "co p"))
	measure("search, phrase", true, find(Owner(), `"la re"`, `"mi co" la`))
	measure("search by an agent", true, find(Agent("robot", ReadAccess), "la re mi", "cha", "la"))
	measure("open a note", true, func(int) error {
		_, err := notebook.Get(t.Context(), Owner(), ids[random.IntN(count)])
		return err
	})
	measure("open with links, backlinks", false, func(int) error {
		id := ids[random.IntN(count)]
		if _, err := notebook.Links(t.Context(), Owner(), id); err != nil {
			return err
		}
		_, err := notebook.Backlinks(t.Context(), Owner(), id)
		return err
	})
	measure("list", false, func(int) error {
		_, err := notebook.List(t.Context(), Owner(), Filter{Tag: "tag3"}, Page{})
		return err
	})
	measure("all tags", false, func(int) error { _, err := notebook.Tags(t.Context(), Owner()); return err })
	measure("links that lead nowhere", false, func(int) error { _, err := notebook.UnresolvedLinks(t.Context(), Owner()); return err })
	measure("save an edit", false, func(position int) error {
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
