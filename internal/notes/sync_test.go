package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

func changesOf(t *testing.T, notebook *Notebook, after Position) ChangeList {
	t.Helper()
	list, err := notebook.Changes(t.Context(), Owner(), after, Position{}, MaxPageSize)
	return must(t, list, err)
}

func getNote(t *testing.T, place *syncPlace, id string) Note {
	t.Helper()
	note, err := place.Get(t.Context(), Owner(), id)
	return must(t, note, err)
}

// conflictNotesOf returns the notes that keep a version of a note.
func conflictNotesOf(t *testing.T, place *syncPlace, id string) (found []Note) {
	t.Helper()
	var ids []string
	err := place.read(t.Context(), Owner(), func(s *session) (err error) {
		ids, err = queryAll(s, scanText, `SELECT note_id FROM revisions WHERE author = ? ORDER BY sequence`, conflictPrefix+id)
		return err
	})
	for _, id := range must(t, ids, err) {
		found = append(found, getNote(t, place, id))
	}
	return found
}

// sharedNote is a note that the server and all devices have.
func (w *syncWorld) sharedNote(content Content) Note {
	w.t.Helper()
	note := createAs(w.t, w.devices[0].Notebook, Owner(), content, false)
	w.syncAll(w.devices...)
	return note
}

// changesFor returns what a device would be told now, and the position that it asks from.
func (w *syncWorld) changesFor(device *syncPlace, limit int) (after Position, list ChangeList) {
	w.t.Helper()
	state, err := device.SyncState(w.t.Context(), Owner())
	must(w.t, state, err)
	list, err = w.server.Changes(w.t.Context(), Owner(), state.Read, state.Proof, limit)
	return state.Read, must(w.t, list, err)
}

func (w *syncWorld) takeChanges(device *syncPlace) {
	w.t.Helper()
	after, list := w.changesFor(device, MaxPageSize)
	must(w.t, 0, device.TakeChanges(w.t.Context(), Owner(), after, list))
}

// Whoever changes a note, it gets the next number, and no number comes back after a purge.
func TestEveryChangeHasANumber(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	last := changesOf(t, notebook, Position{}).Last // After the schema.
	requireChange := func(action, id string) {
		t.Helper()
		list := changesOf(t, notebook, last)
		if len(list.Notes) != 1 || list.Notes[0].NoteID != id || list.Last.Number <= last.Number || list.Last.Mark == "" || list.Last.Mark == last.Mark {
			t.Errorf("%s: after %+v came %+v", action, last, list)
		}
		last = list.Last
	}
	note := createNote(t, notebook, "A", "a")
	requireChange("create", note.ID)
	note = edit(t, notebook, note.ID, Change{Body: pointer("b")})
	requireChange("edit", note.ID)
	note = edit(t, notebook, note.ID, newRevision(Change{}))
	requireChange("a new revision without a difference", note.ID)
	entry, _, err := notebook.CaptureAs(t.Context(), Owner(), newNoteID(time.Now().UnixMilli()), "entry", "text")
	must(t, entry, err)
	requireChange("an inbox entry with an id", entry.ID)
	note, err = notebook.Append(t.Context(), agent, note.ID, "c")
	must(t, note, err)
	requireChange("append by an agent", note.ID)
	note = edit(t, notebook, note.ID, Change{Hidden: pointer(true)})
	requireChange("hide", note.ID)
	imported, err := notebook.Import(t.Context(), Owner(), Imported{ID: "00000000-0000-4000-8000-000000000001", Created: time.UnixMilli(1),
		Updated: time.UnixMilli(2), Content: Content{Title: "Imported"}})
	must(t, imported, err)
	requireChange("import", imported.ID)
	note = deleteNote(t, notebook, note.ID)
	requireChange("delete", note.ID)
	if err := notebook.Purge(t.Context(), Owner(), note.ID, note.RevisionID); err != nil {
		t.Fatal(err)
	}
	if list := changesOf(t, notebook, last); len(list.Notes) != 0 || list.Last != last || list.Newest.Number <= last.Number {
		t.Errorf("after the purge of the newest change: %+v", list)
	}
	other := createNote(t, notebook, "B", "")
	requireChange("create after a purge", other.ID)
	edit(t, notebook, other.ID, Change{Body: pointer("")})
	if list := changesOf(t, notebook, last); len(list.Notes) != 0 {
		t.Errorf("an edit that changes nothing: %+v", list)
	}
	requireHealthy(t, notebook)
}

func TestPagesOfChanges(t *testing.T) {
	notebook := newNotebook(t)
	want := []string{}
	for number := range 7 {
		want = append(want, createNote(t, notebook, fmt.Sprint(number), "").ID)
	}
	edit(t, notebook, want[2], Change{Body: pointer("later")})
	want = slices.Concat(want[:2], want[3:], want[2:3])
	got, position := []string{}, Position{}
	want = append([]string{SchemaID}, want...)
	for {
		list, err := notebook.Changes(t.Context(), Owner(), position, Position{}, 3)
		for _, note := range must(t, list, err).Notes {
			got = append(got, note.NoteID)
		}
		position = list.Last
		if !list.More {
			break
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for name, wrong := range map[string]Position{"another mark": {position.Number, "x"}, "a later number": {position.Number + 1, position.Mark}} {
		_, err := notebook.Changes(t.Context(), Owner(), wrong, Position{}, 3)
		requireError(t, name, err, ErrUnknownPosition)
		_, err = notebook.Changes(t.Context(), Owner(), position, wrong, 3)
		requireError(t, name+" as the proof", err, ErrUnknownPosition)
	}
}

// The restored server gives the number that a device read last to another change.
func TestARestoredServerWithTheSameNumbers(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, c := w.devices[0], w.devices[1]
	x := w.sharedNote(Content{Title: "X", Body: "x"})
	backup := w.backup(w.server)
	p, q := createNote(t, a.Notebook, "P", "p"), createNote(t, a.Notebook, "Q", "q")
	w.syncAll(a, c)
	w.replace(w.server, backup)
	edit(t, w.server.Notebook, x.ID, Change{Body: pointer("x on the server")})
	edit(t, w.server.Notebook, x.ID, Change{Body: pointer("x again")}) // Now it has the number that Q had.
	w.settle()
	for _, id := range []string{p.ID, q.ID} {
		getNote(t, w.server, id)
	}
	if got := getNote(t, c, x.ID); got.Body != "x again" {
		t.Errorf("a device never hears of the change: %q", got.Body)
	}
}

// What a device only sent, and never read, must be sent again after a restore.
func TestARestoredServerWithoutWhatWasSent(t *testing.T) {
	for name, afterwards := range map[string]func(*syncWorld){
		"nothing else": func(*syncWorld) {},
		// Accepting this must not give the device a newer proof.
		"restored in the middle of a round": func(w *syncWorld) {
			other := createNote(w.t, w.devices[0].Notebook, "Other", "")
			err := w.push(w.devices[0], UnsentNote{NoteID: other.ID})
			requireError(w.t, "sending to a restored server", err, ErrUnknownPosition)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 1)
			w.sharedNote(Content{Title: "First"})
			w.settle()
			backup := w.backup(w.server)
			sent := createNote(t, w.devices[0].Notebook, "Sent", "")
			if isDone, err := w.pullAndPush(w.devices[0]); err != nil || !isDone {
				t.Fatal(isDone, err)
			}
			w.replace(w.server, backup)
			afterwards(w)
			w.settle()
			getNote(t, w.server, sent.ID)
		})
	}
}

// The answer to a push is lost, another device builds on it, and the first one goes on too.
func TestALostAnswerAddsNothingTwice(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, b := w.devices[0], w.devices[1]
	note := w.sharedNote(Content{Title: "Food", Body: "- salt\n"})
	edit(t, a.Notebook, note.ID, Change{Body: pointer("- salt\n- milk\n")})
	calls := 0
	w.disturb = func(call func(context.Context) error) error {
		err := call(t.Context())
		if calls++; getNote(t, w.server, note.ID).Body != note.Body {
			return errStopped
		}
		return err
	}
	requireError(t, "the lost answer", w.round(a), errStopped)
	w.disturb = nil
	w.syncAll(b)
	edit(t, b.Notebook, note.ID, Change{Body: pointer("- salt\n- milk\n- bread\n")})
	w.syncAll(b)
	edit(t, a.Notebook, note.ID, Change{Body: pointer("- salt\n- milk\n- eggs\n")})
	w.settle()
	if got, want := getNote(t, a, note.ID).Body, "- salt\n- milk\n- bread\n- eggs\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if found := conflictNotesOf(t, a, note.ID); len(found) != 0 {
		t.Errorf("a conflict note was made: %+v", found)
	}
}

// The merge of the other device continues from two revisions that this one has. Only from the newer one is it visible that this
// device changed a line back.
func TestAMergeStartsFromTheNewestCommonRevision(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, b := w.devices[0], w.devices[1]
	note := w.sharedNote(Content{Title: "Note", Body: "old\n\nmiddle\n\nend\n"})
	edit(t, b.Notebook, note.ID, Change{Body: pointer("old\n\nmiddle\n\nend of the other\n")})
	edit(t, a.Notebook, note.ID, Change{Body: pointer("new\n\nmiddle\n\nend\n")})
	w.syncAll(a)
	edit(t, a.Notebook, note.ID, Change{Body: pointer("old\n\nmiddle\n\nend\n")})
	w.syncAll(b)
	w.settle()
	if got, want := getNote(t, w.server, note.ID).Body, "old\n\nmiddle\n\nend of the other\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func rehashed(r SharedRevision) SharedRevision {
	stored := revision{id: r.ID, noteID: r.NoteID, parentID: r.ParentID, secondParentID: r.SecondParentID, created: r.Created.UnixMilli(),
		noteCreated: r.NoteCreated.UnixMilli(), author: r.Author, state: state{Content: r.Content, hidden: r.Hidden, deleted: r.Deleted}}
	r.Hash = stored.hash()
	return r
}

const hostileID = "HHHHHHHHHHHHHHHHHHHHHHHHHH"

// Both sides call the same functions, so a hostile device and a hostile server are refused alike.
func TestHostileRevisions(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000).UTC()
	const id = "00000000-0000-4000-8000-000000000001"
	valid := SharedRevision{ID: hostileID, NoteID: id, Created: now, NoteCreated: now, Author: "owner", Content: Content{Title: "T", Kind: "note"}}
	for name, test := range map[string]struct {
		change func(*SharedRevision)
		want   error
	}{
		"nothing wrong":        {func(r *SharedRevision) {}, nil},
		"an agent":             {func(r *SharedRevision) { r.Author = "agent:robot" }, nil},
		"an import":            {func(r *SharedRevision) { r.Author = "import" }, nil},
		"a conflict note":      {func(r *SharedRevision) { r.Author = "conflict:" + id[:35] + "2" }, nil},
		"a clock years ahead":  {func(r *SharedRevision) { r.Created = now.AddDate(3, 0, 0) }, nil},
		"the year 9999":        {func(r *SharedRevision) { r.Created = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC) }, nil},
		"the year 10000":       {func(r *SharedRevision) { r.Created = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) }, ErrBadRevision},
		"older than its note":  {func(r *SharedRevision) { r.NoteCreated = now.Add(time.Second) }, ErrBadRevision},
		"before year 1":        {func(r *SharedRevision) { r.NoteCreated = now.AddDate(-2100, 0, 0) }, ErrBadRevision},
		"a bad id":             {func(r *SharedRevision) { r.ID = "x" }, ErrBadRevision},
		"a bad id of the note": {func(r *SharedRevision) { r.NoteID = "../" + id }, ErrBadRevision},
		"its own parent":       {func(r *SharedRevision) { r.ParentID = r.ID }, ErrBadRevision},
		"a bad parent":         {func(r *SharedRevision) { r.ParentID = "x" }, ErrBadRevision},
		"only a second parent": {func(r *SharedRevision) { r.SecondParentID, r.Author = strings.Repeat("A", 26), "sync" }, ErrBadRevision},
		"two equal parents": {func(r *SharedRevision) {
			r.ParentID, r.SecondParentID, r.Author = strings.Repeat("A", 26), strings.Repeat("A", 26), "sync"
		}, ErrBadRevision},
		"a merge by an agent": {func(r *SharedRevision) {
			r.ParentID, r.SecondParentID, r.Author = strings.Repeat("A", 26), strings.Repeat("B", 26), "agent:robot"
		}, ErrBadRevision},
		"no author":                {func(r *SharedRevision) { r.Author = "" }, ErrBadRevision},
		"a withheld author":        {func(r *SharedRevision) { r.Author = "withheld" }, ErrBadRevision},
		"a first one by sync":      {func(r *SharedRevision) { r.Author = "sync" }, ErrBadRevision},
		"a later import":           {func(r *SharedRevision) { r.ParentID, r.Author = strings.Repeat("A", 26), "import" }, ErrBadRevision},
		"a later conflict note":    {func(r *SharedRevision) { r.ParentID, r.Author = strings.Repeat("A", 26), "conflict:"+id[:35]+"2" }, ErrBadRevision},
		"a conflict with itself":   {func(r *SharedRevision) { r.Author = "conflict:" + id }, ErrBadRevision},
		"a conflict with nothing":  {func(r *SharedRevision) { r.Author = "conflict:x" }, ErrBadRevision},
		"no title":                 {func(r *SharedRevision) { r.Content.Title = "" }, ErrBadTitle},
		"a title with a link mark": {func(r *SharedRevision) { r.Content.Title = "a|b" }, ErrBadTitle},
		"spaces around the title":  {func(r *SharedRevision) { r.Content.Title = " a" }, ErrBadTitle},
		"an alias like the title":  {func(r *SharedRevision) { r.Content.Aliases = []string{"t"} }, ErrBadTitle},
		"no kind":                  {func(r *SharedRevision) { r.Content.Kind = "" }, ErrBadRevision},
		"a bad kind":               {func(r *SharedRevision) { r.Content.Kind = "A b" }, ErrBadKind},
		"not UTF-8":                {func(r *SharedRevision) { r.Content.Body = "\xff" }, ErrBadText},
		"a text over the limit":    {func(r *SharedRevision) { r.Content.Body = strings.Repeat("x", MaxBodySize+1) }, ErrTooLong},
		"too many links":           {func(r *SharedRevision) { r.Content.Body = strings.Repeat("[[a]] ", MaxEntries+1) }, ErrTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			notebook := newNotebook(t)
			notebook.now = func() time.Time { return now }
			sent := valid
			test.change(&sent)
			sent = rehashed(sent)
			other := valid
			other.NoteID, other.ID = id[:35]+"9", strings.Repeat("Z", 26)
			problems, err := notebook.Receive(t.Context(), Owner(), "laptop", []SharedRevision{sent, rehashed(other)}, Position{})
			if must(t, problems, err); test.want == nil && len(problems) == 0 {
				_, err := notebook.Accept(t.Context(), Owner(), "laptop", sent.NoteID, sent.ID, Position{})
				must(t, 0, err)
				requireHealthy(t, notebook)
			} else if test.want == nil || len(problems) != 1 || !errors.Is(problems[0].Err, test.want) || !errors.Is(problems[0].Err, ErrBadRevision) {
				t.Errorf("got %v, want %v", problems, test.want)
			}
			if _, err := notebook.Accept(t.Context(), Owner(), "laptop", other.NoteID, other.ID, Position{}); err != nil {
				t.Errorf("the bad one stopped the other note: %v", err)
			}
		})
	}
	notebook := newNotebook(t)
	altered := rehashed(valid)
	altered.Content.Body = "altered"
	problems, err := notebook.Receive(t.Context(), Owner(), "laptop", []SharedRevision{altered}, Position{})
	if must(t, problems, err); len(problems) != 1 || !errors.Is(problems[0].Err, ErrBadRevision) {
		t.Errorf("an altered revision: %v", problems)
	}
}

// Each of these is valid alone, but not with the others.
func TestRevisionsThatDoNotFitTogether(t *testing.T) {
	notebook := newNotebook(t)
	now := time.UnixMilli(1_800_000_000_000).UTC()
	notebook.now = func() time.Time { return now }
	note, neighbour := createNote(t, notebook, "Note", ""), createNote(t, notebook, "Neighbour", "")
	a, b := strings.Repeat("A", 26), strings.Repeat("B", 26)
	make := func(id, parentID, body string) SharedRevision {
		return rehashed(SharedRevision{ID: id, NoteID: note.ID, ParentID: parentID, Created: now, NoteCreated: note.Created, Author: "owner",
			Content: Content{Title: "Note", Kind: "note", Body: body}})
	}
	otherDate := make(a, note.RevisionID, "")
	otherDate.NoteCreated = otherDate.NoteCreated.Add(-time.Hour)
	joining := func(sent SharedRevision, secondParentID string) SharedRevision {
		sent.SecondParentID, sent.Author = secondParentID, "sync"
		return rehashed(sent)
	}
	before := contentOf(t, notebook)
	for name, test := range map[string]struct {
		sent []SharedRevision
		head string
		want error
	}{
		"a parent of another note":        {[]SharedRevision{make(a, neighbour.RevisionID, "")}, a, ErrBadRevision},
		"a second parent of another note": {[]SharedRevision{joining(make(a, note.RevisionID, ""), neighbour.RevisionID)}, a, ErrBadRevision},
		"a missing second parent":         {[]SharedRevision{joining(make(a, note.RevisionID, ""), b)}, a, ErrMissingParent},
		"a circle":                        {[]SharedRevision{make(a, b, ""), make(b, a, "")}, a, ErrBadRevision},
		"a circle of merges":              {[]SharedRevision{joining(make(a, note.RevisionID, ""), b), joining(make(b, a, ""), note.RevisionID)}, a, ErrBadRevision},
		"another creation date":           {[]SharedRevision{rehashed(otherDate)}, a, ErrBadRevision},
		"a missing parent":                {[]SharedRevision{make(a, b, "")}, a, ErrMissingParent},
		"nothing sent":                    {nil, a, ErrMissingParent},
		"not from the current one":        {[]SharedRevision{make(a, "", "")}, a, ErrOutdated},
		"the head of another note":        {nil, neighbour.RevisionID, ErrBadRevision},
		"a revision with another content": {[]SharedRevision{make(note.RevisionID, "", "other")}, "", nil},
		"twice with other content":        {[]SharedRevision{make(a, "", "1"), make(a, "", "2")}, "", nil},
	} {
		problems, err := notebook.Receive(t.Context(), Owner(), name, test.sent, Position{})
		if must(t, problems, err); test.want == nil {
			if len(problems) != 1 || !errors.Is(problems[0].Err, ErrBadRevision) {
				t.Errorf("%s: %v", name, problems)
			}
			continue
		}
		if len(problems) != 0 {
			t.Errorf("%s: %v", name, problems)
		}
		_, err = notebook.Accept(t.Context(), Owner(), name, note.ID, test.head, Position{})
		requireError(t, name, err, test.want)
	}
	if contentOf(t, notebook) != before {
		t.Error("something was changed")
	}
	// What one device sent does not help another.
	must(t, 0, func() error {
		_, err := notebook.Receive(t.Context(), Owner(), "one", []SharedRevision{make(a, note.RevisionID, "x")}, Position{})
		return err
	}())
	_, err := notebook.Accept(t.Context(), Owner(), "two", note.ID, a, Position{})
	requireError(t, "a revision that another device sent", err, ErrMissingParent)
	_, err = notebook.Accept(t.Context(), Owner(), "one", note.ID, a, Position{})
	must(t, 0, err)
	requireHealthy(t, notebook)
}

// A device takes over the other notes, keeps the bad one on its list, and gets it when it is right again.
func TestABadNoteIsTriedAgain(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	bad, good := createNote(t, w.server.Notebook, "Bad", "text"), createNote(t, w.server.Notebook, "Good", "")
	executeSQL(t, w.server.Notebook, `UPDATE revisions SET body = 'altered' WHERE note_id = ?`, bad.ID)
	w.syncAll(device)
	getNote(t, device, good.ID)
	wanted, err := device.Wanted(t.Context(), Owner(), 0, 10)
	if must(t, wanted, err); len(wanted) != 1 || wanted[0].NoteID != bad.ID || !strings.Contains(wanted[0].Problem, "hash") {
		t.Errorf("the list has %+v", wanted)
	}
	executeSQL(t, w.server.Notebook, `UPDATE revisions SET body = 'text' WHERE note_id = ?`, bad.ID)
	w.settle()
}

// What just came from the server is not sent back to it, and after a merge only the merge is new.
func TestAPullConfirmsWhatTheServerHas(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := w.sharedNote(Content{Title: "Note", Body: "a\n\nb\n\nc\n"})
	for _, bodies := range [][2]string{{"A\n\nb\n\nc\n", ""}, {"AA\n\nb\n\nc\n", "A\n\nb\n\nC\n"}} {
		theirBody, mine := bodies[0], bodies[1]
		if mine != "" {
			edit(t, device.Notebook, note.ID, Change{Body: &mine})
		}
		theirs := edit(t, w.server.Notebook, note.ID, Change{Body: &theirBody})
		if isDone, err := w.pull(device); err != nil || !isDone {
			t.Fatal(isDone, err)
		}
		unsent, err := device.Unsent(t.Context(), Owner(), false, 0, 10)
		if must(t, unsent, err); mine == "" && len(unsent) != 0 || mine != "" && (len(unsent) != 1 || unsent[0].ConfirmedID != theirs.RevisionID) {
			t.Errorf("with my change %q, this waits to be sent: %+v", mine, unsent)
		}
	}
}

// Otherwise the next try would go on after revisions that may be the wrong ones.
func TestAProblemForgetsWhatWasReceived(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := createNote(t, w.server.Notebook, "Note", "")
	if err := device.TakeChanges(t.Context(), Owner(), Position{}, changesOf(t, w.server.Notebook, Position{})); err != nil {
		t.Fatal(err)
	}
	_, err := w.move(w.server, device, fromServer, note.ID, nil, "")
	must(t, 0, err)
	if err := device.SetProblem(t.Context(), Owner(), WantedNote{NoteID: note.ID}, ErrMissingParent, Position{}); err != nil {
		t.Fatal(err)
	}
	wanted, err := device.Wanted(t.Context(), Owner(), 0, 10)
	if must(t, wanted, err); len(wanted) != 1 || wanted[0].After != "" || wanted[0].Problem != ErrMissingParent.Error() {
		t.Errorf("got %+v", wanted)
	}
	w.settle()
}

// This device hides a conflict note as soon as it is complete, because the note that it belongs to is hidden here.
func TestAConflictNoteThatWillBeHiddenCounts(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, b := w.devices[0], w.devices[1]
	note := w.sharedNote(Content{Title: "Trip", Body: "in Rome\n"})
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("in Paris\n")})
	edit(t, b.Notebook, note.ID, Change{Body: pointer("in Oslo\n")})
	w.syncAll(b)
	separate := requireOneConflict(t, b, note.ID)
	edit(t, a.Notebook, note.ID, Change{Hidden: pointer(true)})
	requireCount := func(when string, want int) {
		t.Helper()
		found, err := a.Unsynced(t.Context(), Owner(), 10)
		if must(t, found, err).NotesToHide != want {
			t.Errorf("%s, the counts are %+v, want %d to hide", when, found, want)
		}
	}
	w.takeChanges(a)
	requireCount("before anything of the conflict note is here", 1)
	_, err := w.move(w.server, a, fromServer, separate.ID, nil, "")
	must(t, 0, err)
	requireCount("once it waits here", 2)
	w.syncAll(a)
	requireCount("after a round", 0)
	if there := getNote(t, w.server, separate.ID); !there.Hidden {
		t.Errorf("on the server it is %+v", there)
	}
}

// Two devices send at once. Both continue from the same revision, so only one can be accepted.
func TestOnlyOneOfTwoIsAccepted(t *testing.T) {
	w := newSyncWorld(t, 2)
	note := w.sharedNote(Content{Title: "Note", Body: "a\n\nb\n"})
	heads := map[*syncPlace]string{}
	for _, device := range w.devices {
		edited := edit(t, device.Notebook, note.ID, Change{Body: pointer(note.Body + device.name + "\n")})
		_, err := w.move(device, w.server, device.name, note.ID, []string{note.RevisionID}, "")
		heads[device] = edited.RevisionID
		must(t, 0, err)
	}
	results := make(chan error, len(heads))
	for device, head := range heads {
		go func() {
			_, err := w.server.Accept(context.Background(), Owner(), device.name, note.ID, head, Position{})
			results <- err
		}()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), ErrOutdated) {
		t.Errorf("got %v and %v", first, second)
	}
	before := contentOf(t, w.server.Notebook)
	for device, head := range heads { // Late and repeated.
		if _, err := w.server.Accept(t.Context(), Owner(), device.name, note.ID, head, Position{}); err != nil {
			requireError(t, "a late one", err, ErrOutdated)
		}
	}
	if contentOf(t, w.server.Notebook) != before {
		t.Error("repeating changed something")
	}
	w.settle()
}

func requireOneConflict(t *testing.T, place *syncPlace, id string) Note {
	t.Helper()
	found := conflictNotesOf(t, place, id)
	if len(found) != 1 {
		t.Fatalf("%d conflict notes, want 1", len(found))
	}
	return found[0]
}

func TestConflictNote(t *testing.T) {
	w := newSyncWorld(t, 2)
	a, b := w.devices[0], w.devices[1]
	b.name = "Bo's [old] #1 | laptop"
	note := w.sharedNote(Content{Title: "Trip", Body: "in Rome\n", Aliases: []string{"Voyage"}})
	createNote(t, a.Notebook, "Links", "[[Trip]] [[Voyage]] [[Tour]]")
	edit(t, a.Notebook, note.ID, Change{Body: pointer("Anna in Rome\n")})
	properties, err := ParseProperties([]byte(`{"n":1.50,"type":"topic"}`))
	mine := edit(t, b.Notebook, note.ID, Change{Body: pointer("in Paris\n"), Title: pointer("Tour"), Kind: pointer(KindEntity),
		Properties: pointer(must(t, properties, err)), Aliases: pointer([]string{"Voyage", "Holiday"})})
	w.settle()
	for _, place := range w.places() {
		kept := getNote(t, place, note.ID)
		if kept.Title != "Trip" || kept.Body != "Anna in Rome\n" || !slices.Equal(kept.Aliases, []string{"Voyage"}) {
			t.Errorf("the first note is %+v", kept)
		}
		separate := requireOneConflict(t, place, note.ID)
		if separate.Title != "Tour (conflict, "+w.time.Format(time.DateOnly)+", Bo's -old- -1 - laptop)" || separate.Body != mine.Body ||
			separate.Kind != mine.Kind || separate.Properties != mine.Properties || separate.Hidden || separate.InTrash() {
			t.Errorf("the separate note is %+v", separate)
		}
		for title, want := range map[string]string{"Trip": note.ID, "Voyage": note.ID, "Tour": separate.ID, "Holiday": separate.ID} {
			found, err := place.Resolve(t.Context(), Owner(), title)
			if must(t, found, err).ID != want {
				t.Errorf("%s leads to %s", title, found.Title)
			}
		}
		history := historyOf(t, place.Notebook, Owner(), separate.ID)
		if history[0].Author != "conflict:"+note.ID {
			t.Errorf("the author is %q", history[0].Author)
		}
		for _, id := range []string{note.ID, separate.ID} {
			for _, revision := range historyOf(t, place.Notebook, Agent("robot", ReadAccess), id) {
				if revision.Author != "" {
					t.Errorf("an agent sees the author %q", revision.Author)
				}
			}
		}
	}
}

func TestConflictTitles(t *testing.T) {
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct{ title, device, want string }{
		{"Trip", "laptop", "Trip (conflict, 2026-12-26, laptop)"},
		{"Trip", "", "Trip (conflict, 2026-12-26)"},
		{"Trip", " \n ", "Trip (conflict, 2026-12-26, -)"},
		{"a [b]", "x]]", "a [b] (conflict, 2026-12-26, x--)"},
		{strings.Repeat("é", 500), "laptop", strings.Repeat("é", 484) + " (conflict, 2026-12-26, laptop)"},
		{"Trip", strings.Repeat("é", 300), "Trip (conflict, 2026-12-26, " + strings.Repeat("é", 50) + ")"},
		{strings.Repeat("ŉ", 333), "x", strings.Repeat("ŉ", 324) + " (conflict, 2026-12-26, x)"}, // Longer without its case.
	} {
		if got := conflictTitle(test.title, now, test.device); got != test.want {
			t.Errorf("%.20q on %.20q: got %d bytes: %q", test.title, test.device, len(got), got)
		}
	}
}

// The first note keeps the server's state, and the separate note that of the device.
func TestConflictsWithTheTrash(t *testing.T) {
	for name, test := range map[string]struct {
		theirsDeleted, mineDeleted bool
	}{"mine": {false, true}, "theirs": {true, false}, "both": {true, true}, "none": {false, false}} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 2)
			note := w.sharedNote(Content{Title: "Trip", Body: "in Rome\n"})
			for number, isDeleted := range []bool{test.theirsDeleted, test.mineDeleted} {
				edit(t, w.devices[number].Notebook, note.ID, Change{Body: pointer(fmt.Sprint(number, " in Rome\n"))})
				if isDeleted {
					deleteNote(t, w.devices[number].Notebook, note.ID)
				}
			}
			w.settle()
			first, separate := getNote(t, w.server, note.ID), requireOneConflict(t, w.server, note.ID)
			if first.InTrash() != test.theirsDeleted || separate.InTrash() != test.mineDeleted || first.Body != "0 in Rome\n" || separate.Body != "1 in Rome\n" {
				t.Errorf("got %+v and %+v", first, separate)
			}
		})
	}
}

// Two versions that are allowed alone can be over a limit together.
func TestAMergeOverALimit(t *testing.T) {
	tags := func(prefix string, count int) string {
		var body strings.Builder
		for number := range count {
			fmt.Fprintf(&body, "#%s%d\n", prefix, number)
		}
		return body.String()
	}
	aliases := func(prefix string, count int) *[]string {
		names := make([]string, count)
		for number := range names {
			names[number] = fmt.Sprint(prefix, number)
		}
		return &names
	}
	wide := func(key string) *Properties {
		return &Properties{fmt.Sprintf(`{"%s":"%s"}`, key, strings.Repeat("x", 600<<10))}
	}
	for name, test := range map[string]struct {
		theirs, mine Change
		wantConflict bool
		wantAliases  int
	}{
		"links and tags": {Change{Body: pointer(tags("a", 12_000) + "\nmiddle\n")}, Change{Body: pointer("\nmiddle\n" + tags("b", 12_000))}, true, 0},
		"properties":     {Change{Properties: wide("a")}, Change{Properties: wide("b")}, true, 0},
		"aliases":        {Change{Aliases: aliases("a", 12_000)}, Change{Aliases: aliases("b", 12_000)}, false, MaxEntries},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 2)
			w.partSize = 32 << 20
			note := w.sharedNote(Content{Title: "Note", Body: "\nmiddle\n"})
			theirs := edit(t, w.devices[0].Notebook, note.ID, test.theirs)
			mine := edit(t, w.devices[1].Notebook, note.ID, test.mine)
			w.settle()
			merged := getNote(t, w.server, note.ID)
			if !test.wantConflict {
				if len(conflictNotesOf(t, w.server, note.ID)) > 0 || len(merged.Aliases) != test.wantAliases || !slices.Equal(merged.Aliases[:12_000], theirs.Aliases) {
					t.Errorf("the merged note has %d aliases", len(merged.Aliases))
				}
				return
			}
			if separate := requireOneConflict(t, w.server, note.ID); separate.Body != mine.Body || separate.Properties != mine.Properties ||
				!merged.content().equal(theirs.content()) {
				t.Error("the two versions are not both complete")
			}
		})
	}
}

// The separate note has a longer title, so it can be over a limit that the note itself was not.
func TestTheSeparateNoteAlwaysFits(t *testing.T) {
	now := time.UnixMilli(0)
	theirs := Content{Title: "Theirs", Kind: "note"}
	for name, mine := range map[string]Content{
		"details": {Title: "T", Kind: "note", Properties: Properties{`{"a":"` + strings.Repeat("x", MaxDetailsSize-9) + `"}`}},
		"entries": {Title: "T", Kind: "note", Body: strings.Repeat("[[a]] ", MaxEntries)},
	} {
		if err := errors.Join(mine.checkSize(), readContent(mine).checkCounts(0)); err != nil {
			t.Fatal(name, err)
		}
		separate, found := separateContent(theirs, mine, now, "laptop")
		cleaned, err := separate.clean()
		if err := errors.Join(err, found.checkCounts(len(separate.Aliases))); err != nil || !cleaned.equal(separate) || separate.Body != mine.Body || separate.Properties != mine.Properties {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestHidingReachesConflictNotes(t *testing.T) {
	agent := Agent("robot", ReadAccess)
	setUp := func(t *testing.T) (w *syncWorld, note Note) {
		w = newSyncWorld(t, 3)
		note = w.sharedNote(Content{Title: "Trip", Body: "in Rome\n"})
		edit(t, w.devices[1].Notebook, note.ID, Change{Body: pointer("Anna in Rome\n")})
		edit(t, w.devices[2].Notebook, note.ID, Change{Body: pointer("in Paris\n")})
		return w, note
	}
	requireHidden := func(t *testing.T, w *syncWorld, id string) {
		t.Helper()
		for _, place := range w.places() {
			for _, one := range append(conflictNotesOf(t, place, id), getNote(t, place, id)) {
				if _, err := place.Get(t.Context(), agent, one.ID); !errors.Is(err, ErrNotFound) {
					t.Errorf("%s: an agent can read %q", place.name, one.Title)
				}
				if found := search(t, place.Notebook, agent, "in"); len(found) > 0 {
					t.Errorf("%s: an agent finds %q", place.name, found)
				}
			}
		}
	}
	t.Run("hidden on a third device meanwhile", func(t *testing.T) {
		w, note := setUp(t)
		w.syncAll(w.devices[1], w.devices[2])
		edit(t, w.devices[0].Notebook, note.ID, Change{Hidden: pointer(true)})
		if isDone, err := w.pullAndPush(w.devices[0]); err != nil || !isDone {
			t.Fatal(isDone, err)
		}
		// Already now, before any other device syncs.
		separate := requireOneConflict(t, w.server, note.ID)
		if !separate.Hidden {
			t.Error("the server lets agents read the conflict note")
		}
		w.settle()
		requireHidden(t, w, note.ID)
		if merges := countIn(t, w.server.Notebook, `revisions WHERE note_id = ? AND second_parent_id IS NOT NULL`, separate.ID); merges > 0 {
			t.Errorf("%d merges only because each side hid the note", merges)
		}
	})
	t.Run("hidden by one of the two", func(t *testing.T) {
		for position := range 2 {
			w, note := setUp(t)
			edit(t, w.devices[1+position].Notebook, note.ID, Change{Hidden: pointer(true)})
			w.settle()
			requireHidden(t, w, note.ID)
			separate := requireOneConflict(t, w.server, note.ID)
			if history := historyOf(t, w.server.Notebook, Owner(), separate.ID); len(history) != 1 {
				t.Errorf("the conflict note was not hidden from the start: it has %d revisions", len(history))
			}
		}
	})
	t.Run("the conflict note comes last", func(t *testing.T) {
		w, note := setUp(t)
		w.syncAll(w.devices[1])
		device := w.devices[2]
		if isDone, err := w.pull(device); err != nil || !isDone {
			t.Fatal(isDone, err)
		}
		edit(t, w.server.Notebook, note.ID, Change{Hidden: pointer(true)})
		separate := requireOneConflict(t, device, note.ID)
		if err := w.push(device, UnsentNote{NoteID: separate.ID}); err != nil {
			t.Fatal(err)
		}
		if !getNote(t, w.server, separate.ID).Hidden {
			t.Error("the server lets agents read a new conflict note of a hidden note")
		}
		w.settle()
		requireHidden(t, w, note.ID)
	})
	t.Run("hidden by a merge on the device that has the conflict note", func(t *testing.T) {
		w, note := setUp(t)
		w.syncAll(w.devices[1])
		device := w.devices[2]
		for range 2 { // First the conflict, then a merge with the hidden version. Nothing is sent, so the server cannot help.
			if isDone, err := w.pull(device); err != nil || !isDone {
				t.Fatal(isDone, err)
			}
			edit(t, w.server.Notebook, note.ID, Change{Hidden: pointer(true)})
			edit(t, device.Notebook, note.ID, Change{Kind: pointer(KindEntity), Properties: &aTopic})
		}
		if !getNote(t, device, note.ID).Hidden || !requireOneConflict(t, device, note.ID).Hidden {
			t.Error("agents on the device can read the conflict note")
		}
		w.settle()
		requireHidden(t, w, note.ID)
	})
	t.Run("a conflict note of a conflict note", func(t *testing.T) {
		w, note := setUp(t)
		w.settle()
		separate := requireOneConflict(t, w.server, note.ID)
		edit(t, w.devices[1].Notebook, separate.ID, Change{Body: pointer("in Pisa\n")})
		edit(t, w.devices[2].Notebook, separate.ID, Change{Body: pointer("in Bari\n")})
		w.settle()
		edit(t, w.server.Notebook, note.ID, Change{Hidden: pointer(true)})
		if second := requireOneConflict(t, w.server, separate.ID); !second.Hidden {
			t.Error("the second conflict note is visible")
		}
		w.settle()
		requireHidden(t, w, separate.ID)
	})
	t.Run("shown again by the owner", func(t *testing.T) {
		w, note := setUp(t)
		w.settle()
		edit(t, w.server.Notebook, note.ID, Change{Hidden: pointer(true)})
		separate := requireOneConflict(t, w.server, note.ID)
		edit(t, w.server.Notebook, separate.ID, Change{Hidden: pointer(false)})
		edit(t, w.server.Notebook, note.ID, Change{Body: pointer("later\n")})
		w.devices = append(w.devices, w.open("new laptop", store.Create, w.newPath()))
		w.syncAll(w.devices[3])
		if getNote(t, w.devices[3], separate.ID).Hidden {
			t.Error("a new device hides what the owner has shown")
		}
	})
}

// If a received revision is hidden, agents lose sight of the files, also if a later one shows the note again.
func TestHiddenRevisionsHideTheFilesOfAgents(t *testing.T) {
	w := newSyncWorld(t, 1)
	agent := Agent("robot", WriteAccess)
	file, err := w.server.AddAttachment(t.Context(), agent, "a.txt", "", strings.NewReader("content"))
	must(t, file, err)
	note := createAs(t, w.server.Notebook, agent, Content{Title: "Note", Body: "attachment:" + file.Hash}, false)
	w.settle()
	edit(t, w.devices[0].Notebook, note.ID, Change{Hidden: pointer(true)})
	edit(t, w.devices[0].Notebook, note.ID, Change{Body: pointer("nothing")})
	edit(t, w.devices[0].Notebook, note.ID, Change{Hidden: pointer(false)})
	w.settle()
	if count := countIn(t, w.server.Notebook, `attachments WHERE agent_uploaded_at IS NOT NULL`); count > 0 {
		t.Error("the file still counts as one that an agent uploaded")
	}
}

// The same old note is imported on two devices, with another creation date.
func TestImportsAreJoined(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	for name, test := range map[string]struct {
		body      string
		conflicts int
	}{"equal": {"text\n", 0}, "saved on Windows": {"text\r\n", 0}, "different": {"other\n", 1}} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 2)
			for number, body := range []string{"text\n", test.body} {
				created := time.UnixMilli(int64(1000 * (2 - number)))
				_, err := w.devices[number].Import(t.Context(), Owner(), Imported{ID: id, Created: created, Updated: created, Content: Content{Title: "Old", Body: body}})
				must(t, 0, err)
			}
			w.settle()
			note := getNote(t, w.devices[1], id)
			if found := conflictNotesOf(t, w.server, id); len(found) != test.conflicts || note.Body != "text\n" || note.Created.UnixMilli() != 2000 {
				t.Errorf("%d conflict notes, and the note is %+v", len(found), note)
			}
			w.time = w.time.Add(time.Second)
			edit(t, w.devices[1].Notebook, id, Change{Body: pointer("later")}) // Continues with the new date.
			w.settle()
		})
	}
}

// The order in which two databases get the same revisions differs, and with it the time at which each has seen an alias.
func TestAliasDatesFollowTheParents(t *testing.T) {
	w := newSyncWorld(t, 2)
	note := w.sharedNote(Content{Title: "Note", Body: "a\n\nb\n\nc\n"})
	add := func(device *syncPlace, hours int, aliases ...string) {
		w.time = w.time.Add(time.Duration(hours) * time.Hour)
		edit(t, device.Notebook, note.ID, Change{Aliases: &aliases})
	}
	add(w.devices[1], 1, "both", "second")
	add(w.devices[0], 1, "both", "first")
	add(w.devices[0], 1, "first")
	add(w.devices[0], 1, "first", "both") // Later again here, but on the other side without a break.
	want := w.time.Add(-3 * time.Hour).UnixMilli()
	w.settle()
	for _, place := range w.places() {
		if countIn(t, place.Notebook, `note_aliases WHERE alias_key = 'both' AND since = ?`, want) != 1 {
			t.Errorf("%s has another date", place.name)
		}
		before := databaseText(t, place.Notebook)
		if err := place.Repair(t.Context(), Owner()); err != nil {
			t.Fatal(err)
		}
		if databaseText(t, place.Notebook) != before {
			t.Errorf("%s: a repair gives other data", place.name)
		}
	}
}

// Someone types while the merge is computed. It would wait 10 seconds and fail if the lock were held.
func TestANoteThatChangesDuringItsMerge(t *testing.T) {
	w := newSyncWorld(t, 2)
	device := w.devices[1]
	note := w.sharedNote(Content{Title: "Note", Body: "a\n\nb\n\nc\n"})
	edit(t, w.devices[0].Notebook, note.ID, Change{Body: pointer("A\n\nb\n\nc\n")})
	w.syncAll(w.devices[0])
	edit(t, device.Notebook, note.ID, Change{Body: pointer("a\n\nb\n\nC\n")})
	head, err := w.move(w.server, device, fromServer, note.ID, nil, "")
	must(t, head, err)
	usual, calls := device.now, 0
	device.now = func() time.Time {
		if calls++; calls == 2 { // The first one is for reading both versions, and this one for the date of the merge.
			edit(t, device.Notebook, note.ID, Change{Body: pointer("a\n\nb\n\nC typed\n")})
		}
		return usual()
	}
	if _, err := device.Merge(t.Context(), Owner(), WantedNote{NoteID: note.ID}, head, "laptop", Position{}); err != nil {
		t.Fatal(err)
	}
	device.now = usual
	w.settle()
	if got := getNote(t, w.server, note.ID).Body; got != "A\n\nb\n\nC typed\n" {
		t.Errorf("got %q", got)
	}
}

// Until a hidden note is hidden on the server too, agents can read it there.
func TestHidingIsSentFirst(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	secret := w.sharedNote(Content{Title: "Secret"})
	hidden := createAs(t, device.Notebook, Owner(), Content{Title: "Already hidden"}, true)
	w.settle()
	plain := createNote(t, device.Notebook, "Plain", "")
	edit(t, device.Notebook, hidden.ID, Change{Body: pointer("more")})
	edit(t, device.Notebook, secret.ID, Change{Hidden: pointer(true)})
	for hiding, want := range map[bool][]string{true: {secret.ID}, false: {plain.ID, hidden.ID}} {
		unsent, err := device.Unsent(t.Context(), Owner(), hiding, 0, 10)
		got := []string{}
		for _, note := range must(t, unsent, err) {
			got = append(got, note.NoteID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("hiding %t: got %q, want %q", hiding, got, want)
		}
	}
	// The server would refuse a note that it has in a newer version.
	edit(t, w.server.Notebook, secret.ID, Change{Body: pointer("newer")})
	w.takeChanges(device)
	if unsent, err := device.Unsent(t.Context(), Owner(), true, 0, 10); len(must(t, unsent, err)) != 0 {
		t.Errorf("it would send %+v", unsent)
	}
}

// A purge stays where it is done. The others keep the note, and nothing gets stuck.
func TestAPurgeLeavesSyncConsistent(t *testing.T) {
	w := newSyncWorld(t, 2)
	note := w.sharedNote(Content{Title: "Secret", Body: "the purged text"})
	other := w.sharedNote(Content{Title: "Other"})
	w.settle()
	for number, place := range []*syncPlace{w.server, w.devices[0]} {
		if number == 0 { // A part of a new version waits on the server.
			edit(t, w.devices[0].Notebook, note.ID, Change{Body: pointer("the purged text, changed")})
			_, err := w.move(w.devices[0], place, "laptop", note.ID, nil, "")
			must(t, 0, err)
		}
		deleted := deleteNote(t, place.Notebook, note.ID)
		if err := place.Purge(t.Context(), Owner(), note.ID, deleted.RevisionID); err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"waiting_revisions", "revisions", "notes"} {
			if countIn(t, place.Notebook, table+` WHERE body LIKE '%purged%'`) > 0 {
				t.Errorf("%s: the purged text is still in %s", place.name, table)
			}
		}
		requireHealthy(t, place.Notebook)
	}
	w.syncAll(w.devices[1])
	edit(t, w.devices[1].Notebook, note.ID, Change{Body: pointer("written on after the purge")})
	edit(t, w.devices[1].Notebook, other.ID, Change{Body: pointer("x")})
	w.settle() // The history is complete again everywhere.
}

func TestWaitingRevisions(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	content := "content"
	file, err := w.server.AddAttachment(t.Context(), Owner(), "a.txt", "", strings.NewReader(content))
	must(t, file, err)
	note := createNote(t, device.Notebook, "Note", "attachment:"+file.Hash)
	receive := func(sender string) (string, error) { return w.move(device, w.server, sender, note.ID, nil, "") }
	_, err = receive("laptop")
	must(t, 0, err)
	_, err = receive("other laptop") // Its next part comes later, and until then this one counts as new too.
	must(t, 0, err)
	w.time = w.time.Add(48 * time.Hour)
	if removed, err := w.server.RemoveUnusedAttachments(t.Context(), Owner(), w.time); must(t, removed, err) != 0 {
		t.Error("the file of a note that is still arriving was removed")
	}
	usual := mostWaiting
	mostWaiting = 1000
	t.Cleanup(func() { mostWaiting = usual })
	edit(t, device.Notebook, note.ID, Change{Body: pointer(strings.Repeat("x", 1000))})
	_, err = receive("full laptop")
	requireError(t, "too much that waits", err, ErrTooLong)
	mostWaiting = usual
	_, err = receive("other laptop")
	must(t, 0, err)
	w.time = w.time.Add(6 * 24 * time.Hour) // Now the first one has waited for 8 days, and the second for 6.
	problems, err := w.server.Receive(t.Context(), Owner(), "third", nil, Position{})
	must(t, problems, err)
	for sender, want := range map[string]int{"laptop": 0, "other laptop": 2, "full laptop": 0} {
		if got := countIn(t, w.server.Notebook, `waiting_revisions WHERE sender = ?`, sender); got != want {
			t.Errorf("%d revisions of %s wait, want %d", got, sender, want)
		}
	}
}

// A device that was stopped in the middle of a long history goes on where it was.
func TestALongHistoryInParts(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := createNote(t, w.server.Notebook, "Long", "")
	for number := range 150 {
		edit(t, w.server.Notebook, note.ID, Change{Body: pointer(fmt.Sprint(number))})
	}
	w.partSize = 3000
	calls := 0
	w.disturb = func(call func(context.Context) error) error {
		if calls++; calls > 40 {
			return errStopped
		}
		return call(t.Context())
	}
	requireError(t, "a stop", w.round(device), errStopped)
	wanted, err := device.Wanted(t.Context(), Owner(), 0, 10)
	if len(must(t, wanted, err)) != 1 || wanted[0].After == "" {
		t.Fatalf("got %+v", wanted)
	}
	waiting := countIn(t, device.Notebook, `waiting_revisions`)
	part, err := w.server.RevisionsAfter(t.Context(), Owner(), note.ID, wanted[0].Have, wanted[0].After, Position{}, 1<<30)
	if must(t, part, err); waiting == 0 || waiting+len(part.Revisions) != 151 || part.More {
		t.Errorf("%d revisions wait, and %d are still to come", waiting, len(part.Revisions))
	}
	w.settle()
	// From then on, only what is new.
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("new")})
	w.takeChanges(device)
	wanted, err = device.Wanted(t.Context(), Owner(), 0, 10)
	must(t, wanted, err)
	part, err = w.server.RevisionsAfter(t.Context(), Owner(), note.ID, wanted[0].Have, wanted[0].After, Position{}, 1<<30)
	if must(t, part, err); len(part.Revisions) != 1 {
		t.Errorf("%d revisions are sent for one change", len(part.Revisions))
	}
}

// Every database of a version before sync gets numbers in the order of its changes, and everything in it waits to be sent.
func TestDatabasesFromBeforeSync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	old := openNotebook(t, path, store.Key{}, store.Create)
	first, second := createNote(t, old, "First", "1"), createNote(t, old, "Second", "2")
	edit(t, old, first.ID, Change{Title: pointer("First again")})
	third := createAs(t, old, Agent("robot", AppendAccess), Content{Title: "Third"}, false)
	before := databaseText(t, old)
	err := old.store.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(t.Context(), removeSchema+`DROP TABLE note_sync; DROP TABLE changes; DROP TABLE waiting_revisions; DROP TABLE sync_state;
			DROP TABLE sync_wanted; DROP INDEX revisions_conflict; UPDATE revisions SET unsent = 1;
			DROP TABLE access_devices; DROP TABLE access_pairing_codes; DROP TABLE access_identity;
			DROP TABLE consulted_notes; DROP INDEX notes_live_created; DROP TABLE note_properties;
			PRAGMA user_version=3`)
		return err
	})
	if err := errors.Join(err, old.store.Close()); err != nil {
		t.Fatal(err)
	}
	notebook := openNotebook(t, path, store.Key{}, store.Open)
	requireHealthy(t, notebook)
	if got := databaseText(t, notebook); got != before {
		t.Errorf("the content differs: %s", firstDifference(got, before))
	}
	ids, marks := []string{}, map[string]bool{}
	for position := (Position{}); ; {
		list, err := notebook.Changes(t.Context(), Owner(), position, Position{}, 1)
		if len(must(t, list, err).Notes) == 0 {
			break
		}
		position = list.Last
		ids, marks[position.Mark] = append(ids, list.Notes[0].NoteID), true
	}
	if !slices.Equal(ids, []string{second.ID, first.ID, third.ID, SchemaID}) || len(marks) != 4 {
		t.Errorf("the changes are %q, with %d marks", ids, len(marks))
	}
	unsent, err := notebook.Unsent(t.Context(), Owner(), false, 0, 10)
	if len(must(t, unsent, err)) != 4 {
		t.Errorf("%d notes wait to be sent, want 4", len(unsent))
	}
	w := newSyncWorld(t, 1)
	w.devices[0].Notebook, w.devices[0].path = notebook, path
	w.settle()
}

// Properties are not only equal in value: the hash covers their text.
func TestPropertiesStayAsTheyAreWritten(t *testing.T) {
	const text = `{"a":"<&>\u2028/é","b":[1.50,{"y":1e3,"z":null}],"😀":true}`
	w := newSyncWorld(t, 2)
	properties, err := ParseProperties([]byte(text))
	note := w.sharedNote(Content{Title: "Note", Properties: must(t, properties, err)})
	added := func(key string) *Properties {
		more, err := properties.With(map[string]json.RawMessage{key: json.RawMessage(`2.0`)}, nil)
		return pointer(must(t, more, err))
	}
	edit(t, w.devices[0].Notebook, note.ID, Change{Properties: added("c")})
	edit(t, w.devices[1].Notebook, note.ID, Change{Properties: added("d")})
	w.settle()
	want, err := added("c").With(map[string]json.RawMessage{"d": json.RawMessage(`2.0`)}, nil)
	if got := getNote(t, w.server, note.ID).Properties; got != must(t, want, err) {
		t.Errorf("got %s, want %s", got, want)
	}
}

// X changes before the backup and after it, so after the restore it is back at a place that the device has read already.
func TestARestoreBetweenTwoPages(t *testing.T) {
	for name, isKnown := range map[string]bool{"a new note": false, "a known note": true} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 1)
			device := w.devices[0]
			x := createNote(t, w.server.Notebook, "X", "1")
			if isKnown {
				w.settle()
			}
			edit(t, w.server.Notebook, x.ID, Change{Body: pointer("2")})
			for number := range 4 {
				createNote(t, w.server.Notebook, fmt.Sprint(number), "")
			}
			backup := w.backup(w.server)
			edit(t, w.server.Notebook, x.ID, Change{Body: pointer("3")})
			after, list := w.changesFor(device, 4)
			if !list.More {
				t.Fatal("one page has everything")
			}
			must(t, 0, device.TakeChanges(t.Context(), Owner(), after, list))
			w.replace(w.server, backup)
			if isKnown {
				edit(t, device.Notebook, x.ID, Change{Hidden: pointer(true)})
			}
			w.settle()
			if got := getNote(t, w.server, x.ID); got.Body != "2" || got.Hidden != isKnown {
				t.Errorf("the server has %+v", got)
			}
		})
	}
}

// Two devices have a change that the restored server does not have, and both merge it with the same newer version. Then the two
// merges share two newest revisions.
func TestSeveralNewestSharedRevisions(t *testing.T) {
	setUp := func(t *testing.T) (w *syncWorld, note Note) {
		w = newSyncWorld(t, 2)
		note = w.sharedNote(Content{Title: "Note", Body: "one\n\ntwo\n\nthree\n"})
		w.settle()
		backup := w.backup(w.server)
		edit(t, w.devices[0].Notebook, note.ID, Change{Body: pointer("ONE\n\ntwo\n\nthree\n")})
		w.syncAll(w.devices...)
		w.replace(w.server, backup)
		edit(t, w.server.Notebook, note.ID, Change{Body: pointer("one\n\ntwo\n\nTHREE\n")})
		for _, device := range w.devices {
			for range 2 { // The first one ends with a full comparison.
				_, err := w.pull(device)
				must(t, 0, err)
			}
		}
		return w, note
	}
	t.Run("nothing contradicts", func(t *testing.T) {
		w, note := setUp(t)
		edit(t, w.devices[1].Notebook, note.ID, Change{Body: pointer("ONE\n\nTWO\n\nTHREE\n")})
		w.settle()
		if got := getNote(t, w.server, note.ID).Body; got != "ONE\n\nTWO\n\nTHREE\n" || len(conflictNotesOf(t, w.server, note.ID)) > 0 {
			t.Errorf("got %q, with %d conflict notes", got, len(conflictNotesOf(t, w.server, note.ID)))
		}
		if countIn(t, w.server.Notebook, severalStarts) == 0 {
			t.Error("the merges do not share two revisions")
		}
	})
	t.Run("one device takes a change back", func(t *testing.T) {
		w, note := setUp(t)
		mine := edit(t, w.devices[1].Notebook, note.ID, Change{Body: pointer("one\n\ntwo\n\nTHREE\n"), Hidden: pointer(true)})
		w.settle()
		if separate := requireOneConflict(t, w.server, note.ID); separate.Body != mine.Body || !separate.Hidden || !getNote(t, w.server, note.ID).Hidden {
			t.Errorf("got %+v", separate)
		}
	})
}

// Each merge of the server joins one more old revision, and none of these is before another.
func TestTooManyNewestSharedRevisions(t *testing.T) {
	for starts, wantConflicts := range map[int]int{mostStarts: 0, mostStarts + 1: 1} {
		w := newSyncWorld(t, 1)
		device := w.devices[0]
		now := w.time.Add(-time.Hour).UTC()
		id := "00000000-0000-4000-8000-000000000001"
		make := func(kind string, number int, parentID, secondParentID, body string) SharedRevision {
			author := "owner"
			if secondParentID != "" {
				author = "sync"
			}
			return rehashed(SharedRevision{ID: kind + strings.Repeat("A", 24) + string(rune('A'+number)), NoteID: id, ParentID: parentID, SecondParentID: secondParentID,
				Created: now, NoteCreated: now, Author: author, Content: Content{Title: "T", Kind: "note", Body: body}})
		}
		first := make("F", 0, "", "", "a\n\nb\n\nc\n")
		branches := []SharedRevision{}
		for number := range starts {
			branches = append(branches, make("B", number, first.ID, "", first.Content.Body))
		}
		// Both sides join the same branches, each with its own merges.
		join := func(kind, body string) []SharedRevision {
			joined := append([]SharedRevision{first}, branches...)
			last := branches[0].ID
			for number := 1; number < starts; number++ {
				next := make(kind, number, last, branches[number].ID, body)
				joined, last = append(joined, next), next.ID
			}
			return joined
		}
		for place, sent := range map[*syncPlace][]SharedRevision{w.server: join("S", "A\n\nb\n\nc\n"), device: join("D", "a\n\nb\n\nC\n")} {
			problems, err := place.Receive(t.Context(), Owner(), "", sent, Position{})
			if must(t, problems, err); len(problems) > 0 {
				t.Fatal(problems)
			}
			_, err = place.Accept(t.Context(), Owner(), "", id, sent[len(sent)-1].ID, Position{})
			must(t, 0, err)
		}
		w.settle()
		if got := len(conflictNotesOf(t, w.server, id)); got != wantConflicts {
			t.Errorf("%d starts: %d conflict notes, want %d", starts, got, wantConflicts)
		} else if body := getNote(t, w.server, id).Body; got == 0 && body != "A\n\nb\n\nC\n" {
			t.Errorf("%d starts: %q", starts, body)
		}
	}
}

// The date of a note never goes back, so a note that was changed with a wrong clock keeps the wrong date.
func TestAWrongClock(t *testing.T) {
	const year = 365 * 24 * time.Hour
	for _, ahead := range []time.Duration{year, -year} {
		w := newSyncWorld(t, 2)
		device := w.devices[0]
		note := w.sharedNote(Content{Title: "Note", Body: "a\n\nb\n"})
		device.ahead = ahead
		edit(t, device.Notebook, note.ID, Change{Body: pointer("A\n\nb\n")})
		w.time = w.time.Add(time.Second)
		theirs := edit(t, w.server.Notebook, note.ID, Change{Body: pointer("a\n\nB\n")})
		w.syncAll(device) // The date of this merge comes from the wrong clock too.
		if got := getNote(t, w.server, note.ID); got.Body != "A\n\nB\n" || got.Updated.Before(theirs.Updated) {
			t.Errorf("clock %v ahead: the server has %+v", ahead, got)
		}
		device.ahead = 0
		edit(t, device.Notebook, note.ID, Change{Hidden: pointer(true)})
		w.syncAll(device)
		if !getNote(t, w.server, note.ID).Hidden {
			t.Errorf("clock %v ahead: agents on the server can see the hidden note", ahead)
		}
		w.settle()
	}
}

// Everybody else waits while a history is copied, but not while it is read and checked, which takes most of the time.
func TestALongHistoryDoesNotBlock(t *testing.T) {
	const revisions = 10_000
	w := newSyncWorld(t, 1)
	now := w.time.UTC()
	const id = "00000000-0000-4000-8000-000000000001"
	history := make([]SharedRevision, revisions)
	for number := range history {
		history[number] = SharedRevision{ID: revisionNumber(number), NoteID: id, Created: now, NoteCreated: now, Author: "owner",
			Content: Content{Title: "T", Kind: "note", Body: fmt.Sprint(number)}}
		if number > 0 {
			history[number].ParentID = history[number-1].ID
		}
		history[number] = rehashed(history[number])
	}
	head := history[revisions-1].ID
	for name, take := range map[string]func() error{
		"accept": func() error {
			_, err := w.server.Accept(t.Context(), Owner(), "", id, head, Position{})
			return err
		},
		"merge": func() error {
			_, err := w.devices[0].Merge(t.Context(), Owner(), WantedNote{NoteID: id}, head, "laptop", Position{})
			return err
		},
	} {
		place := map[string]*syncPlace{"accept": w.server, "merge": w.devices[0]}[name]
		problems, err := place.Receive(t.Context(), Owner(), "", history, Position{})
		if must(t, problems, err); len(problems) > 0 {
			t.Fatal(problems)
		}
		done := make(chan error)
		begin := time.Now()
		go func() { done <- take() }()
		var longest time.Duration
		for isDone := false; !isDone; {
			select {
			case err := <-done:
				must(t, 0, err)
				isDone = true
			default:
				started := time.Now()
				_, err := place.Create(t.Context(), Owner(), Content{Title: fmt.Sprint(time.Now().UnixNano())}, false)
				must(t, 0, err)
				longest = max(longest, time.Since(started))
			}
		}
		took := time.Since(begin)
		t.Logf("%s: took %v, and another save waited at most %v", name, took, longest)
		if longest > took/2 {
			t.Errorf("%s: another save waited for %v of %v", name, longest, took)
		}
	}
}

func revisionNumber(number int) string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	id := []byte(strings.Repeat("A", 26))
	for position := 25; number > 0; position-- {
		id[position] = letters[number%32]
		number /= 32
	}
	return string(id)
}

func TestTheServerLimitsOneStep(t *testing.T) {
	w := newSyncWorld(t, 2)
	device := w.devices[0]
	note := createNote(t, device.Notebook, "Long", "0")
	for number := range 9 {
		edit(t, device.Notebook, note.ID, Change{Body: pointer(fmt.Sprint(number + 1))})
	}
	for name, set := range map[string]func(*testing.T){
		"revisions": func(t *testing.T) { setForTest(t, &mostRevisionsAtOnce, 9) },
		"bytes":     func(t *testing.T) { setForTest(t, &mostBytesAtOnce, 5000) },
	} {
		t.Run(name, func(t *testing.T) {
			set(t)
			other := createNote(t, device.Notebook, "Other "+name, "")
			w.syncAll(device)
			getNote(t, w.server, other.ID)
			unsent, err := device.Unsent(t.Context(), Owner(), false, 0, 10)
			if must(t, unsent, err); len(unsent) != 1 || !strings.Contains(unsent[0].Problem, "over a limit: 10 revisions") {
				t.Errorf("this waits: %+v", unsent)
			}
		})
	}
	w.syncAll(device)
	setForTest(t, &mostRevisionsAtOnce, 9)
	w.settle() // A device takes over what is over the limit.
}

// One note that the server refuses must not keep the others.
func TestARefusedNoteDoesNotStopTheOthers(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	bad, good := createNote(t, device.Notebook, "Bad", "text"), createNote(t, device.Notebook, "Good", "")
	executeSQL(t, device.Notebook, `UPDATE revisions SET body = 'altered' WHERE note_id = ?`, bad.ID)
	w.syncAll(device)
	getNote(t, w.server, good.ID)
	unsent, err := device.Unsent(t.Context(), Owner(), false, 0, 10)
	if must(t, unsent, err); len(unsent) != 1 || unsent[0].NoteID != bad.ID || !strings.Contains(unsent[0].Problem, "hash") {
		t.Errorf("this waits: %+v", unsent)
	}
	executeSQL(t, device.Notebook, `UPDATE revisions SET body = 'text' WHERE note_id = ?`, bad.ID)
	w.settle()
	if left := countIn(t, device.Notebook, `note_sync WHERE problem <> ''`); left > 0 {
		t.Errorf("%d notes still have a problem", left)
	}
}

// A program writes to a note faster than it can be merged.
func TestANoteThatChangesAllTheTime(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	busy := w.sharedNote(Content{Title: "Busy", Body: "a\n\nb\n"})
	theirs := edit(t, w.server.Notebook, busy.ID, Change{Body: pointer("A\n\nb\n")})
	edit(t, device.Notebook, busy.ID, Change{Body: pointer("a\n\nb\n- 0\n")})
	other, mine := createNote(t, w.server.Notebook, "Other", ""), createNote(t, device.Notebook, "Mine", "")
	usual, attempts := device.now, 0
	device.now = func() time.Time {
		// A session reads the clock too, but while it has the lock.
		if caller, _, _, _ := runtime.Caller(1); strings.HasSuffix(runtime.FuncForPC(caller).Name(), "planMerge") {
			attempts++
			_, err := device.Append(t.Context(), Agent("robot", WriteAccess), busy.ID, "- more\n")
			must(t, 0, err)
		}
		return usual()
	}
	w.syncAll(device)
	for _, waits := range []struct {
		place *syncPlace
		id    string
	}{{device, other.ID}, {w.server, mine.ID}} {
		getNote(t, waits.place, waits.id)
	}
	wanted, err := device.Wanted(t.Context(), Owner(), 0, 10)
	if must(t, wanted, err); len(wanted) != 1 || wanted[0].NoteID != busy.ID {
		t.Fatalf("the list has %+v", wanted)
	}
	attempts = 0
	_, err = device.Merge(t.Context(), Owner(), wanted[0], theirs.RevisionID, "laptop", Position{})
	requireError(t, "the merge", err, ErrChangedMeanwhile)
	if attempts != mostAttempts {
		t.Errorf("the merge was tried %d times, want %d", attempts, mostAttempts)
	}
	device.now = usual
	w.settle()
}

// Until the hiding is sent, agents on the server can read the note.
func TestHidingDoesNotWaitForThePull(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	secret, both := w.sharedNote(Content{Title: "Secret"}), w.sharedNote(Content{Title: "Both", Body: "a\n"})
	edit(t, device.Notebook, secret.ID, Change{Hidden: pointer(true)})
	edit(t, device.Notebook, both.ID, Change{Hidden: pointer(true)})
	edit(t, w.server.Notebook, both.ID, Change{Body: pointer("b\n")}) // The server refuses this one until it is merged.
	for number := range 20 {
		createNote(t, w.server.Notebook, fmt.Sprint(number), "")
	}
	calls := 0
	w.disturb = func(call func(context.Context) error) error {
		if calls++; calls > 14 {
			return errStopped
		}
		return call(t.Context())
	}
	requireError(t, "a stop in the pull", w.round(device), errStopped)
	if !getNote(t, w.server, secret.ID).Hidden {
		t.Error("the server still shows the note")
	}
	w.settle()
	if !getNote(t, w.server, both.ID).Hidden {
		t.Error("the server still shows the note that was changed on both sides")
	}
}

// The first round has the revision B, then the second one learns of C, and then the first one merges B.
func TestTwoRoundsOfOneDevice(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := w.sharedNote(Content{Title: "Note", Body: "a"})
	learn := func() WantedNote {
		w.takeChanges(device)
		wanted, err := device.Wanted(t.Context(), Owner(), 0, 10)
		return must(t, wanted, err)[0]
	}
	for name, finish := range map[string]func(wanted WantedNote, head string) error{
		"merged": func(wanted WantedNote, head string) error {
			_, err := device.Merge(t.Context(), Owner(), wanted, head, "laptop", Position{})
			return err
		},
		"not found": func(wanted WantedNote, _ string) error {
			return device.SetProblem(t.Context(), Owner(), wanted, ErrNotFound, changesOf(t, w.server.Notebook, Position{}).Newest)
		},
	} {
		edit(t, w.server.Notebook, note.ID, Change{Body: pointer(name + " b")})
		first := learn()
		head, err := w.move(w.server, device, fromServer, note.ID, nil, "")
		must(t, head, err)
		edit(t, w.server.Notebook, note.ID, Change{Body: pointer(name + " c")})
		learn()
		must(t, 0, finish(first, head))
		w.syncAll(device)
		if got := getNote(t, device, note.ID).Body; got != name+" c" {
			t.Errorf("%s: the device stays at %q", name, got)
		}
	}
	// The answers of two pushes come in the other order.
	newer, older := Position{1000, "00000000000003e8"}, Position{999, "00000000000003e7"}
	for _, proof := range []Position{newer, older} {
		must(t, 0, device.Confirm(t.Context(), Owner(), note.ID, note.RevisionID, proof))
	}
	state, err := device.SyncState(t.Context(), Owner())
	if must(t, state, err); state.Proof != newer {
		t.Errorf("the proof is %+v", state.Proof)
	}
}

// A part is never larger than asked for, unless one revision alone is.
func TestPartsKeepTheirSize(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Note", strings.Repeat("0", 100))
	for number, length := range []int{100, 5000, 100, 100} {
		edit(t, notebook, note.ID, Change{Body: pointer(strings.Repeat(fmt.Sprint(number+1), length))})
	}
	counts, after := []int{}, ""
	for {
		part, err := notebook.RevisionsAfter(t.Context(), Owner(), note.ID, nil, after, Position{}, 1500)
		must(t, part, err)
		counts, after = append(counts, len(part.Revisions)), part.Revisions[len(part.Revisions)-1].ID
		if part.Size > 1500 && len(part.Revisions) > 1 {
			t.Errorf("%d revisions have %d bytes", len(part.Revisions), part.Size)
		}
		if !part.More {
			break
		}
	}
	if want := []int{2, 1, 2}; !slices.Equal(counts, want) {
		t.Errorf("the parts have %v revisions, want %v", counts, want)
	}
}

// The server does not have the note any longer, so nobody can send it.
func TestANoteThatIsGoneIsWantedNoMore(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := createNote(t, w.server.Notebook, "Note", "")
	must(t, 0, device.TakeChanges(t.Context(), Owner(), Position{}, changesOf(t, w.server.Notebook, Position{})))
	deleted := deleteNote(t, w.server.Notebook, note.ID)
	must(t, 0, w.server.Purge(t.Context(), Owner(), note.ID, deleted.RevisionID))
	w.syncAll(device)
	if left := countIn(t, device.Notebook, `sync_wanted`); left > 0 {
		t.Errorf("%d notes are still wanted", left)
	}
}

// Agents must lose sight of their files with the note, also if sync hides it.
func TestSyncHidesTheFilesOfAgents(t *testing.T) {
	agent := Agent("robot", WriteAccess)
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := w.sharedNote(Content{Title: "Trip", Body: "in Rome\n"})
	upload := func(content string) string {
		file, err := device.AddAttachment(t.Context(), agent, content, "", strings.NewReader(content))
		return "attachment:" + must(t, file, err).Hash
	}
	visible := func() int { return countIn(t, device.Notebook, `attachments WHERE agent_uploaded_at IS NOT NULL`) }
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("Anna in Rome\n")})
	edit(t, device.Notebook, note.ID, Change{Body: pointer("in Paris " + upload("of the conflict note") + "\n")})
	w.syncAll(device)
	separate := requireOneConflict(t, device, note.ID)
	// The first file is in the history of the first note too, and this one is not.
	edit(t, device.Notebook, separate.ID, Change{Body: pointer(separate.Body + upload("added later") + "\n")})
	if visible() != 2 {
		t.Fatal("the files are hidden already")
	}
	edit(t, device.Notebook, note.ID, Change{Hidden: pointer(true)})
	if visible() != 0 {
		t.Error("agents still see a file of the hidden conflict note")
	}
	other := w.sharedNote(Content{Title: "Other", Body: "a\n\nb\n"})
	edit(t, w.server.Notebook, other.ID, Change{Hidden: pointer(true)})
	edit(t, device.Notebook, other.ID, Change{Body: pointer("a\n\nb\n\n" + upload("of a merged note") + "\n")})
	w.syncAll(device)
	if !getNote(t, device, other.ID).Hidden || visible() != 0 {
		t.Error("agents still see the file of a note that a merge has hidden")
	}
}

// The id of the revision that hides a conflict note can be calculated. Nobody may take it for something else.
func TestTheIDOfAHidingCannotBeTaken(t *testing.T) {
	w := newSyncWorld(t, 3)
	note := w.sharedNote(Content{Title: "Trip", Body: "in Rome\n"})
	edit(t, w.devices[1].Notebook, note.ID, Change{Body: pointer("Anna in Rome\n")})
	edit(t, w.devices[2].Notebook, note.ID, Change{Body: pointer("in Paris\n")})
	w.settle()
	separate := requireOneConflict(t, w.server, note.ID)
	hiding := revision{noteID: separate.ID, parentID: separate.RevisionID, created: separate.Updated.UnixMilli(),
		noteCreated: separate.Created.UnixMilli(), author: authorSync, state: separate.state()}
	hiding.hidden = true
	hiding.id = hiding.hidingID()
	usual := hiding.shared()
	for name, change := range map[string]func(*SharedRevision){
		"for another note": func(r *SharedRevision) {
			r.NoteID, r.ParentID, r.Author = "00000000-0000-4000-8000-000000000001", "", "owner"
		},
		"with another text":     func(r *SharedRevision) { r.Content.Body = "altered" },
		"for a visible one":     func(r *SharedRevision) { r.Hidden = false },
		"by the owner":          func(r *SharedRevision) { r.Author = "owner" },
		"by sync without an id": func(r *SharedRevision) { r.ID = hostileID },
	} {
		sent := usual
		change(&sent)
		problems, err := w.server.Receive(t.Context(), Owner(), "hostile", []SharedRevision{rehashed(sent)}, Position{})
		if must(t, problems, err); len(problems) != 1 || !errors.Is(problems[0].Err, ErrBadRevision) {
			t.Errorf("%s: %v", name, problems)
		}
	}
	edit(t, w.server.Notebook, note.ID, Change{Hidden: pointer(true)})
	if got := getNote(t, w.server, separate.ID); !got.Hidden || got.RevisionID != hiding.id {
		t.Errorf("the conflict note is %+v, and its hiding should be %s", got, hiding.id)
	}
	w.settle()
}

// An empty call would keep everybody waiting while it adds up what waits.
func TestReceivingNothingTakesNoLock(t *testing.T) {
	w := newSyncWorld(t, 1)
	err := w.server.write(t.Context(), Owner(), owner, func(*session) error {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		problems, err := w.server.Receive(ctx, Owner(), "laptop", nil, Position{})
		if len(problems) > 0 {
			t.Error(problems)
		}
		return err
	})
	must(t, 0, err)
}

func TestTheLimitOfWhatWaitsIsForEachSender(t *testing.T) {
	notebook := newNotebook(t)
	setForTest(t, &mostWaiting, 3000)
	now := time.UnixMilli(1_700_000_000_000).UTC()
	make := func(number int) SharedRevision {
		return rehashed(SharedRevision{ID: revisionNumber(number), NoteID: fmt.Sprintf("00000000-0000-4000-8000-%012d", number), Created: now, NoteCreated: now,
			Author: "owner", Content: Content{Title: "T", Kind: "note", Body: strings.Repeat("x", 900)}})
	}
	for _, sender := range []string{"one", "two"} {
		for repeat := range 2 { // What waits already is not counted twice.
			problems, err := notebook.Receive(t.Context(), Owner(), sender, []SharedRevision{make(1), make(2), make(3)}, Position{})
			if must(t, problems, err); len(problems) != 1 || problems[0].NoteID != make(3).NoteID || !errors.Is(problems[0].Err, ErrWaitingFull) || errors.Is(problems[0].Err, ErrTooLong) {
				t.Errorf("%s, try %d: %v", sender, repeat, problems)
			}
		}
	}
	if waiting := countIn(t, notebook, `waiting_revisions`); waiting != 4 {
		t.Errorf("%d revisions wait, want 4", waiting)
	}
}

// A server that was restored must not keep what it cannot use, also if the device does not ask it to accept anything yet.
func TestReceivingNeedsAKnownProof(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := createNote(t, device.Notebook, "Note", "")
	part, err := device.RevisionsAfter(t.Context(), Owner(), note.ID, nil, "", Position{}, 1<<20)
	must(t, part, err)
	unknown := Position{7, "0123456789abcdef"}
	for _, sent := range [][]SharedRevision{nil, part.Revisions} {
		_, err = w.server.Receive(t.Context(), Owner(), "laptop", sent, unknown)
		requireError(t, "an unknown proof", err, ErrUnknownPosition)
	}
	// The server can also be replaced between the first look and the storing.
	_, _, err = w.server.receiveNote(t.Context(), Owner(), "laptop", note.ID, part.Revisions, 0, unknown)
	requireError(t, "an unknown proof at the storing", err, ErrUnknownPosition)
	if waiting := countIn(t, w.server.Notebook, `waiting_revisions`); waiting != 0 {
		t.Errorf("%d revisions wait", waiting)
	}
}

// Tiny versions fill a part by their number, not by their size.
func TestAPartHasALimitedNumberOfRevisions(t *testing.T) {
	w := newSyncWorld(t, 1)
	note := createNote(t, w.server.Notebook, "Note", "0")
	for number := range MaxPartRevisions {
		edit(t, w.server.Notebook, note.ID, Change{Body: pointer(fmt.Sprint(number + 1))})
	}
	after := ""
	for _, want := range []int{MaxPartRevisions, 1} {
		part, err := w.server.RevisionsAfter(t.Context(), Owner(), note.ID, nil, after, Position{}, 1<<30)
		if must(t, part, err); len(part.Revisions) != want || part.More != (want > 1) {
			t.Fatalf("a part has %d revisions, want %d, and more is %v", len(part.Revisions), want, part.More)
		}
		after = part.Revisions[want-1].ID
	}
}

// Revisions can wait for days. If one is damaged meanwhile, it must not become a part of the history.
func TestDamageOfWhatWaits(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := createNote(t, device.Notebook, "Note", "text")
	head := edit(t, device.Notebook, note.ID, Change{Kind: pointer(KindEntity), Properties: &aTopic}).RevisionID
	receive := func() {
		_, err := w.move(device, w.server, device.name, note.ID, nil, "")
		must(t, 0, err)
	}
	receive()
	executeSQL(t, w.server.Notebook, `UPDATE waiting_revisions SET body = 'altered' WHERE id = ?`, note.RevisionID)
	accept := func() error {
		_, err := w.server.Accept(t.Context(), Owner(), device.name, note.ID, head, Position{})
		return err
	}
	requireError(t, "a damaged revision", accept(), ErrBadRevision)
	if waiting := countIn(t, w.server.Notebook, `waiting_revisions`); waiting > 0 {
		t.Errorf("%d revisions still wait, so sending them again would change nothing", waiting)
	}
	receive()
	must(t, 0, accept())
	requireHealthy(t, w.server.Notebook)
}

func TestListsOfAHostileServer(t *testing.T) {
	notebook := newNotebook(t)
	const id = "00000000-0000-4000-8000-000000000001"
	mark := func(number int64) Position { return Position{number, fmt.Sprintf("%016x", number)} }
	after := mark(10)
	executeSQL(t, notebook, `UPDATE sync_state SET read_number = ?, read_mark = ?`, after.Number, after.Mark)
	valid := func() ChangeList {
		return ChangeList{Notes: []ChangedNote{{id, hostileID, 11}, {id[:35] + "2", hostileID, 13}}, Last: mark(13), Newest: mark(20), More: true}
	}
	for name, change := range map[string]func(*ChangeList){
		"a bad note":             func(l *ChangeList) { l.Notes[0].NoteID = strings.Repeat("x", 100_000) },
		"a bad revision":         func(l *ChangeList) { l.Notes[1].RevisionID = "x" },
		"not after the last one": func(l *ChangeList) { l.Notes[0].Number = 10 },
		"in another order":       func(l *ChangeList) { l.Notes[1].Number = 11 },
		"another end":            func(l *ChangeList) { l.Last = mark(14) },
		"a negative end":         func(l *ChangeList) { l.Notes, l.Last, l.More = nil, mark(-5), false },
		"back":                   func(l *ChangeList) { l.Notes, l.Last, l.More = nil, Position{}, false },
		"nothing, but more":      func(l *ChangeList) { l.Notes, l.Last = nil, after },
		"a long mark":            func(l *ChangeList) { l.Last.Mark = strings.Repeat("a", 100_000) },
		"no newest one":          func(l *ChangeList) { l.Newest = Position{} },
		"an older newest one":    func(l *ChangeList) { l.Newest = mark(12) },
		"too many": func(l *ChangeList) {
			l.Notes = nil
			for number := range MaxPageSize + 1 {
				l.Notes = append(l.Notes, ChangedNote{id, hostileID, int64(11 + number)})
			}
			l.Last, l.Newest = mark(int64(11+MaxPageSize)), mark(int64(11+MaxPageSize))
		},
	} {
		list := valid()
		change(&list)
		requireError(t, name, notebook.TakeChanges(t.Context(), Owner(), after, list), ErrBadChanges)
	}
	state, err := notebook.SyncState(t.Context(), Owner())
	if must(t, state, err); state != (SyncState{Read: after}) || countIn(t, notebook, `sync_wanted`) > 0 {
		t.Errorf("something was stored: %+v", state)
	}
	must(t, 0, notebook.TakeChanges(t.Context(), Owner(), after, valid()))
	must(t, 0, notebook.TakeChanges(t.Context(), Owner(), mark(13), ChangeList{Last: mark(13), Newest: mark(21)}))
	state, err = notebook.SyncState(t.Context(), Owner())
	if must(t, state, err); state != (SyncState{Read: mark(13), Proof: mark(21)}) || countIn(t, notebook, `sync_wanted`) != 2 {
		t.Errorf("after the valid lists: %+v", state)
	}
}

// A merge can join two first revisions, but not make room for a third one.
func TestCheckCountsFirstRevisions(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	w := newSyncWorld(t, 2)
	for number, device := range w.devices {
		date := time.UnixMilli(int64(1000 * (number + 1)))
		_, err := device.Import(t.Context(), Owner(), Imported{ID: id, Created: date, Updated: date, Content: Content{Title: "Old"}})
		must(t, 0, err)
	}
	w.settle()
	edit(t, w.server.Notebook, id, Change{Body: pointer("x")})
	requireHealthy(t, w.server.Notebook)
	executeSQL(t, w.server.Notebook, `UPDATE revisions SET parent_id = NULL WHERE id = (SELECT revision_id FROM notes WHERE id = ?)`, id)
	problems, err := w.server.Check(t.Context(), Owner())
	if must(t, problems, err); !slices.ContainsFunc(problems, func(p Problem) bool { return strings.Contains(p.Detail, "3 first revisions") }) {
		t.Errorf("got %+v", problems)
	}
}

// beforeCall does something before the call of a round with this number, counted from 1.
func (w *syncWorld) beforeCall(actions map[int]func()) {
	calls := 0
	w.disturb = func(call func(context.Context) error) error {
		calls++
		if action := actions[calls]; action != nil {
			action()
		}
		return call(w.t.Context())
	}
}

// The calls of a pull that takes over one note.
const (
	callForRevisions = 4 // After Changes, TakeChanges and Wanted.
	callToMerge      = 6
)

// The owner restores the wrong backup, and then the right one. The wrong server does not have the note, but that must not count.
func TestTwoRestoresInOnePull(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := w.sharedNote(Content{Title: "Note", Body: "1"})
	w.settle()
	other := newSyncWorld(t, 0)
	wrong := other.backup(other.server)
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("2")})
	right := w.backup(w.server)
	w.beforeCall(map[int]func(){
		callForRevisions:     func() { w.replace(w.server, wrong) },
		callForRevisions + 1: func() { w.replace(w.server, right) },
	})
	if isDone, err := w.pull(device); err != nil || isDone {
		t.Errorf("the pull ended with %t, %v, and it should compare everything", isDone, err)
	}
	edit(t, device.Notebook, note.ID, Change{Hidden: pointer(true)})
	w.settle()
	if got := getNote(t, w.server, note.ID); got.Body != "2" || !got.Hidden {
		t.Errorf("the server has %+v", got)
	}
}

// The server is restored to a backup without any change, so it can only say "not found" with the position before the first one.
func TestARestoreToAnEmptyServer(t *testing.T) {
	for _, isTwice := range []bool{false, true} { // Whether another round compares everything while this one still wants the note.
		t.Run(fmt.Sprint(isTwice), func(t *testing.T) {
			w := newSyncWorld(t, 1)
			device := w.devices[0]
			empty := w.backup(w.server)
			note := w.sharedNote(Content{Title: "The only note", Body: "1"})
			edit(t, w.server.Notebook, note.ID, Change{Body: pointer("2")})
			full := w.backup(w.server)
			w.beforeCall(map[int]func(){callForRevisions: func() {
				w.replace(w.server, empty)
				if isTwice {
					w.disturb = nil
					must(t, 0, w.compareAll(device))
				}
			}})
			isDone, err := w.pull(device)
			if must(t, isDone, err); isDone != isTwice {
				t.Errorf("the pull ended with %t", isDone)
			}
			w.settle()
			if got := getNote(t, w.server, note.ID).Body; got != "1" {
				t.Errorf("the empty server got %q", got)
			}
			w.replace(w.server, full)
			w.settle()
			if got := getNote(t, device, note.ID).Body; got != "2" {
				t.Errorf("the device stays at %q", got)
			}
		})
	}
}

// A purge on the server is taken back with a backup. Nothing else changed there since, so only the number of the purge tells the device.
func TestARestoreAfterAPurge(t *testing.T) {
	for name, test := range map[string]struct {
		afterDeletion func(w *syncWorld)
		pull          func(w *syncWorld, purge func())
	}{
		"told by the list of changes": {
			// Otherwise the device reads only to before the deletion, and hears of it after the restore.
			func(w *syncWorld) { createNote(w.t, w.server.Notebook, "Other", "") },
			func(w *syncWorld, purge func()) {
				purge()
				w.syncAll(w.devices[0])
			},
		},
		"told when it asks for the note": {
			func(w *syncWorld) {}, // Pulling another note would bring the newest change too.
			func(w *syncWorld, purge func()) {
				w.beforeCall(map[int]func(){callForRevisions: purge})
				isDone, err := w.pull(w.devices[0])
				if must(w.t, isDone, err); !isDone {
					w.t.Fatal("the pull did not end")
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSyncWorld(t, 1)
			note := w.sharedNote(Content{Title: "Note", Body: "1"})
			w.settle()
			edit(t, w.server.Notebook, note.ID, Change{Body: pointer("2")})
			deleted := deleteNote(t, w.server.Notebook, note.ID)
			test.afterDeletion(w)
			backup := w.backup(w.server)
			test.pull(w, func() { must(t, 0, w.server.Purge(t.Context(), Owner(), note.ID, deleted.RevisionID)) })
			w.replace(w.server, backup)
			edit(t, w.devices[0].Notebook, note.ID, Change{Hidden: pointer(true)})
			w.settle()
			if got := getNote(t, w.server, note.ID); got.Body != "2" || !got.Hidden {
				t.Errorf("the server has %+v", got)
			}
		})
	}
}

// Only the answer that a note is gone proves something, and only if it is newer than the proof that the device has.
func TestTheProofThatANoteIsGone(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := createNote(t, w.server.Notebook, "Note", "")
	w.takeChanges(device)
	wanted, err := device.Wanted(t.Context(), Owner(), 0, 10)
	must(t, wanted, err)
	state, err := device.SyncState(t.Context(), Owner())
	before := must(t, state, err).Proof
	deleted := deleteNote(t, w.server.Notebook, note.ID)
	must(t, 0, w.server.Purge(t.Context(), Owner(), note.ID, deleted.RevisionID))
	part, err := w.server.RevisionsAfter(t.Context(), Owner(), note.ID, nil, "", before, 1<<20)
	requireError(t, "asking for a purged note", err, ErrNotFound)
	if newest := changesOf(t, w.server.Notebook, Position{}).Newest; part.Newest != newest || newest.Number <= before.Number {
		t.Errorf("the newest change is %+v, and the answer has %+v", newest, part.Newest)
	}
	// Such an answer may come from something else than the server.
	for _, proof := range []Position{{}, {part.Newest.Number, "x"}, {-1, part.Newest.Mark}} {
		requireError(t, "gone without a proof", device.SetProblem(t.Context(), Owner(), wanted[0], ErrNotFound, proof), ErrBadChanges)
	}
	if left := countIn(t, device.Notebook, `sync_wanted`); left != 1 {
		t.Errorf("%d notes are wanted after an answer without a proof", left)
	}
	older := wanted[0]
	older.Number--
	must(t, 0, device.SetProblem(t.Context(), Owner(), older, ErrNotFound, Position{}))
	if left := countIn(t, device.Notebook, `sync_wanted`); left != 1 {
		t.Errorf("%d notes are wanted after an answer about an older change", left)
	}
	for _, step := range []struct {
		name    string
		problem error
		proof   Position
		want    Position
	}{
		{"another problem", ErrBadRevision, part.Newest, before},
		{"gone", ErrNotFound, part.Newest, part.Newest},
		{"gone, by an older answer", ErrNotFound, before, part.Newest},
	} {
		must(t, 0, device.SetProblem(t.Context(), Owner(), wanted[0], step.problem, step.proof))
		state, err := device.SyncState(t.Context(), Owner())
		if must(t, state, err); state.Proof != step.want {
			t.Errorf("%s: the proof is %+v, want %+v", step.name, state.Proof, step.want)
		}
	}
}

// The device gets a revision that is newer than the list of changes, and then the server loses it. It must be sent back.
func TestARestoreBeforeAMerge(t *testing.T) {
	w := newSyncWorld(t, 1)
	note := w.sharedNote(Content{Title: "Note", Body: "1"})
	w.settle()
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("2")})
	backup := w.backup(w.server)
	w.beforeCall(map[int]func(){
		callForRevisions: func() { edit(t, w.server.Notebook, note.ID, Change{Body: pointer("3")}) },
		callToMerge:      func() { w.replace(w.server, backup) },
	})
	_, err := w.pull(w.devices[0])
	must(t, 0, err)
	if got := getNote(t, w.devices[0], note.ID).Body; got != "3" {
		t.Fatalf("the device has %q", got)
	}
	w.settle()
	if got := getNote(t, w.server, note.ID).Body; got != "3" {
		t.Errorf("the server stays at %q", got)
	}
}

// What the server refuses because it is too long must not take the place of the others.
func TestALongNoteDoesNotKeepOthersAway(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	secret := w.sharedNote(Content{Title: "Secret", Body: strings.Repeat("s", 2000)})
	w.settle()
	setForTest(t, &mostWaiting, 20_000)
	w.partSize = 4000
	long := createNote(t, device.Notebook, "Drawing", "")
	for number := range 12 {
		edit(t, device.Notebook, long.ID, Change{Body: pointer(fmt.Sprint(number, strings.Repeat("x", 2000)))})
	}
	w.syncAll(device)
	for number := range 3 {
		edit(t, device.Notebook, secret.ID, Change{Body: pointer(fmt.Sprint(number, strings.Repeat("s", 2000)))})
	}
	edit(t, device.Notebook, secret.ID, Change{Hidden: pointer(true)})
	w.syncAll(device)
	if !getNote(t, w.server, secret.ID).Hidden {
		t.Error("agents on the server still see the hidden note")
	}
	if waiting := countIn(t, w.server.Notebook, `waiting_revisions`); waiting > 0 {
		t.Errorf("%d revisions of the long note still wait", waiting)
	}
	unsent, err := device.Unsent(t.Context(), Owner(), false, 0, 10)
	if must(t, unsent, err); len(unsent) != 1 || unsent[0].NoteID != long.ID || !strings.Contains(unsent[0].Problem, "would wait") {
		t.Errorf("this waits to be sent: %+v", unsent)
	}
}

// With a problem, only what waits of that note from that sender goes away, and its place is free at once.
func TestAProblemFreesWhatWaited(t *testing.T) {
	now := time.UnixMilli(1_700_000_000_000).UTC()
	const long, second, third = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"
	make := func(noteID string, number int) SharedRevision {
		sent := SharedRevision{ID: revisionNumber(number), NoteID: noteID, Created: now, NoteCreated: now, Author: "owner",
			Content: Content{Title: "T", Kind: "note", Body: strings.Repeat("x", 900)}}
		if number > 1 && noteID == long {
			sent.ParentID = revisionNumber(number - 1)
		}
		return rehashed(sent)
	}
	altered := make(long, 2)
	altered.Content.Body = "altered"
	setForTest(t, &mostWaiting, 4500) // Three revisions.
	for name, sent := range map[string][]SharedRevision{
		"over the limit":                {make(long, 2), make(long, 3)},
		"altered":                       {altered},
		"altered after a right one":     {make(long, 2), altered},
		"here already, but not equal":   {rehashed(SharedRevision{ID: revisionNumber(1), NoteID: long, Created: now, NoteCreated: now, Author: "owner", Content: Content{Title: "U", Kind: "note"}})},
		"new, then one that is unequal": {make(long, 2), rehashed(SharedRevision{ID: revisionNumber(1), NoteID: long, Created: now, NoteCreated: now, Author: "owner", Content: Content{Title: "U", Kind: "note"}})},
	} {
		notebook := newNotebook(t)
		notebook.now = func() time.Time { return now }
		receive := func(sender string, revisions ...SharedRevision) []NoteProblem {
			problems, err := notebook.Receive(t.Context(), Owner(), sender, revisions, Position{})
			return must(t, problems, err)
		}
		if problems := slices.Concat(receive("one", make(long, 1), make(second, 10)), receive("two", make(long, 1))); len(problems) > 0 {
			t.Fatal(problems)
		}
		problems := receive("one", append(slices.Clone(sent), make(third, 20), make(third, 21))...)
		if len(problems) != 1 || problems[0].NoteID != long {
			t.Errorf("%s: got %v", name, problems)
		}
		for _, waits := range []struct {
			sender, noteID string
			want           int
		}{{"one", long, 0}, {"one", second, 1}, {"one", third, 2}, {"two", long, 1}} {
			if got := countIn(t, notebook, `waiting_revisions WHERE sender = ? AND note_id = ?`, waits.sender, waits.noteID); got != waits.want {
				t.Errorf("%s: %d revisions of %s wait from %s, want %d", name, got, waits.noteID, waits.sender, waits.want)
			}
		}
	}
}

// The note is hidden here, and the visible version of the server refers to a file that agents uploaded on both sides.
func TestAMergeHidesTheFilesOfBothVersions(t *testing.T) {
	agent := Agent("robot", WriteAccess)
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := w.sharedNote(Content{Title: "Trip", Body: "a\n\nb\n"})
	var hash string
	for _, place := range w.places() {
		file, err := place.AddAttachment(t.Context(), agent, "file.txt", "", strings.NewReader("of the trip"))
		hash = must(t, file, err).Hash
	}
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("a\n\nb\n\nattachment:" + hash + "\n")})
	edit(t, device.Notebook, note.ID, Change{Hidden: pointer(true)})
	w.settle()
	for _, place := range w.places() {
		_, err := place.Attachment(t.Context(), agent, hash)
		requireError(t, "an agent on the "+place.name+" asks for the file", err, ErrNotFound)
	}
}

// Everything is compared while a page of changes is on its way. If that page counted, the device would go on after it and never hear of
// the note again.
func TestAListFromBeforeAComparison(t *testing.T) {
	w := newSyncWorld(t, 1)
	device := w.devices[0]
	note := w.sharedNote(Content{Title: "Note", Body: "1"})
	w.settle()
	edit(t, w.server.Notebook, note.ID, Change{Body: pointer("2")})
	w.takeChanges(device)
	createNote(t, w.server.Notebook, "Other", "")
	after, list := w.changesFor(device, 4)
	must(t, 0, device.CompareAll(t.Context(), Owner()))
	must(t, 0, device.TakeChanges(t.Context(), Owner(), after, list))
	state, err := device.SyncState(t.Context(), Owner())
	if must(t, state, err); state != (SyncState{}) {
		t.Errorf("the device is at %+v", state)
	}
	w.settle()
	// The number alone does not tell: a restored server gives it again.
	position, list := w.changesFor(device, 4)
	position.Mark = strings.Repeat("0", 16)
	list.Last = position
	list.Newest.Number++
	must(t, 0, device.TakeChanges(t.Context(), Owner(), position, list))
	before := state
	state, err = device.SyncState(t.Context(), Owner())
	if must(t, state, err); state == before || state.Read.Mark == position.Mark || state.Proof == list.Newest {
		t.Errorf("a list from after another change was taken: %+v", state)
	}
}

// Two versions can share several newest revisions. Whatever differs between the results is a conflict, and the order does not count.
func TestMergeFromSeveralRevisions(t *testing.T) {
	with := func(body string, change func(*state)) state {
		made := state{Content: Content{Title: "Note", Kind: "note", Body: body}}
		if change != nil {
			change(&made)
		}
		return made
	}
	hidden := func(s *state) { s.hidden = true }
	deleted := func(s *state) { s.deleted = true }
	topic := func(s *state) { s.Kind = "topic" }
	for name, test := range map[string]struct {
		starts       [2]state
		theirs, mine state
		isConflict   bool
	}{
		"both give the same":     {[2]state{with("a\n\nb\n", nil), with("a\n\nb\n", topic)}, with("A\n\nb\n", topic), with("a\n\nB\n", topic), false},
		"only hiding differs":    {[2]state{with("a\n", nil), with("a\n", hidden)}, with("a\n", hidden), with("a\n", nil), true},
		"only the trash differs": {[2]state{with("a\n", nil), with("a\n", deleted)}, with("a\n", deleted), with("a\n", nil), true},
		"only the kind differs":  {[2]state{with("a\n\nb\n", nil), with("a\n\nb\n", topic)}, with("A\n\nb\n", topic), with("a\n\nB\n", nil), true},
		"only one conflicts":     {[2]state{with("a\n", nil), with("mine\n", nil)}, with("theirs\n", nil), with("mine\n", nil), true},
	} {
		for _, starts := range [][]state{{test.starts[0], test.starts[1]}, {test.starts[1], test.starts[0]}} {
			merged, _, isConflict, err := mergeFromEach(starts, test.theirs, test.mine)
			must(t, 0, err)
			if isConflict != test.isConflict || merged.hidden != (test.theirs.hidden || test.mine.hidden) {
				t.Errorf("%s: conflict %t, hidden %t", name, isConflict, merged.hidden)
			}
			if isConflict && !merged.Content.equal(test.theirs.Content) {
				t.Errorf("%s: after a conflict the note is %+v", name, merged)
			}
		}
	}
}

// A new part arrives after the note was found to be expired, but before anything is removed.
func TestWhatExpiresIsLookedAtAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newSyncWorld(t, 1)
		device := w.devices[0]
		waiting := []Note{createNote(t, device.Notebook, "Arriving", ""), createNote(t, device.Notebook, "Expired", "")}
		for _, note := range waiting {
			_, err := w.move(device, w.server, "laptop", note.ID, nil, "")
			must(t, 0, err)
		}
		w.time = w.time.Add(longestWait + time.Hour)
		done := make(chan error)
		err := w.server.write(t.Context(), Owner(), owner, func(s *session) error {
			go func() {
				_, err := w.server.Receive(context.WithoutCancel(t.Context()), Owner(), "third", nil, Position{})
				done <- err
			}()
			synctest.Wait() // Now it has read, and waits for the lock.
			return s.execute(`INSERT INTO waiting_revisions (sender, received_at, size, id, note_id, parent_withheld, created_at, note_created_at, author, hash,
					hidden, deleted, attachments, title, kind, aliases, properties, body)
				SELECT sender, ?, size, ?, note_id, parent_withheld, created_at, note_created_at, author, hash, hidden, deleted, attachments, title, kind,
					aliases, properties, body FROM waiting_revisions WHERE note_id = ?`, s.now, revisionNumber(1), waiting[0].ID)
		})
		must(t, 0, errors.Join(err, <-done))
		for position, want := range []int{2, 0} {
			if got := countIn(t, w.server.Notebook, `waiting_revisions WHERE note_id = ?`, waiting[position].ID); got != want {
				t.Errorf("%s: %d revisions wait, want %d", waiting[position].Title, got, want)
			}
		}
	})
}
