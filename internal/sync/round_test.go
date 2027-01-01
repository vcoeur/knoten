package sync

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

const (
	pushPath    = "POST /api/v2/sync/push"
	readPath    = "POST /api/v2/sync/read"
	changesPath = "GET /api/v2/sync/changes"
	filePath    = "POST /api/v2/sync/files"
	missingPath = "POST /api/v2/sync/files/missing"
)

// requireQuiet requires that another round of a device sends and receives nothing.
func (d *device) requireQuiet() {
	d.Helper()
	d.line.calm()
	result, err := d.Round(d.Context())
	if err != nil {
		d.Errorf("a round of %s with nothing to do: %v", d.name, err)
	}
	if result.NotesSent+result.NotesReceived+result.FilesSent+result.FilesReceived > 0 || result.Again || result.RetryAfter > 0 || len(result.Waiting) > 0 {
		d.Errorf("a round of %s with nothing to do did %+v", d.name, result)
	}
	if asked := d.line.all(); d.line.count(pushPath)+d.line.count(readPath)+d.line.count(filePath) > 0 || len(asked) > 4 {
		d.Errorf("a round of %s with nothing to do asked %v", d.name, asked)
	}
}

func TestDevicesExchangeNotes(t *testing.T) {
	s := newSite(t)
	a, b, c := s.device("laptop"), s.device("phone"), s.device("tablet")
	tree := createIn(t, a.book, "Tree", "An oak.\n\nIt is old.\n")
	leaf := createIn(t, a.book, "Leaf", "Green.")
	bark := createIn(t, a.book, "Bark", "Brown.")
	if result := a.sync(); result.NotesSent != 3 || result.NotesReceived != 0 {
		t.Errorf("the first sync did %+v", result)
	}
	if result := b.sync(); result.NotesReceived != 3 || result.NotesSent != 0 {
		t.Errorf("the phone got %+v", result)
	}
	c.sync()
	s.requireSame(a, b, c)

	// Two devices change different parts of one note, so the second one merges.
	writeIn(t, a.book, tree.ID, "An oak.\n\nIt is very old.\n")
	title := "Oak tree"
	changeIn(t, b.book, tree.ID, notes.Change{Title: &title})
	a.sync()
	if result := b.sync(); result.NotesReceived != 1 || result.NotesSent != 1 {
		t.Errorf("the merge did %+v", result)
	}
	a.sync()
	c.sync()
	s.requireSame(a, b, c)
	if merged := check(c.book.Get(t.Context(), notes.Owner(), tree.ID))(t); merged.Title != "Oak tree" || !strings.Contains(merged.Body, "very old") {
		t.Errorf("the merged note is %+v", merged)
	}

	// Both change the same line: the version of the server stays, and the other one becomes a note of its own.
	writeIn(t, a.book, leaf.ID, "Yellow.")
	writeIn(t, b.book, leaf.ID, "Red.")
	a.sync()
	b.sync()
	a.sync()
	c.sync()
	s.requireSame(a, b, c)
	all := check(c.book.List(t.Context(), notes.Owner(), notes.Filter{}, notes.Page{}))(t)
	conflicts := 0
	for _, note := range all.Notes {
		if strings.Contains(note.Title, "conflict") && strings.Contains(note.Title, "phone") {
			conflicts++
		}
	}
	if kept := check(c.book.Get(t.Context(), notes.Owner(), leaf.ID))(t); conflicts != 1 || kept.Body != "Yellow." {
		t.Errorf("%d conflict notes in %+v, and the note has %q", conflicts, all.Notes, kept.Body)
	}

	// The trash and a hidden note travel as well, and so does a note that is made hidden from the start.
	trashIn(t, b.book, bark.ID)
	hideIn(t, c.book, tree.ID)
	secret := check(a.book.Create(t.Context(), notes.Owner(), notes.Content{Title: "Diary", Body: "Nobody else reads this."}, true))(t)
	for range 2 {
		for _, d := range []*device{a, b, c} {
			d.sync()
		}
	}
	s.requireSame(a, b, c)
	for _, book := range []*notes.Notebook{s.notes, a.book, b.book, c.book} {
		trashed := check(book.Get(t.Context(), notes.Owner(), bark.ID))(t)
		hidden := check(book.Get(t.Context(), notes.Owner(), tree.ID))(t)
		diary := check(book.Get(t.Context(), notes.Owner(), secret.ID))(t)
		if !trashed.InTrash() || !hidden.Hidden || !diary.Hidden {
			t.Errorf("trashed %v, hidden %v and %v", trashed.InTrash(), hidden.Hidden, diary.Hidden)
		}
	}
	for _, d := range []*device{a, b, c} {
		d.requireQuiet()
	}
}

// Agents can read a note on the server until its hiding arrives there, so that goes before everything else, and alone.
func TestWhatHidesANoteGoesFirst(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.sync()
	createIn(t, b.book, "Leaf", "Green.")
	b.sync()

	hideIn(t, a.book, tree.ID)
	createIn(t, a.book, "Bark", "Brown.")
	createIn(t, a.book, "Root", "Deep.")
	a.line.set(func(number int, request *http.Request) (*http.Response, error) {
		if number == 3 { // After the first push, and before anything is read.
			if hidden := check(s.notes.Get(t.Context(), notes.Owner(), tree.ID))(t); !hidden.Hidden {
				t.Errorf("the note is not hidden on the server after %v", a.line.all())
			}
			if list := check(s.notes.List(t.Context(), notes.Owner(), notes.Filter{}, notes.Page{}))(t); list.Total != 2 {
				t.Errorf("the server has %d notes", list.Total)
			}
		}
		return nil, nil
	}, nil)
	result := check(a.Round(t.Context()))(t)
	asked := a.line.all()
	if want := []string{"GET /api/v1/sync", pushPath, changesPath, readPath, pushPath}; !slices.Equal(asked, want) {
		t.Errorf("the round asked %v", asked)
	}
	if result.NotesSent != 3 || result.NotesReceived != 1 {
		t.Errorf("the round did %+v", result)
	}
	b.sync()
	s.requireSame(a, b)
}

func TestALongHistoryGoesInParts(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	a.partSize = 4000
	long := createIn(t, a.book, "Long", "0")
	for step := range 40 {
		writeIn(t, a.book, long.ID, fmt.Sprintf("%d %s", step, strings.Repeat("line of text\n", 40)))
	}
	short := createIn(t, a.book, "Short", "One line.")
	other := createIn(t, a.book, "Other", "Another line.")
	result := a.sync()
	pushes := a.line.count(pushPath)
	if pushes < 6 || result.NotesSent != 3 {
		t.Errorf("%d pushes brought %+v", pushes, result)
	}
	b.sync()
	s.requireSame(a, b)
	if revisions := check(b.book.Revisions(t.Context(), notes.Owner(), long.ID, notes.Page{Limit: 100}))(t); revisions.Total != 41 {
		t.Errorf("the phone has %d revisions", revisions.Total)
	}

	// More than the server puts in one answer: the phone asks again for the rest of the note, and for the notes that did not fit.
	large := strings.Repeat("Some words that fill a megabyte and more. ", 30_000)
	for step := range 4 {
		writeIn(t, a.book, long.ID, fmt.Sprintf("%d %s", step, large))
	}
	writeIn(t, a.book, short.ID, "Two lines.")
	writeIn(t, a.book, other.ID, "Three lines.")
	a.partSize = usualPartSize
	a.line.calm()
	a.sync()
	if pushes := a.line.count(pushPath); pushes < 2 {
		t.Errorf("%d pushes for 5 MB", pushes)
	}
	b.line.calm()
	if result := b.sync(); result.NotesReceived != 3 {
		t.Errorf("the phone got %+v", result)
	}
	if reads := b.line.count(readPath); reads < 2 {
		t.Errorf("%d reads for 5 MB", reads)
	}
	s.requireSame(a, b)
	a.requireQuiet()
	b.requireQuiet()
}

// One revision can be larger than a part. Then it goes alone, in both directions.
func TestANoteOfMoreThanFourMegabytes(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	// Few words, because a note has a limit for them too.
	body := strings.Repeat("\"Quotedwordswithoutanyspacebetweenthem\",\tthenatabandanumlautäinawordthatislongaswellandgoesonforawhile.\n", 42_000)
	if len(body) <= usualPartSize {
		t.Fatalf("the body has %d bytes", len(body))
	}
	createIn(t, a.book, "Before", "Small.")
	large := createIn(t, a.book, "Large", body)
	createIn(t, a.book, "After", "Small too.")
	if result := a.sync(); result.NotesSent != 3 {
		t.Errorf("the laptop sent %+v", result)
	}
	if pushes := a.line.count(pushPath); pushes != 3 {
		t.Errorf("%d pushes", pushes)
	}
	if result := b.sync(); result.NotesReceived != 3 {
		t.Errorf("the phone got %+v", result)
	}
	if got := check(b.book.Get(t.Context(), notes.Owner(), large.ID))(t); got.Body != body {
		t.Errorf("the phone has a body of %d bytes", len(got.Body))
	}
	s.requireSame(a, b)
}

// A note that changes on the server after the pull is refused as outdated. The device pulls it again in the same round.
func TestANoteThatChangesOnTheServerMeanwhile(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	tree := createIn(t, a.book, "Tree", "An oak.\n\nIt is old.\n")
	a.sync()
	b.sync()

	changes := 0
	changeBeforeEachPush := func(most int) {
		changes = 0
		a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
			if request.URL.Path == "/api/v2/sync/push" && changes < most {
				changes++
				writeIn(t, b.book, tree.ID, fmt.Sprintf("An oak.\n\nIt is old.\n\nSeen %d times.\n", changes))
				b.sync()
			}
			return nil, nil
		}, nil)
	}
	title := "Oak"
	changeIn(t, a.book, tree.ID, notes.Change{Title: &title})
	changeBeforeEachPush(2)
	result := check(a.Round(t.Context()))(t)
	if result.NotesSent != 1 || result.NotesReceived != 2 || result.Again || len(result.Waiting) > 0 || a.line.count(pushPath) != 3 {
		t.Errorf("the round did %+v with %v", result, a.line.all())
	}
	b.sync()
	s.requireSame(a, b)

	// After three refusals in one round, the note waits for the next one.
	title = "Old oak"
	changeIn(t, a.book, tree.ID, notes.Change{Title: &title})
	changeBeforeEachPush(100)
	result = check(a.Round(t.Context()))(t)
	if !result.Again || len(result.Waiting) != 1 || result.Waiting[0].NoteID != tree.ID || result.Waiting[0].Kind != "outdated" || !result.Waiting[0].ToServer ||
		a.line.count(pushPath) != mostRefusals {
		t.Errorf("the round did %+v with %v", result, a.line.all())
	}
	a.line.calm()
	a.sync()
	b.sync()
	s.requireSame(a, b)
	if got := check(b.book.Get(t.Context(), notes.Owner(), tree.ID))(t); got.Title != "Old oak" || !strings.Contains(got.Body, "Seen 3 times") {
		t.Errorf("the note is %+v", got)
	}
}

// Only the proof that comes with a push tells the laptop that the server was restored. The laptop has read nothing new since the
// backup, so the server still knows the place from which it reads.
func TestTheProofComesWithAPush(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	leaf := createIn(t, a.book, "Leaf", "Green.")
	a.sync()
	b.sync()
	backup := s.backUp()
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.sync() // The server has the note, and the laptop a proof from after the backup.
	s.restore(backup)
	createIn(t, b.book, "Bark", "Brown.")
	createIn(t, b.book, "Root", "Deep.")
	b.sync()                   // The restored server has more changes now than the proof of the laptop counts.
	hideIn(t, a.book, leaf.ID) // The next round of the laptop starts with a push.
	result, err := a.Sync(t.Context())
	if err != nil || !result.ComparedAll || len(result.Waiting) != 0 {
		t.Errorf("the sync after the restore did %+v, %v", result, err)
	}
	if _, err := s.notes.Get(t.Context(), notes.Owner(), tree.ID); err != nil {
		t.Errorf("the note that the laptop sent before the restore is not on the server, and is not sent again: %v", err)
	}
	b.sync()
	s.requireSame(a, b)
}

// The server can be restored after the laptop has read its list of changes. The request for revisions carries the proof too, so the
// laptop does not take from an older server that a note is gone.
func TestTheProofComesWithARequestForRevisions(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	createIn(t, a.book, "Leaf", "Green.")
	a.sync()
	b.sync()
	backup := s.backUp()
	bark := createIn(t, b.book, "Bark", "Brown.")
	b.sync()
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/read" { // The laptop asks for a note that the restored server never had.
			s.restore(backup)
			a.line.inner.(*http.Transport).CloseIdleConnections()
		}
		return nil, nil
	}, nil)
	result, err := a.Round(t.Context())
	if err != nil || !result.ComparedAll || !result.Again {
		t.Errorf("the round with a restore before the note is read did %+v, %v", result, err)
	}
	if asked := a.line.all(); asked[len(asked)-1] != readPath {
		t.Errorf("the round went on after the request that the restored server had to refuse: %v", asked)
	}
	a.line.calm()
	b.sync()
	a.sync()
	s.requireSame(a, b)
	if _, err := s.notes.Get(t.Context(), notes.Owner(), bark.ID); err != nil {
		t.Errorf("the server does not have the note of the phone again: %v", err)
	}
}

// The server says missing_parent if it lacks a revision that the device takes for confirmed. The device then compares everything, as
// after a restore.
func TestAMissingParentMakesTheDeviceCompareEverything(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.sync()
	writeIn(t, a.book, tree.ID, "A beech.")
	kind := "missing_parent"
	refused := exchange.SyncResults[exchange.SyncPushed]{Data: []exchange.SyncPushed{{ID: tree.ID, NoteFailure: exchange.NoteFailure{Error: &kind}}}}
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v2/sync/push" {
			return answerWith(request, http.StatusOK, inJSON(refused)), nil
		}
		return nil, nil
	}, nil)
	result, err := a.Round(t.Context())
	if err != nil || !result.ComparedAll || !result.Again || result.NotesSent != 0 || len(result.Waiting) != 0 {
		t.Errorf("the round with a missing parent did %+v, %v", result, err)
	}
	if status := check(a.Status(t.Context()))(t); status.HasSynced {
		t.Errorf("after everything was compared, the status is %+v", status)
	}
	a.line.calm()
	if result := a.sync(); result.NotesSent != 1 {
		t.Errorf("afterwards: %+v", result)
	}
	s.requireSame(a)
}

func TestTheStatusNeedsNoServer(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	alone := newDatabase(t, "alone")
	createIn(t, alone.book, "Tree", "An oak.")
	status := check(alone.Status(t.Context()))(t)
	if status.Connection != nil || status.HasSynced || status.NotesToSend != 2 || status.NotesToHide != 0 { // With the schema.
		t.Errorf("without a server: %+v", status)
	}

	tree := createIn(t, a.book, "Tree", "An oak. "+attachIn(t, a.book, "bark.txt", "Brown"))
	a.sync()
	createIn(t, b.book, "Leaf", "Green.")
	hideIn(t, a.book, tree.ID)
	check(a.book.Create(t.Context(), notes.Owner(), notes.Content{Title: "Diary"}, true))(t)
	createIn(t, a.book, "Root", "Deep.")
	s.stop() // Nothing below asks the server.
	status = check(a.Status(t.Context()))(t)
	if status.Connection == nil || status.Connection.Name != "laptop" || !status.HasSynced || status.NotesToSend != 3 || status.NotesToHide != 2 ||
		status.NotesToReceive != 0 || len(status.Problems) != 0 {
		t.Errorf("the laptop: %+v", status)
	}
	if asked := a.line.count("GET /api/v1/sync"); asked != 1 {
		t.Errorf("the laptop asked %v", a.line.all())
	}
	result, err := b.Round(t.Context())
	if !errors.Is(err, ErrUnreachable) || result.RetryAfter != firstPause {
		t.Errorf("a round without the server: %+v, %v", result, err)
	}
	requireNothingPrivate(t, err, b.token())
	if result, err = b.Round(t.Context()); !errors.Is(err, ErrUnreachable) || result.RetryAfter != 2*firstPause {
		t.Errorf("a second round without the server: %+v, %v", result, err)
	}
}
