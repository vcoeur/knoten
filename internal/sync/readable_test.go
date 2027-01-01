package sync

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"testing"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func (s *site) isKnown(position notes.Position) bool {
	s.Helper()
	return position == (notes.Position{}) ||
		len(textsIn(s.T, s.database, `SELECT mark FROM changes WHERE number = ? AND mark = ?`, position.Number, position.Mark)) > 0
}

// requireReadableCounted compares the count of a device with what agents can really read on the server. A note must count if it is hidden
// on the device and visible on the server, in a version that the device has or was told of. The other counts must be those of a round.
func (s *site) requireReadableCounted(d *device) (count int) {
	s.Helper()
	status := check(d.Status(s.Context()))(s.T)
	unsent := 0
	for _, hiding := range []bool{true, false} {
		for _, note := range check(d.book.Unsent(s.Context(), notes.Owner(), hiding, 0, notes.MaxPageSize))(s.T) {
			if note.RevisionID != "KNOTENSCHEMAFIRSTREVISION2" { // The schema that nobody has changed.
				unsent++
			}
		}
	}
	wanted := check(d.book.Wanted(s.Context(), notes.Owner(), 0, notes.MaxPageSize))(s.T)
	files := check(d.book.WantedFiles(s.Context(), notes.Owner(), "", notes.MaxPageSize))(s.T)
	if status.NotesToSend != unsent || status.NotesToReceive != len(wanted) || status.FilesToReceive != len(files) {
		s.Errorf("%s has %d notes to send, %d to receive and %d files, and the status is %+v", d.name, unsent, len(wanted), len(files), status)
	}
	state := check(d.book.SyncState(s.Context(), notes.Owner()))(s.T)
	if !s.isKnown(state.Proof) || !s.isKnown(state.Read) { // The server was restored, and the device has not heard of that.
		return status.NotesToHide
	}
	readable := []string{}
	for _, id := range textsIn(s.T, d.database, `SELECT id FROM notes WHERE hidden = 1`) {
		for _, revision := range textsIn(s.T, s.database, `SELECT revision_id FROM notes WHERE id = ? AND hidden = 0`, id) {
			if len(textsIn(s.T, d.database, `SELECT id FROM revisions WHERE id = ? UNION ALL SELECT note_id FROM sync_wanted WHERE note_id = ?`, revision, id)) > 0 {
				readable = append(readable, id)
			}
		}
	}
	if status.NotesToHide < len(readable) {
		s.Errorf("agents can read %v on the server, which %s hides, and the status is %+v", readable, d.name, status)
	}
	return status.NotesToHide
}

func showIn(t *testing.T, book *notes.Notebook, id string) {
	t.Helper()
	hidden := false
	changeIn(t, book, id, notes.Change{Hidden: &hidden})
}

// breakFrom cuts the line from the first request on for which isBroken is true: before the server gets it, or after its answer.
func (l *line) breakFrom(isAnswered bool, isBroken func(number int, path string) bool) {
	isCut := false
	cut := func(number int, request *http.Request) bool {
		isCut = isBroken(number, request.URL.Path) || isCut
		return isCut
	}
	if !isAnswered {
		l.set(func(number int, request *http.Request) (*http.Response, error) {
			if cut(number, request) {
				return nil, errCut
			}
			return nil, nil
		}, nil)
		return
	}
	l.set(nil, func(number int, request *http.Request, answer *http.Response) (*http.Response, error) {
		if cut(number, request) {
			answer.Body.Close()
			return nil, errCut
		}
		return answer, nil
	})
}

// damageNotes makes the device refuse each note that comes from the server.
func (l *line) damageNotes() {
	l.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
		if request.URL.Path != "/api/v2/sync/read" {
			return answer, nil
		}
		return replace(answer, func(parts *exchange.SyncResults[exchange.SyncPart]) {
			for position := range parts.Data {
				for number := range parts.Data[position].Revisions {
					parts.Data[position].Revisions[number].Body += " And more."
				}
			}
		}), nil
	})
}

// A note that is hidden here and that agents can still read on the server counts, whatever keeps the hiding from arriving there. After a
// sync that works, nothing counts.
func TestNotesThatAgentsCanStillRead(t *testing.T) {
	type pair struct {
		*site
		a    *device
		tree string // A note that agents can read on both sides.
	}
	breakAt := func(p pair, path string, isAnswered bool) {
		p.Helper()
		p.a.line.breakFrom(isAnswered, func(_ int, asked string) bool { return asked == path })
		if _, err := p.a.Sync(t.Context()); !errors.Is(err, ErrUnreachable) {
			p.Errorf("the sync ended with %v", err)
		}
	}
	for _, one := range []struct {
		name string
		do   func(p pair)
		want int
	}{
		{"nothing is hidden", func(p pair) { writeIn(p.T, p.a.book, p.tree, "An elm.") }, 0},
		{"hidden", func(p pair) { hideIn(p.T, p.a.book, p.tree) }, 1},
		{"hidden and in the trash", func(p pair) {
			hideIn(p.T, p.a.book, p.tree)
			trashIn(p.T, p.a.book, p.tree)
		}, 1},
		{"changed on the server, and the line breaks after the list", func(p pair) {
			writeIn(p.T, p.notes, p.tree, "An elm.")
			hideIn(p.T, p.a.book, p.tree)
			breakAt(p, "/api/v2/sync/read", false)
		}, 1},
		{"changed on the server, and hidden after the list came", func(p pair) {
			writeIn(p.T, p.notes, p.tree, "An elm.")
			breakAt(p, "/api/v2/sync/read", false)
			hideIn(p.T, p.a.book, p.tree)
		}, 1},
		{"changed on the server, and this device refuses that", func(p pair) {
			writeIn(p.T, p.notes, p.tree, "An elm.")
			hideIn(p.T, p.a.book, p.tree)
			p.a.line.damageNotes()
			if result, err := p.a.Sync(t.Context()); err != nil || result.NeedOwner != 1 {
				p.Errorf("the sync did %+v, %v", result, err)
			}
			if status := check(p.a.Status(t.Context()))(p.T); len(status.Problems) != 1 || status.Problems[0].ToServer {
				p.Errorf("the status is %+v", status)
			}
		}, 1},
		{"hidden on both sides, and changed here", func(p pair) {
			hideIn(p.T, p.a.book, p.tree)
			p.a.sync()
			writeIn(p.T, p.a.book, p.tree, "An elm.")
		}, 0},
		{"hidden on both sides, and what changed on the server is not here", func(p pair) {
			hideIn(p.T, p.a.book, p.tree)
			p.a.sync()
			showIn(p.T, p.notes, p.tree)
			breakAt(p, "/api/v2/sync/read", false)
		}, 1},
		{"shown to agents, sent without an answer, and hidden again", func(p pair) {
			hideIn(p.T, p.a.book, p.tree)
			p.a.sync()
			showIn(p.T, p.a.book, p.tree)
			breakAt(p, "/api/v2/sync/push", true)
			hideIn(p.T, p.a.book, p.tree)
		}, 1},
		{"never sent", func(p pair) {
			check(p.a.book.Create(t.Context(), notes.Owner(), notes.Content{Title: "Diary"}, true))(p.T)
		}, 1},
		{"never sent, and purged", func(p pair) {
			diary := check(p.a.book.Create(t.Context(), notes.Owner(), notes.Content{Title: "Diary"}, true))(p.T)
			trashed := check(p.a.book.Delete(t.Context(), notes.Owner(), diary.ID, diary.RevisionID))(p.T)
			if err := p.a.book.Purge(t.Context(), notes.Owner(), diary.ID, trashed.RevisionID); err != nil {
				p.Error(err)
			}
		}, 0},
		{"hidden and sent, before the server was restored", func(p pair) {
			backup := p.backUp()
			hideIn(p.T, p.a.book, p.tree)
			p.a.sync()
			p.restore(backup)
			p.a.line.inner.(*http.Transport).CloseIdleConnections()
			result := check(p.a.Round(t.Context()))(p.T)
			if !result.ComparedAll {
				p.Errorf("the round did %+v", result)
			}
		}, 1},
		{"hidden and sent, before a new pairing", func(p pair) {
			hideIn(p.T, p.a.book, p.tree)
			p.a.sync()
			check(p.a.Disconnect())(p.T)
			check(p.a.Connect(t.Context(), p.pairingCode(), "laptop again"))(p.T)
		}, 1},
	} {
		t.Run(one.name, func(t *testing.T) {
			s := newSite(t)
			p := pair{site: s, a: s.device("laptop")}
			p.tree = createIn(t, p.a.book, "Tree", "An oak.").ID
			p.a.sync()
			one.do(p)
			if count := s.requireReadableCounted(p.a); count != one.want {
				t.Errorf("%d notes count, want %d", count, one.want)
			}
			p.a.line.calm()
			p.a.goForward(refusalLasts)
			p.a.sync()
			if count := s.requireReadableCounted(p.a); count != 0 {
				t.Errorf("after a sync that works, %d notes count", count)
			}
		})
	}
}

// Two devices and the server change a few notes at random, mostly hiding and showing them, while syncs break, notes are refused and the
// server is restored. The count is compared with the server after each step and before each request.
func TestReadableNotesAreAlwaysCounted(t *testing.T) {
	worlds := 4
	if isFullGate() {
		worlds = 60
	}
	first := syncSeed(t)
	t.Logf("seed %d", first)
	did := map[string]int{}
	for number := range worlds {
		seed := first + uint64(number)
		t.Run(fmt.Sprint(seed), func(t *testing.T) { countAtRandom(t, rand.New(rand.NewPCG(seed, 1)), did) })
	}
	t.Logf("%v", did)
}

func countAtRandom(t *testing.T, random *rand.Rand, did map[string]int) {
	s := newSite(t)
	devices := []*device{s.device("laptop"), s.device("phone")}
	places := []place{{"the laptop", devices[0].database, devices[0].book}, {"the phone", devices[1].database, devices[1].book}, {"the server", s.database, s.notes}}
	requireCounted := func() {
		t.Helper()
		for _, d := range devices {
			if s.requireReadableCounted(d) > 0 {
				did["counts above 0"]++
			}
		}
	}
	backup, pairings := "", 0
	syncOne := func(d *device, kind int) {
		t.Helper()
		breakAt, isAnswered := 1+random.IntN(8), random.IntN(2) == 0
		switch kind {
		case 0:
			did["syncs that break"]++
			d.line.breakFrom(isAnswered, func(number int, _ string) bool {
				requireCounted()
				return number >= breakAt
			})
		case 1:
			did["syncs with damaged notes"]++
			d.line.damageNotes()
		default:
			d.line.breakFrom(false, func(int, string) bool {
				requireCounted()
				return false
			})
			d.goForward(refusalLasts)
		}
		result, err := d.Sync(t.Context())
		d.line.calm()
		if errors.Is(err, ErrDeviceRemoved) { // The restored server is older than the pairing.
			pairings++
			check(d.Disconnect())(t)
			check(d.Connect(t.Context(), s.pairingCode(), fmt.Sprint("device ", pairings)))(t)
			return
		}
		if err == nil && !result.Again && len(result.Waiting) == 0 {
			did["syncs that work"]++
			if count := s.requireReadableCounted(d); count != 0 {
				t.Errorf("after a sync that works, %d notes of %s count", count, d.name)
			}
		}
	}
	for step := range 60 {
		where := places[random.IntN(len(places))]
		book := where.book
		ids := textsIn(t, where.database, `SELECT id FROM notes WHERE id <> ? ORDER BY number`, notes.SchemaID)
		if len(ids) < 3 {
			createIn(t, book, fmt.Sprint("Note ", step), "A line.\n")
			continue
		}
		note := check(book.Get(t.Context(), notes.Owner(), ids[random.IntN(len(ids))]))(t)
		switch draw := random.IntN(20); {
		case draw < 6 && !note.InTrash():
			hidden := !note.Hidden
			changeIn(t, book, note.ID, notes.Change{Hidden: &hidden})
		case draw < 8 && !note.InTrash():
			writeIn(t, book, note.ID, fmt.Sprintf("Line %d.\n", step)) // Two of these contradict each other.
		case draw == 8 && !note.InTrash():
			trashIn(t, book, note.ID)
		case draw == 9 && note.InTrash():
			if err := book.Purge(t.Context(), notes.Owner(), note.ID, note.RevisionID); err != nil {
				t.Error(err)
			}
		case draw == 10:
			check(book.Create(t.Context(), notes.Owner(), notes.Content{Title: fmt.Sprint("Diary ", step)}, true))(t)
		case draw == 11 && backup == "":
			backup = s.backUp()
		case draw == 12 && backup != "":
			did["restores"]++
			s.restore(backup)
			backup, places[2] = "", place{"the server", s.database, s.notes}
			for _, d := range devices {
				d.line.inner.(*http.Transport).CloseIdleConnections()
			}
		default:
			syncOne(devices[random.IntN(2)], random.IntN(4))
		}
		requireCounted()
		if t.Failed() {
			t.Fatalf("at step %d", step)
		}
	}
	for range 3 {
		for _, d := range devices {
			syncOne(d, 2)
		}
	}
	for _, d := range devices {
		if count := s.requireReadableCounted(d); count != 0 {
			t.Errorf("at the end, %d notes of %s count", count, d.name)
		}
	}
}
