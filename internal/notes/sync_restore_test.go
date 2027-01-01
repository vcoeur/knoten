package notes

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// restoreStart is how every world of TestRandomChangesAndRestores begins. It is made once and then copied, which is much faster.
type restoreStart struct {
	time time.Time
	// x and y are on all devices, and the server has changed x since. Only the server has long, which comes in several parts.
	x, y, long string
	backups    []string // Of the server, from another one and an empty one to how it is now.
	devices    []string
}

func newRestoreStart(t *testing.T) restoreStart {
	w, other := newSyncWorld(t, 2), newSyncWorld(t, 0)
	createNote(t, other.server.Notebook, "Elsewhere", "")
	backups := []string{other.backup(other.server), w.backup(w.server)}
	x := w.sharedNote(Content{Title: "X", Body: "a\n\nb\n\nc\n"})
	y := w.sharedNote(Content{Title: "Y", Body: "y\n"})
	w.settle()
	backups = append(backups, w.backup(w.server))
	long := createNote(t, w.server.Notebook, "Long", "")
	for number := range 4 {
		edit(t, w.server.Notebook, long.ID, Change{Body: pointer(fmt.Sprint("long", number, strings.Repeat(" x", 200)))})
	}
	edit(t, w.server.Notebook, x.ID, Change{Body: pointer("a server\n\nb\n\nc\n")})
	backups = append(backups, w.backup(w.server))
	return restoreStart{time: w.time.Add(time.Minute), x: x.ID, y: y.ID, long: long.ID, backups: backups,
		devices: []string{w.backup(w.devices[0]), w.backup(w.devices[1])}}
}

// restoreWorld is a small world in which the server is changed, purged and restored at chosen calls of two rounds of one device.
type restoreWorld struct {
	*syncWorld
	start   restoreStart
	backups []string
	purged  map[string]bool
	changes int
	actions map[int]func() // By the number of the call before which they happen.
	course  []string
	did     map[string]int
}

func newRestoreWorld(t *testing.T, start restoreStart, seed uint64) *restoreWorld {
	random := rand.New(rand.NewPCG(seed, 0))
	w := &restoreWorld{syncWorld: &syncWorld{t: t, random: random, time: start.time, partSize: int64(random.IntN(3) * 700)},
		start: start, purged: map[string]bool{}, actions: map[int]func(){}, did: map[string]int{}}
	w.backups = slices.Clone(start.backups)
	w.server = w.open("server", store.Open, w.copyOf(start.backups[len(start.backups)-1]))
	for number, path := range start.devices {
		w.devices = append(w.devices, w.open(fmt.Sprint("laptop ", number+1), store.Open, w.copyOf(path)))
	}
	return w
}

// The long random worlds rarely restore a server at the few calls where that matters, so they hardly notice when a proof is missing.
// Here the server is often restored from the wrong backup and then from the right one, or back to before a purge. In the end, all
// databases must be the same, everything that the device had must be on the server, and a note that it hid must be hidden there.
func TestRandomChangesAndRestores(t *testing.T) {
	worlds := 24
	if isFullGate() {
		worlds = 1000
	}
	first := syncSeed(t)
	t.Logf("seed %d", first)
	start := newRestoreStart(t)
	did := map[string]int{}
	var counting sync.Mutex
	t.Run("worlds", func(t *testing.T) {
		for number := range worlds {
			seed := first + uint64(number)
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				w := newRestoreWorld(t, start, seed)
				w.run()
				if t.Failed() {
					t.Log(strings.Join(w.course, "; "))
				}
				counting.Lock()
				defer counting.Unlock()
				for event, times := range w.did {
					did[event] += times
				}
				did["full comparisons"] += w.compared
			})
		}
	})
	t.Logf("%v", did)
	if t.Failed() || !isFullGate() {
		return
	}
	for _, event := range []string{"restores", "wrong restores", "purges", "purges taken back", "changes taken back", "schema changes", "full comparisons", "purged notes sent back"} {
		if did[event] == 0 {
			t.Errorf("it never came to this: %s", event)
		}
	}
}

func (w *restoreWorld) run() {
	device := w.devices[0]
	if w.random.IntN(2) == 0 {
		edit(w.t, device.Notebook, w.start.x, Change{Body: pointer("a\n\nb\n\nc device\n")})
	}
	if w.random.IntN(2) == 0 {
		edit(w.t, device.Notebook, w.start.y, Change{Hidden: pointer(true)})
	}
	if w.random.IntN(2) == 0 {
		createNote(w.t, device.Notebook, "Mine", "mine")
	}
	if w.random.IntN(2) == 0 {
		w.defineType(device, "device")
	}
	const calls = 40 // About as many as two rounds have.
	for range 2 + w.random.IntN(4) {
		call := 1 + min(w.random.IntN(calls), w.random.IntN(calls)) // Mostly in the first pull, which has the most to take over.
		w.before(call, func() { w.act(call) })
	}
	w.beforeCall(w.actions)
	w.syncAll(device, device)
	w.disturb = nil

	for _, id := range []string{w.start.x, w.start.y, w.start.long} {
		w.sendBackPurged(device, id)
	}
	isHiding := w.random.IntN(2) == 0 // Not always: sending X can lead to a full comparison, which repairs everything.
	if isHiding {
		w.takeOutOfTrash(device, w.start.x)
		edit(w.t, device.Notebook, w.start.x, Change{Hidden: pointer(true)})
	}
	want := historyWords(w.t, device)
	w.settle()
	if isHiding && !getNote(w.t, w.server, w.start.x).Hidden {
		w.t.Error("agents on the server see X")
	}
	got := historyWords(w.t, w.server)
	for word := range want {
		if !got[word] {
			w.t.Errorf("%q is lost", word)
		}
	}
}

// before adds something to what happens before a call.
func (w *restoreWorld) before(call int, action func()) {
	earlier := w.actions[call]
	w.actions[call] = func() {
		if earlier != nil {
			earlier()
		}
		action()
	}
}

func (w *restoreWorld) note(call int, event string, details ...any) {
	w.did[event]++
	w.course = append(w.course, fmt.Sprint("before call ", call, ": ", event, " ", fmt.Sprint(details...)))
}

func (w *restoreWorld) act(call int) {
	switch w.random.IntN(10) {
	case 0, 1:
		right, wrong := w.backup(w.server), w.random.IntN(len(w.backups))
		w.note(call, "wrong restores", wrong)
		w.replace(w.server, w.copyOf(w.backups[wrong]))
		w.restoreLater(call+1+w.random.IntN(3), "restores", right)
	case 2, 3, 4:
		// Mostly a new one, because after an old one little is left to go wrong.
		chosen := max(w.random.IntN(len(w.backups)), w.random.IntN(len(w.backups)))
		w.note(call, "restores", chosen)
		w.replace(w.server, w.copyOf(w.backups[chosen]))
	case 5:
		w.note(call, "backups")
		w.backups = append(w.backups, w.backup(w.server))
	case 6, 7:
		w.deleteAndPurge(call)
	default:
		w.change(call)
	}
}

func (w *restoreWorld) restoreLater(call int, event, backup string) {
	w.before(call, func() {
		w.note(call, event)
		w.replace(w.server, w.copyOf(backup))
	})
}

// change often happens just after a backup. If the owner goes back to that soon, the device can have a revision that the server lost.
func (w *restoreWorld) change(call int) {
	if w.random.IntN(2) == 0 {
		backup := w.backup(w.server)
		w.backups = append(w.backups, backup)
		if w.random.IntN(2) == 0 {
			w.restoreLater(call+1+w.random.IntN(6), "changes taken back", backup)
		}
	}
	if w.random.IntN(4) == 0 {
		w.changes++
		w.defineType(w.server, fmt.Sprint("server ", w.changes))
		w.note(call, "schema changes")
		return
	}
	id := []string{w.start.x, w.start.long}[w.random.IntN(2)]
	if !has(w.t, w.server, id) {
		w.createOther(call)
		return
	}
	w.changes++
	w.takeOutOfTrash(w.server, id)
	edit(w.t, w.server.Notebook, id, Change{Body: pointer(fmt.Sprintf("change%d %s", w.changes, getNote(w.t, w.server, id).Body))})
	w.note(call, "changes", id)
}

func (w *restoreWorld) defineType(place *syncPlace, name string) {
	schema, revisionID, err := place.Schema(w.t.Context(), Owner())
	must(w.t, 0, err)
	schema.Types[name] = TypeRule{Kind: KindNote}
	_, err = place.SaveSchema(w.t.Context(), Owner(), revisionID, schema)
	must(w.t, 0, err)
}

func (w *restoreWorld) createOther(call int) {
	w.changes++
	createNote(w.t, w.server.Notebook, fmt.Sprint("New ", w.changes), "")
	w.note(call, "new notes")
}

// deleteAndPurge often lets the device read past the deletion before the purge. Otherwise it would hear of the note again after a restore.
func (w *restoreWorld) deleteAndPurge(call int) {
	id := []string{w.start.x, w.start.y, w.start.long}[w.random.IntN(3)]
	if !has(w.t, w.server, id) {
		return
	}
	if !getNote(w.t, w.server, id).InTrash() {
		deleteNote(w.t, w.server.Notebook, id)
		w.note(call, "deletions", id)
	}
	if w.random.IntN(2) == 0 {
		w.createOther(call)
	}
	if later := call + w.random.IntN(6); later > call {
		w.before(later, func() { w.purge(later, id) })
	} else {
		w.purge(call, id)
	}
}

// purge removes a note from the trash of the server. Often the owner takes that back soon, with a backup from just before.
func (w *restoreWorld) purge(call int, id string) {
	if !has(w.t, w.server, id) || !getNote(w.t, w.server, id).InTrash() { // Something else happened since it was deleted.
		return
	}
	backup := w.backup(w.server)
	must(w.t, 0, w.server.Purge(w.t.Context(), Owner(), id, getNote(w.t, w.server, id).RevisionID))
	w.purged[id] = true
	w.note(call, "purges", id)
	if w.random.IntN(2) == 0 {
		w.restoreLater(call+1+w.random.IntN(20), "purges taken back", backup)
	}
}

// sendBackPurged changes a note that was purged on the server and is still on the device. Purges do not reach the devices, so without
// a change the two would differ.
func (w *restoreWorld) sendBackPurged(device *syncPlace, id string) {
	if !w.purged[id] || has(w.t, w.server, id) || !has(w.t, device, id) {
		return
	}
	w.takeOutOfTrash(device, id)
	edit(w.t, device.Notebook, id, Change{Body: pointer(getNote(w.t, device, id).Body + "\nback\n")})
	w.did["purged notes sent back"]++
}

func (w *restoreWorld) takeOutOfTrash(place *syncPlace, id string) {
	if note := getNote(w.t, place, id); note.InTrash() {
		restored, err := place.Restore(w.t.Context(), Owner(), id, note.RevisionID, "")
		must(w.t, restored, err)
	}
}

func has(t *testing.T, place *syncPlace, id string) bool {
	return countIn(t, place.Notebook, `notes WHERE id = ?`, id) > 0
}

// historyWords returns the ids and all words of all revisions.
func historyWords(t *testing.T, place *syncPlace) map[string]bool {
	t.Helper()
	words := map[string]bool{}
	err := place.read(t.Context(), Owner(), func(s *session) error {
		texts, err := queryAll(s, scanText, `SELECT id || ' ' || body FROM revisions`)
		for _, word := range strings.Fields(strings.Join(texts, " ")) {
			words[word] = true
		}
		return err
	})
	return must(t, words, err)
}
