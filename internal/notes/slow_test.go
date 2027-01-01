package notes

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/turns"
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
		"links": func(ctx context.Context) error { _, err := notebook.Links(ctx, agent, reader.ID); return err },
		"backlinks": func(ctx context.Context) error {
			_, err := notebook.Backlinks(ctx, agent, holder.ID, WholeList)
			return err
		},
		"unresolved": func(ctx context.Context) error { _, err := notebook.UnresolvedLinks(ctx, agent, WholeList); return err },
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

// Each call that follows links or reads many notes ends in time. It does not depend on how fast the computer is: the time is over at once.
func TestCallsWithALimitOfTime(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "[[Tree]] [[Leaf]] #plant")
	calls := map[string]func(context.Context) error{
		"CloseTitles": func(ctx context.Context) error { _, err := notebook.CloseTitles(ctx, Owner(), "Trees"); return err },
		"EqualTitles": func(ctx context.Context) error { _, err := notebook.EqualTitles(ctx, Owner()); return err },
		"Links":       func(ctx context.Context) error { _, err := notebook.Links(ctx, Owner(), note.ID); return err },
		"Backlinks": func(ctx context.Context) error {
			_, err := notebook.Backlinks(ctx, Owner(), note.ID, WholeList)
			return err
		},
		"UnresolvedLinks": func(ctx context.Context) error {
			_, err := notebook.UnresolvedLinks(ctx, Owner(), WholeList)
			return err
		},
		"Tags": func(ctx context.Context) error { _, err := notebook.Tags(ctx, Owner(), WholeList); return err },
		"Graph": func(ctx context.Context) error {
			_, err := notebook.Graph(ctx, Owner(), note.ID, 1, BothDirections)
			return err
		},
		"Search": func(ctx context.Context) error {
			_, err := notebook.Search(ctx, Owner(), "tree", Filter{}, Page{})
			return err
		},
		"Revisions": func(ctx context.Context) error {
			_, err := notebook.Revisions(ctx, Owner(), note.ID, Page{})
			return err
		},
		"List": func(ctx context.Context) error { _, err := notebook.List(ctx, Owner(), Filter{}, Page{}); return err },
		"ListByCreation": func(ctx context.Context) error {
			_, err := notebook.ListByCreation(ctx, Owner(), Filter{}, Page{})
			return err
		},
		"List by a property": func(ctx context.Context) error {
			_, err := notebook.List(ctx, Owner(), havingPlan("Tree"), Page{})
			return err
		},
		"Misfits": func(ctx context.Context) error { _, err := notebook.Misfits(ctx, Owner(), Page{}); return err },
		"NewMisfits": func(ctx context.Context) error {
			_, err := notebook.NewMisfits(ctx, Owner(), Schema{}, Page{})
			return err
		},
		"CountBySchema": func(ctx context.Context) error { _, err := notebook.CountBySchema(ctx, Owner()); return err },
		"Consulted":     func(ctx context.Context) error { _, err := notebook.Consulted(ctx, Owner(), Page{}); return err },
		"Inbox":         func(ctx context.Context) error { _, err := notebook.List(ctx, Owner(), Inbox, Page{}); return err },
		"Trash":         func(ctx context.Context) error { _, err := notebook.Trash(ctx, Owner(), Page{}); return err },
		"Kinds":         func(ctx context.Context) error { _, err := notebook.Kinds(ctx, Owner(), Page{}); return err },
		"OpenConflicts": func(ctx context.Context) error {
			_, err := notebook.OpenConflicts(ctx, Owner(), "", Page{})
			return err
		},
	}
	for name, call := range calls {
		if err := call(t.Context()); err != nil {
			t.Errorf("%s: got %v", name, err)
		}
	}
	setForTest(t, &longestSearch, 0)
	for name, call := range calls {
		if err := call(t.Context()); err != ErrTooSlow {
			t.Errorf("%s has no limit: got %v", name, err)
		}
	}
}

// A caller that leaves, or whose own time is over, is not told that the search was too slow.
func TestOnlyTheLimitGivesTooSlow(t *testing.T) {
	notebook := newNotebook(t)
	ctx, cancel := context.WithCancel(t.Context())
	err := notebook.readBriefly(ctx, Owner(), func(s *session) error {
		cancel()
		return s.queryRow(`SELECT 1`).Scan(new(int))
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrTooSlow) {
		t.Errorf("a caller that leaves: got %v", err)
	}
	ownFailure := errors.New("something else")
	if err := notebook.readBriefly(t.Context(), Owner(), func(*session) error { return ownFailure }); err != ownFailure {
		t.Errorf("another failure: got %v", err)
	}
}

// The largest changes of agents hold the database for seconds, so only one of them may be before a change of the owner.
func TestChangesOfAgentsTakeTurns(t *testing.T) {
	setForTest(t, &agentPatience, 10*time.Millisecond)
	notebook := newNotebook(t)
	robot := Agent("robot", WriteAccess)
	note := createNote(t, notebook, "Tree", "x")
	trashed := createNote(t, notebook, "Old", "x")
	trashed, err := notebook.Delete(t.Context(), Owner(), trashed.ID, trashed.RevisionID)
	must(t, trashed, err)
	changed := edit(t, notebook, note.ID, Change{Body: pointer("y")})
	calls := func(viewer Viewer) map[string]func() error {
		ctx := t.Context()
		return map[string]func() error{
			"Create": func() error { _, err := notebook.Create(ctx, viewer, Content{Title: "New"}, false); return err },
			"Edit": func() error {
				_, err := notebook.Edit(ctx, viewer, note.ID, changed.RevisionID, Change{Body: pointer("z")})
				return err
			},
			"Append": func() error { _, err := notebook.Append(ctx, viewer, note.ID, "z"); return err },
			"Revert": func() error {
				_, err := notebook.Revert(ctx, viewer, note.ID, changed.RevisionID, note.RevisionID)
				return err
			},
			"Delete":  func() error { _, err := notebook.Delete(ctx, viewer, note.ID, changed.RevisionID); return err },
			"Restore": func() error { _, err := notebook.Restore(ctx, viewer, trashed.ID, trashed.RevisionID, ""); return err },
			"Capture": func() error { _, err := notebook.Capture(ctx, viewer, "subject", "text"); return err },
			"AddAttachment": func() error {
				_, err := notebook.AddAttachment(ctx, viewer, "a.txt", "", strings.NewReader("content"))
				return err
			},
		}
	}
	done, err := notebook.agentChanges.Take(t.Context(), "other", 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range calls(robot) {
		if err := call(); !errors.Is(err, turns.ErrBusy) {
			t.Errorf("%s of an agent does not wait: %v", name, err)
		}
	}
	for name, call := range calls(Owner()) {
		if err := call(); errors.Is(err, turns.ErrBusy) {
			t.Errorf("%s of the owner waits for an agent", name)
		}
	}
	done()
	if _, err := notebook.Capture(t.Context(), robot, "subject", "text"); err != nil {
		t.Errorf("after the other agent: %v", err)
	}
}

// A small change of a note with many links and aliases must not hold the database for long.
func TestASmallChangeWritesLittle(t *testing.T) {
	const many = 1000
	notebook := newNotebook(t)
	aliases, links := make([]string, many), make([]string, many)
	for number := range many {
		aliases[number], links[number] = fmt.Sprint("a", number), fmt.Sprintf("[[t%d]]", number)
	}
	note := createAs(t, notebook, Owner(), Content{Title: "Wide", Aliases: aliases, Body: strings.Join(links, " ")}, false)
	written := func(content Content) (count int) {
		t.Helper()
		err := notebook.write(t.Context(), Owner(), owner, func(s *session) error {
			changed, number, err := s.load(note.ID)
			if err != nil {
				return err
			}
			changed.Aliases, changed.Body = content.Aliases, content.Body
			before, err := s.loadAliasesSince(number)
			if err != nil {
				return err
			}
			// Only the tables of links and aliases: what the search index writes depends on its own rules.
			values := s.derive(changed, followAliases(before, changed.Aliases, note.Updated.UnixMilli()+1))
			stored, err := s.loadDerived(number)
			if err != nil {
				return err
			}
			const total = `SELECT total_changes()`
			var start, end int
			err = errors.Join(s.queryRow(total).Scan(&start), s.storeAliases(number, stored.aliasesSince, values.aliasesSince),
				s.storeLinks(number, stored, values), s.queryRow(total).Scan(&end))
			count = end - start
			now, loadErr := s.loadDerived(number)
			if now.inOwnerTable, now.inAgentTable = values.inOwnerTable, values.inAgentTable; !now.equal(values) {
				t.Error("the links or the aliases are not those of the note")
			}
			return errors.Join(err, loadErr)
		})
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	body := strings.Join(links, " ")
	for _, test := range []struct {
		name    string
		content Content
		most    int
	}{
		{"nothing", Content{Aliases: aliases, Body: body}, 0},
		{"a link more", Content{Aliases: aliases, Body: body + " [[new]]"}, 1},
		{"without the last link", Content{Aliases: aliases, Body: body}, 1},
		{"an alias less", Content{Aliases: aliases[1:], Body: body}, 1},
		{"an alias more", Content{Aliases: aliases, Body: body}, 1},
		{"another first link", Content{Aliases: aliases, Body: "[[first]] " + body}, 2*many + 1},
		{"no links", Content{Aliases: aliases}, many + 1},
		{"no aliases", Content{}, many},
	} {
		if got := written(test.content); got > test.most {
			t.Errorf("%s: %d rows written, want at most %d", test.name, got, test.most)
		}
	}
}

// Many links of notes with long titles must not need more memory than one connection has.
func TestUnresolvedLinksOfNotesWithLongTitles(t *testing.T) {
	const notes, linksPerNote = 12, 19_900
	notebook := newNotebook(t)
	var links strings.Builder
	for number := range linksPerNote {
		fmt.Fprintf(&links, "[[nowhere%d]] ", number)
	}
	for number := range notes {
		createNote(t, notebook, strings.Repeat("T", 980)+fmt.Sprint(number), links.String())
	}
	found, err := notebook.UnresolvedLinks(t.Context(), Owner(), Page{})
	if must(t, found, err).Total != notes*linksPerNote || len(found.Items) != UsualPageSize {
		t.Errorf("%d links of %d, want %d", len(found.Items), found.Total, notes*linksPerNote)
	}
}

// highestMemory returns how much more memory Go uses at any time while action runs. SQLite has its own memory, with its own limit.
func highestMemory(action func()) (bytes int64) {
	defer debug.SetGCPercent(debug.SetGCPercent(10)) // So that little of it is what nobody uses any more.
	inUse := func() int64 {
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		return int64(memory.HeapAlloc)
	}
	runtime.GC()
	before := inUse()
	stop, highest := make(chan struct{}), make(chan int64)
	go func() {
		var most int64
		for {
			select {
			case <-stop:
				highest <- most
				return
			case <-time.After(time.Millisecond):
				most = max(most, inUse())
			}
		}
	}()
	action()
	close(stop)
	return <-highest - before
}

// Agents choose how many links, tags and titles there are, and how long, so a list that held them all could end the server.
func TestAListKeepsOnlyItsPageInMemory(t *testing.T) {
	const wide, entries, long, most = 4, 4000, 12_000, 6 << 20
	notebook := newNotebook(t)
	agent := Agent("robot", AppendAccess)
	filler := strings.Repeat("t", 980)
	for number := range wide {
		var body strings.Builder
		for entry := range entries {
			fmt.Fprintf(&body, "[[%s%d_%d]] #%s%d_%d\n", filler, number, entry, filler, number, entry)
		}
		createAs(t, notebook, agent, Content{Title: fmt.Sprint("wide ", number), Body: body.String()}, false)
	}
	hub := createNote(t, notebook, "Hub", "")
	executeSQL(t, notebook, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?1)
		INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, title, title_key, kind, aliases, properties, body)
		SELECT 'long' || x, ?2, 0, x, x, ?3 || x, ?3 || x, ?3 || x, '[]', '{}', '' FROM c`, long, hub.RevisionID, filler)
	executeSQL(t, notebook, `INSERT INTO note_links SELECT number, 0, 'Hub', 'hub', '', '' FROM notes WHERE id LIKE 'long%'`)
	page := Page{Offset: 3000, Limit: 10}
	for name, call := range map[string]func() (count, total int, err error){
		"unresolved": func() (int, int, error) {
			found, err := notebook.UnresolvedLinks(t.Context(), agent, page)
			return len(found.Items), found.Total - wide*entries, err
		},
		"tags": func() (int, int, error) {
			found, err := notebook.Tags(t.Context(), agent, page)
			return len(found.Items), found.Total - wide*entries, err
		},
		"backlinks": func() (int, int, error) {
			found, err := notebook.Backlinks(t.Context(), agent, hub.ID, page)
			return len(found.Notes), found.Total - long, err
		},
		"kinds": func() (int, int, error) {
			found, err := notebook.Kinds(t.Context(), agent, page)
			return len(found.Items), found.Total - long - 1, err
		},
		"misfits": func() (int, int, error) { // Each has a kind of its own, which is unknown and long.
			found, err := notebook.Misfits(t.Context(), agent, page)
			return len(found.Items), found.Total - long, err
		},
		"close titles": func() (int, int, error) {
			found, err := notebook.CloseTitles(t.Context(), agent, filler)
			return 2 * len(found), 0, err
		},
	} {
		var count, difference int
		var err error
		memory := highestMemory(func() { count, difference, err = call() })
		if err != nil || count != page.Limit || difference != 0 {
			t.Errorf("%s: %d results, the total differs by %d, %v", name, count, difference, err)
		}
		t.Logf("%s: %.1f MB", name, float64(memory)/(1<<20))
		if memory > most {
			t.Errorf("%s: %d MB of memory, want at most %d", name, memory>>20, most>>20)
		}
	}
}

func TestPagesOfLists(t *testing.T) {
	notebook := newNotebook(t)
	hub := createNote(t, notebook, "Hub", "")
	createNote(t, notebook, "c", "[[Hub]] [[y]] [[Y]] [[x]] #two")
	createNote(t, notebook, "B", "[[y]] [[hub]] [[z]] [[y#part]] #one #two")
	createNote(t, notebook, "a", "[[Z]] [[Hub]] [[a]] #three")
	createAs(t, notebook, Owner(), Content{Title: "a hidden one", Body: "[[y]] [[x]] [[Hub]] #one", Kind: KindEntity, Properties: aTopic}, true)
	deleteNote(t, notebook, createNote(t, notebook, "deleted", "[[y]] [[Hub]] #four").ID)
	for viewer, want := range map[Viewer]map[string][]string{
		Owner(): {
			"unresolved": {"x in a hidden one", "x in c", "y in a hidden one", "y in B", "Y in c", "Z in a", "z in B"},
			"backlinks":  {"a", "a hidden one", "B", "c"},
			"tags":       {"one 2", "three 1", "two 2"},
			"kinds":      {"entity 1", "inbox 4"},
		},
		Agent("robot", ReadAccess): {
			"unresolved": {"x in c", "y in B", "Y in c", "Z in a", "z in B"},
			"backlinks":  {"a", "B", "c"},
			"tags":       {"one 1", "three 1", "two 2"},
			"kinds":      {"inbox 4"},
		},
	} {
		read := map[string]func(Page) ([]string, int, error){
			"unresolved": func(page Page) (texts []string, total int, err error) {
				found, err := notebook.UnresolvedLinks(t.Context(), viewer, page)
				for _, link := range found.Items {
					texts = append(texts, link.Target+" in "+link.From.Title)
				}
				return texts, found.Total, err
			},
			"backlinks": func(page Page) ([]string, int, error) {
				found, err := notebook.Backlinks(t.Context(), viewer, hub.ID, page)
				return titles(found.Notes), found.Total, err
			},
			"tags": func(page Page) (texts []string, total int, err error) {
				found, err := notebook.Tags(t.Context(), viewer, page)
				for _, tag := range found.Items {
					texts = append(texts, fmt.Sprint(tag.Tag, " ", tag.Notes))
				}
				return texts, found.Total, err
			},
			"kinds": func(page Page) (texts []string, total int, err error) {
				found, err := notebook.Kinds(t.Context(), viewer, page)
				for _, kind := range found.Items {
					texts = append(texts, fmt.Sprint(kind.Kind, " ", kind.Notes))
				}
				return texts, found.Total, err
			},
		}
		for name, all := range want {
			pages := []Page{WholeList}
			for limit := 1; limit <= len(all)+1; limit++ {
				for offset := range len(all) + 2 {
					pages = append(pages, Page{Offset: offset, Limit: limit})
				}
			}
			for _, page := range pages {
				got, total, err := read[name](page)
				start := min(page.Offset, len(all))
				if wanted := all[start : min(page.Limit, len(all)-start)+start]; err != nil || total != len(all) || !slices.Equal(got, wanted) {
					t.Errorf("%s, %+v: got %q of %d, %v, want %q of %d", name, page, got, total, err, wanted, len(all))
				}
			}
		}
	}
}

// The owner waits while an agent saves, so that must not take longer with each revision before it.
func TestFilesOfEarlierRevisionsDoNotSlowASave(t *testing.T) {
	const files, revisions, most = 500, 300, 50 * time.Millisecond
	notebook := newNotebook(t)
	agent := Agent("robot", AppendAccess)
	executeSQL(t, notebook, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?)
		INSERT INTO attachments (hash, size, uploaded_at, name, media_type, agent_uploaded_at) SELECT printf('%064x', x), 1, 1, 'a', 'a/b', 1 FROM c`, files)
	var body strings.Builder
	for number := range files {
		fmt.Fprintf(&body, "attachment:%064x ", number+1)
	}
	note := createAs(t, notebook, agent, Content{Title: "Files", Body: body.String()}, false)
	executeSQL(t, notebook, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?)
		INSERT INTO revisions (id, note_id, parent_withheld, created_at, note_created_at, author, unsent, hash, hidden, deleted, title, kind, aliases, properties, body)
		SELECT 'extra' || x, note_id, 0, 1, 1, author, 0, hash, 0, 0, title, kind, '[]', '{}', '' FROM revisions, c WHERE note_id <> '`+SchemaID+`'`, revisions)
	executeSQL(t, notebook, `INSERT INTO revision_attachments SELECT r.sequence, a.hash FROM revisions r, attachments a WHERE r.id LIKE 'extra%'`)
	quickest := time.Hour
	err := notebook.write(t.Context(), agent, agentAppending, func(s *session) error {
		s.readingOf(note.content())
		for range 5 {
			started := time.Now()
			if err := s.checkNewAttachments(note.content(), note.ID); err != nil {
				return err
			}
			quickest = min(quickest, time.Since(started))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%v", quickest)
	if quickest > most {
		t.Errorf("the files are checked in %v, want at most %v", quickest, most)
	}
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
