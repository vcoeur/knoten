package notes

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// newRevision asks for a revision with a new id, as the web page does.
func newRevision(change Change) Change {
	change.RevisionID = pointer(rand.Text())
	return change
}

func saveAgain(t *testing.T, notebook *Notebook, viewer Viewer, note Note) (Note, error) {
	t.Helper()
	return notebook.Edit(t.Context(), viewer, note.ID, note.RevisionID, newRevision(Change{}))
}

func TestNewRevisionWithoutADifference(t *testing.T) {
	notebook := newNotebook(t)
	first := createAs(t, notebook, Owner(), Content{Title: "Tree", Kind: KindEntity, Properties: aTopic, Body: "[[Leaf]] #wood", Aliases: []string{"Trees"}}, false)

	same, err := notebook.Edit(t.Context(), Owner(), first.ID, first.RevisionID, Change{Body: &first.Body})
	if must(t, same, err).RevisionID != first.RevisionID {
		t.Error("a save without a difference makes a revision by itself")
	}
	asked := newRevision(Change{})
	second, err := notebook.Edit(t.Context(), Owner(), first.ID, first.RevisionID, asked)
	must(t, second, err)
	if second.RevisionID != *asked.RevisionID || !second.state().equal(first.state()) || second.Updated.Before(first.Updated) {
		t.Errorf("got %+v after %+v", second, first)
	}
	history, err := notebook.Revisions(t.Context(), Owner(), first.ID, WholeList)
	if must(t, history, err); history.Total != 2 || !slices.ContainsFunc(history.Revisions, func(r RevisionSummary) bool { return r.ID == second.RevisionID && r.ParentID == first.RevisionID }) {
		t.Errorf("the history is %+v", history)
	}
	third, err := notebook.Edit(t.Context(), Owner(), second.ID, second.RevisionID, newRevision(Change{Title: pointer("Oak")}))
	if must(t, third, err).Title != "Oak" || !slices.Contains(third.Aliases, "Tree") {
		t.Errorf("a change that asks for a revision too: got %+v", third)
	}
	requireHealthy(t, notebook)
}

// The answer to a request that shows a note never came. The owner hides the note, and then the request arrives.
func TestALateRequestCannotShowAHiddenNote(t *testing.T) {
	notebook := newNotebook(t)
	hidden := createAs(t, notebook, Owner(), Content{Title: "Secret"}, true)
	late := func() error {
		_, err := notebook.Edit(t.Context(), Owner(), hidden.ID, hidden.RevisionID, newRevision(Change{Hidden: pointer(false)}))
		return err
	}
	now, err := notebook.Edit(t.Context(), Owner(), hidden.ID, hidden.RevisionID, newRevision(Change{Hidden: pointer(true)}))
	must(t, now, err)
	requireError(t, "the late request", late(), ErrConflict)
	after, err := notebook.Get(t.Context(), Owner(), hidden.ID)
	if must(t, after, err); !after.Hidden || after.RevisionID != now.RevisionID {
		t.Errorf("the note is now %+v", after.Summary)
	}
}

func TestWhoMayAskForANewRevision(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "")
	hidden := createAs(t, notebook, Owner(), Content{Title: "Secret"}, true)
	for _, test := range []struct {
		name   string
		viewer Viewer
		note   Note
		want   error
	}{
		{"reading", Agent("robot", ReadAccess), note, ErrForbidden},
		{"appending", Agent("robot", AppendAccess), note, ErrForbidden},
		{"writing", Agent("robot", WriteAccess), note, ErrForbidden},
		{"writing, a hidden note", Agent("robot", WriteAccess), hidden, ErrForbidden},
		{"the owner, an old revision", Owner(), Note{Summary: note.Summary, RevisionID: hidden.RevisionID}, ErrConflict},
		{"the owner, a note in the trash", Owner(), deleteNote(t, notebook, createNote(t, notebook, "Old", "").ID), ErrInTrash},
	} {
		if _, err := saveAgain(t, notebook, test.viewer, test.note); !errors.Is(err, test.want) {
			t.Errorf("%s: got %v, want %v", test.name, err, test.want)
		}
	}
}

func TestIDsOfRevisionsFromOutside(t *testing.T) {
	notebook := newNotebook(t)
	first := createNote(t, notebook, "Tree", "one")
	note := edit(t, notebook, first.ID, Change{Body: pointer("two")})
	hidden := createAs(t, notebook, Owner(), Content{Title: "Secret"}, true)
	trashed := deleteNote(t, notebook, createNote(t, notebook, "Old", "").ID)
	good := rand.Text()
	for name, id := range map[string]string{"empty": "", "lowercase": strings.ToLower(good), "short": good[1:], "long": good + "A", "a space": good + "\n",
		"another sign": good[1:] + "1", "a note": first.ID, "its own": note.RevisionID, "an earlier one": first.RevisionID, "a hidden note": hidden.RevisionID,
		"a note in the trash": trashed.RevisionID, "the hiding of a conflict note": hidingPrefix + good[len(hidingPrefix):]} {
		_, err := notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, Change{Body: pointer("three"), RevisionID: &id})
		requireError(t, name, err, ErrBadID)
	}
	if after, err := notebook.Get(t.Context(), Owner(), note.ID); must(t, after, err).RevisionID != note.RevisionID {
		t.Errorf("the note is now %+v", after)
	}
	requireHealthy(t, notebook)
}

func TestAnEditThatArrivesTwice(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "one")
	change := newRevision(Change{Title: pointer(" Oak "), Hidden: pointer(true)})
	for range 2 {
		saved, err := notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, change)
		if must(t, saved, err); saved.RevisionID != *change.RevisionID || saved.Title != "Oak" || !saved.Hidden {
			t.Errorf("got %+v", saved)
		}
	}
	later := edit(t, notebook, note.ID, Change{Body: pointer("two")})
	_, err := notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, change)
	requireError(t, "the same edit after another one", err, ErrConflict)
	if history, err := notebook.Revisions(t.Context(), Owner(), note.ID, WholeList); must(t, history, err).Total != 3 || history.Revisions[0].ID != later.RevisionID {
		t.Errorf("the history is %+v", history)
	}
	requireHealthy(t, notebook)
}

// The old title was added to the other titles, so the second request asks for something else. The refusal names what the first has made.
func TestAnEditThatArrivesManyTimesAtOnce(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Tree", "one")
	change := newRevision(Change{Title: pointer(" Oak "), Aliases: &[]string{"Quercus"}})
	errs := make([]error, 8)
	var group sync.WaitGroup
	for position := range errs {
		group.Go(func() { _, errs[position] = notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, change) })
	}
	group.Wait()
	saved := 0
	for _, err := range errs {
		var conflict *ConflictError
		switch {
		case err == nil:
			saved++
		case !errors.As(err, &conflict) || conflict.Current.RevisionID != *change.RevisionID:
			t.Errorf("got %v", err)
		}
	}
	if saved != 1 {
		t.Errorf("it was saved %d times", saved)
	}
	requireHealthy(t, notebook)

	// Afterwards the note is gone, and nothing brings it back.
	trashed := deleteNote(t, notebook, note.ID)
	if err := notebook.Purge(t.Context(), Owner(), note.ID, trashed.RevisionID); err != nil {
		t.Fatal(err)
	}
	_, err := notebook.Edit(t.Context(), Owner(), note.ID, note.RevisionID, change)
	requireError(t, "a late edit of a purged note", err, ErrNotFound)
}

const pageMadeID = "01a2b0dd-8990-705f-a009-c99be7d7950f"

func TestCaptureWithAnID(t *testing.T) {
	notebook := newNotebook(t)
	capture := func(text string) (Note, bool, error) {
		return notebook.CaptureAs(t.Context(), Owner(), pageMadeID, text, text)
	}
	other := must(t, noteOf(notebook.Capture(t.Context(), Owner(), "wood", "Buy wood")), nil) // It has the first title.
	first, isNew, err := capture("wood")
	if must(t, first, err); !isNew || first.ID != pageMadeID || first.Hidden || first.Body != "wood" || first.Title == other.Title {
		t.Errorf("got %+v, new: %v", first, isNew)
	}
	requireSame := func(action string, now Note) {
		t.Helper()
		again, isNew, err := capture("wood")
		if must(t, again, err); isNew || again.RevisionID != now.RevisionID {
			t.Errorf("%s: got %+v, new: %v", action, again, isNew)
		}
	}
	requireSame("at once", first)
	_, _, err = capture("other wood")
	requireError(t, "another text", err, ErrBadID)
	requireSame("sorted and hidden", edit(t, notebook, pageMadeID, Change{Title: pointer("Wood"), Kind: pointer(KindEntity), Properties: &aTopic, Body: pointer("changed"), Hidden: pointer(true)}))
	trashed := deleteNote(t, notebook, pageMadeID)
	requireSame("in the trash", trashed)
	requireHealthy(t, notebook)

	// Nothing of a purged note is left that could tell its id.
	if err := notebook.Purge(t.Context(), Owner(), pageMadeID, trashed.RevisionID); err != nil {
		t.Fatal(err)
	}
	if made, isNew, err := capture("wood"); must(t, made, err).ID != pageMadeID || !isNew {
		t.Errorf("after the purge: got %+v, new: %v", made, isNew)
	}
}

func TestIDsOfNotesFromOutside(t *testing.T) {
	notebook := newNotebook(t)
	hidden := createAs(t, notebook, Owner(), Content{Title: "Secret", Body: "x"}, true)
	idea := createAs(t, notebook, Owner(), Content{Title: "Idea", Kind: KindNote, Properties: propertiesOf(t, `{"type":"idea"}`), Body: "x"}, false)
	for name, id := range map[string]string{"empty": "", "capitals": strings.ToUpper(pageMadeID), "version 4": "0f8fad5b-d9cb-469f-a165-70867728950e",
		"another variant": "01a2b0dd-8990-705f-c009-c99be7d7950f", "more": pageMadeID + "\n", "a hidden note": hidden.ID, "a note of another kind": idea.ID} {
		_, _, err := notebook.CaptureAs(t.Context(), Owner(), id, "x", "x")
		requireError(t, name, err, ErrBadID)
	}
	if after, err := notebook.Get(t.Context(), Owner(), hidden.ID); !must(t, after, err).state().equal(hidden.state()) {
		t.Errorf("the hidden note is now %+v", after)
	}
	for _, access := range []Access{ReadAccess, AppendAccess, WriteAccess} {
		for _, id := range []string{hidden.ID, pageMadeID, "x"} {
			_, _, err := notebook.CaptureAs(t.Context(), Agent("robot", access), id, "x", "x")
			requireError(t, fmt.Sprint(access, " ", id), err, ErrForbidden)
		}
	}
	// The time in an id is not believed: the note has the date of the server.
	future := "ffffffff-ffff-7fff-bfff-ffffffffffff"
	if made, _, err := notebook.CaptureAs(t.Context(), Owner(), future, "x", "x"); must(t, made, err).Created.After(time.Now()) {
		t.Errorf("it was created on %v", made.Created)
	}
	requireHealthy(t, notebook)

	// A note without a history is in a damaged database only. It still must not be replaced.
	dropReferences(t, notebook)
	executeSQL(t, notebook, `DELETE FROM revisions WHERE note_id = ?`, hidden.ID)
	_, _, err := notebook.CaptureAs(t.Context(), Owner(), hidden.ID, "x", "x")
	requireError(t, "a hidden note without a history", err, ErrBadID)
	if after, err := notebook.Get(t.Context(), Owner(), hidden.ID); !must(t, after, err).state().equal(hidden.state()) {
		t.Errorf("the damaged note is now %+v", after)
	}
}

func TestCapturesWithOneIDAtTheSameTime(t *testing.T) {
	notebook := newNotebook(t)
	made := make([]bool, 8)
	errs := make([]error, 8)
	var group sync.WaitGroup
	for position := range made {
		group.Go(func() {
			_, made[position], errs[position] = notebook.CaptureAs(t.Context(), Owner(), pageMadeID, "wood", "wood")
		})
	}
	group.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Error(err)
	}
	count := 0
	for _, isNew := range made {
		if isNew {
			count++
		}
	}
	if revisions := countIn(t, notebook, "revisions WHERE note_id = ?", pageMadeID); count != 1 || revisions != 1 {
		t.Errorf("%d requests made a note, and there are %d revisions", count, revisions)
	}
}
