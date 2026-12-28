package notes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func setForTest[T any](t *testing.T, variable *T, value T) {
	before := *variable
	*variable = value
	t.Cleanup(func() { *variable = before })
}

// Notes that share their aliases make each lookup of a link slow, whatever is counted. An agent can write them.
func TestSlowSearchesEnd(t *testing.T) {
	const aliasCount, holders, readers = 3000, 12, 6
	setForTest(t, &longestSearch, 20*time.Millisecond)
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	aliases := make([]string, aliasCount)
	var links strings.Builder
	for number := range aliases {
		aliases[number] = fmt.Sprint("a", number)
		fmt.Fprintf(&links, "[[a%d]] ", number)
	}
	var reader, holder Note
	for number := range readers {
		reader = createAs(t, notebook, agent, Content{Title: fmt.Sprint("reader ", number), Body: links.String()}, false)
	}
	for number := range holders {
		holder = createAs(t, notebook, agent, Content{Title: fmt.Sprint("holder ", number), Aliases: aliases}, false)
	}
	for name, call := range map[string]func(context.Context) error{
		"graph": func(ctx context.Context) error {
			_, err := notebook.Graph(ctx, agent, reader.ID, 5, BothDirections)
			return err
		},
		"links":      func(ctx context.Context) error { _, err := notebook.Links(ctx, agent, reader.ID); return err },
		"backlinks":  func(ctx context.Context) error { _, err := notebook.Backlinks(ctx, agent, holder.ID); return err },
		"unresolved": func(ctx context.Context) error { _, err := notebook.UnresolvedLinks(ctx, agent); return err },
	} {
		started := time.Now()
		err := call(t.Context())
		if elapsed := time.Since(started); elapsed > 3*time.Second {
			t.Errorf("%s: it took %v", name, elapsed)
		}
		if err != ErrTooSlow { // Nothing around it: that could tell why.
			t.Errorf("%s: got %v", name, err)
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if err := call(cancelled); err == nil || errors.Is(err, ErrTooSlow) {
			t.Errorf("%s, when nobody waits for it any more: got %v", name, err)
		}
	}
	note, err := notebook.Get(t.Context(), agent, holder.ID)
	must(t, note, err)
}

// The bodies of large notes take long to look through, but the search has found the notes before that.
func TestExcerptsOfLargeNotesDoNotSlowASearch(t *testing.T) {
	notebook := newNotebook(t)
	for number := range 4 {
		createNote(t, notebook, fmt.Sprint("needle ", number), "start "+strings.Repeat("é ", 500_000))
	}
	setForTest(t, &excerptTime, time.Millisecond)
	setForTest(t, &longestSearch, time.Minute)
	started := time.Now()
	found, err := notebook.Search(t.Context(), Owner(), "needle", Filter{}, Page{})
	if must(t, found, err); found.Total != 4 || len(found.Results) != 4 || !strings.HasPrefix(found.Results[3].Excerpt, "start é") {
		t.Errorf("got %d notes of %d", len(found.Results), found.Total)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Errorf("it took %v", elapsed)
	}
}
