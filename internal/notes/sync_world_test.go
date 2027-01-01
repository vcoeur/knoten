package notes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// syncPlace is the server or a device.
type syncPlace struct {
	*Notebook
	name  string
	path  string
	ahead time.Duration // How far its clock is ahead.
}

// syncWorld is a server with devices, all in this process. A round of sync calls the functions of both sides directly.
type syncWorld struct {
	t       *testing.T
	random  *rand.Rand
	server  *syncPlace
	devices []*syncPlace
	time    time.Time
	// disturb is called around each call of a round. An error ends the round there. Nil means that nothing goes wrong.
	disturb  func(call func(context.Context) error) error
	partSize int64
	files    int

	received, sent, compared, separate int
}

var errStopped = errors.New("the program was stopped")

func newSyncWorld(t *testing.T, devices int) *syncWorld {
	w := &syncWorld{t: t, random: rand.New(rand.NewPCG(1, 1)), time: time.UnixMilli(1_800_000_000_000), partSize: 1 << 20}
	w.server = w.open("server", store.Create, w.newPath())
	for number := range devices {
		w.devices = append(w.devices, w.open(fmt.Sprint("laptop ", number+1), store.Create, w.newPath()))
	}
	return w
}

func (w *syncWorld) newPath() string {
	w.files++
	return filepath.Join(w.t.TempDir(), fmt.Sprintf("%d.db", w.files))
}

func (w *syncWorld) open(name string, open opener, path string) *syncPlace {
	w.t.Helper()
	place := &syncPlace{Notebook: openNotebook(w.t, path, store.Key{}, open), name: name, path: path}
	place.now = func() time.Time { return w.time.Add(place.ahead) }
	return place
}

func (w *syncWorld) places() []*syncPlace { return append([]*syncPlace{w.server}, w.devices...) }

// backup copies a database as it is now.
func (w *syncWorld) backup(place *syncPlace) (path string) {
	w.t.Helper()
	path = w.newPath()
	if err := place.store.Backup(w.t.Context(), path); err != nil {
		w.t.Fatal(err)
	}
	return path
}

// copyOf copies a backup, so that the backup itself stays for another time.
func (w *syncWorld) copyOf(backup string) (path string) {
	w.t.Helper()
	path = w.newPath()
	content, err := os.ReadFile(backup)
	if err := os.WriteFile(path, must(w.t, content, err), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return path
}

// replace puts a copy in the place of a database.
func (w *syncWorld) replace(place *syncPlace, copied string) {
	w.t.Helper()
	if err := place.store.Close(); err != nil {
		w.t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(place.path + suffix)
	}
	place.Notebook, place.path = w.open(place.name, store.Open, copied).Notebook, copied
	place.now = func() time.Time { return w.time.Add(place.ahead) }
}

// passTime keeps two calls from having the same time. The ids of notes from one millisecond have a random order, and with it the course of
// a random world would change each time. Each of up to four places can have one of the four milliseconds for itself.
func (w *syncWorld) passTime() { w.time = w.time.Add(4 * time.Millisecond) }

func (w *syncWorld) call(action func(context.Context) error) error {
	w.passTime()
	if w.disturb == nil {
		return action(w.t.Context())
	}
	return w.disturb(action)
}

// round is what a device does to sync, without the network.
func (w *syncWorld) round(device *syncPlace) error {
	for range 3 {
		isDone, err := w.pullAndPush(device)
		if err != nil || isDone {
			return err
		}
	}
	return nil
}

func (w *syncWorld) compareAll(device *syncPlace) error {
	w.compared++
	return w.call(func(ctx context.Context) error { return device.CompareAll(ctx, Owner()) })
}

func (w *syncWorld) pullAndPush(device *syncPlace) (isDone bool, err error) {
	// Hiding does not wait for the pull. The server refuses what is outdated, and then it is sent after the pull.
	if _, mustCompare, err := w.sendAll(device, true); err != nil || mustCompare {
		return false, err
	}
	if isDone, err := w.pull(device); err != nil || !isDone {
		return false, err
	}
	isDone = true
	for _, hiding := range []bool{true, false} {
		isSent, mustCompare, err := w.sendAll(device, hiding)
		if err != nil || mustCompare {
			return false, err
		}
		isDone = isDone && isSent
	}
	return isDone, nil
}

// sendAll sends what waits. isSent is false if the server had a newer version of a note.
func (w *syncWorld) sendAll(device *syncPlace, hiding bool) (isSent, mustCompare bool, err error) {
	isSent = true
	for after := int64(0); ; {
		var unsent []UnsentNote
		err := w.call(func(ctx context.Context) (err error) {
			unsent, err = device.Unsent(ctx, Owner(), hiding, after, 3)
			return err
		})
		if err != nil || len(unsent) == 0 {
			return isSent, false, err
		}
		for _, note := range unsent {
			after = note.Number
			err := w.push(device, note)
			switch {
			case errors.Is(err, ErrMissingParent), errors.Is(err, ErrUnknownPosition):
				return false, true, w.compareAll(device)
			case errors.Is(err, ErrOutdated), errors.Is(err, ErrChangedMeanwhile):
				isSent = false
			case errors.Is(err, ErrBadRevision), errors.Is(err, ErrTooLong), errors.Is(err, ErrWaitingFull):
				if err := w.call(func(ctx context.Context) error { return device.SetSendProblem(ctx, Owner(), note.NoteID, err) }); err != nil {
					return false, false, err
				}
			case err != nil:
				return false, false, err
			default:
				w.sent++
			}
		}
	}
}

func (w *syncWorld) pull(device *syncPlace) (isDone bool, err error) {
	for {
		var list ChangeList
		var after Position
		err := w.call(func(ctx context.Context) error {
			state, err := device.SyncState(ctx, Owner())
			if err != nil {
				return err
			}
			after = state.Read
			list, err = w.server.Changes(ctx, Owner(), after, state.Proof, 4)
			return err
		})
		if errors.Is(err, ErrUnknownPosition) {
			return false, w.compareAll(device)
		}
		if err != nil {
			return false, err
		}
		if err := w.call(func(ctx context.Context) error { return device.TakeChanges(ctx, Owner(), after, list) }); err != nil {
			return false, err
		}
		if !list.More {
			break
		}
	}
	for after := int64(0); ; {
		var wanted []WantedNote
		err := w.call(func(ctx context.Context) (err error) {
			wanted, err = device.Wanted(ctx, Owner(), after, 3)
			return err
		})
		if err != nil || len(wanted) == 0 {
			return err == nil, err
		}
		for _, note := range wanted {
			after = note.Number
			newest, err := w.pullNote(device, note)
			switch {
			case errors.Is(err, ErrUnknownPosition):
				return false, w.compareAll(device)
			case errors.Is(err, ErrChangedMeanwhile): // The next round tries it again.
				err = nil
			case errors.Is(err, ErrNotFound), errors.Is(err, ErrBadRevision), errors.Is(err, ErrMissingParent), errors.Is(err, ErrTooLong):
				err = w.call(func(ctx context.Context) error { return device.SetProblem(ctx, Owner(), note, err, newest) })
			}
			if err != nil {
				return false, err
			}
		}
	}
}

// pullNote returns the newest change of the server at its last answer, also if that was that the note is gone.
func (w *syncWorld) pullNote(device *syncPlace, note WantedNote) (newest Position, err error) {
	last, err := w.moveParts(w.server, device, fromServer, note.NoteID, note.Have, note.After)
	if err != nil {
		return last.Newest, err
	}
	w.received++
	return last.Newest, w.call(func(ctx context.Context) error {
		_, err := device.Merge(ctx, Owner(), note, last.Head, device.name, last.Newest)
		return err
	})
}

func (w *syncWorld) push(device *syncPlace, note UnsentNote) error {
	head, err := w.move(device, w.server, device.name, note.NoteID, []string{note.ConfirmedID}, "")
	if err != nil {
		return err
	}
	var newest Position
	err = w.call(func(ctx context.Context) error {
		state, err := device.SyncState(ctx, Owner())
		if err != nil {
			return err
		}
		newest, err = w.server.Accept(ctx, Owner(), device.name, note.NoteID, head, state.Proof)
		return err
	})
	if err != nil {
		return err
	}
	return w.call(func(ctx context.Context) error { return device.Confirm(ctx, Owner(), note.NoteID, head, newest) })
}

func (w *syncWorld) move(from, to *syncPlace, sender, noteID string, have []string, after string) (head string, err error) {
	last, err := w.moveParts(from, to, sender, noteID, have, after)
	return last.Head, err
}

func proofOf(ctx context.Context, device *syncPlace) (Position, error) {
	state, err := device.SyncState(ctx, Owner())
	return state.Proof, err
}

// moveParts sends what one side has after the revisions that the other knows, and returns the last part, also with an error.
func (w *syncWorld) moveParts(from, to *syncPlace, sender, noteID string, have []string, after string) (part RevisionPart, err error) {
	for {
		err := w.call(func(ctx context.Context) (err error) {
			var proof Position
			if from == w.server {
				if proof, err = proofOf(ctx, to); err != nil {
					return err
				}
			}
			part, err = from.RevisionsAfter(ctx, Owner(), noteID, have, after, proof, w.partSize)
			return err
		})
		if err != nil {
			return part, err
		}
		err = w.call(func(ctx context.Context) (err error) {
			var proof Position
			if to == w.server {
				if proof, err = proofOf(ctx, from); err != nil {
					return err
				}
			}
			problems, err := to.Receive(ctx, Owner(), sender, part.Revisions, proof)
			if err == nil && len(problems) > 0 {
				return problems[0].Err
			}
			return err
		})
		if err != nil {
			return part, err
		}
		if !part.More {
			return part, nil
		}
		after = part.Revisions[len(part.Revisions)-1].ID
	}
}

// syncAll runs a round in which nothing may go wrong.
func (w *syncWorld) syncAll(devices ...*syncPlace) {
	w.t.Helper()
	for _, device := range devices {
		w.time = w.time.Add(time.Second)
		if err := w.round(device); err != nil {
			w.t.Fatalf("sync of %s: %v", device.name, err)
		}
	}
}

// settle syncs until nothing moves any more, then requires that all databases are the same.
func (w *syncWorld) settle() {
	w.t.Helper()
	w.disturb = nil
	const most = 12
	for pass := 1; ; pass++ {
		before := w.received + w.sent
		w.syncAll(w.devices...)
		if w.received+w.sent == before {
			break
		}
		if pass == most {
			w.t.Fatalf("still not at rest after %d rounds of each device", most)
		}
	}
	want := databaseText(w.t, w.server.Notebook)
	for _, place := range w.places() {
		requireHealthy(w.t, place.Notebook)
		if got := databaseText(w.t, place.Notebook); got != want {
			w.t.Errorf("%s differs from the server: %s", place.name, firstDifference(got, want))
		}
	}
	for _, device := range w.devices {
		wanted, err := device.Wanted(w.t.Context(), Owner(), 0, 10)
		if len(must(w.t, wanted, err)) > 0 {
			w.t.Errorf("%s still wants %+v", device.name, wanted)
		}
		for _, hiding := range []bool{true, false} {
			unsent, err := device.Unsent(w.t.Context(), Owner(), hiding, 0, 10)
			if len(must(w.t, unsent, err)) > 0 {
				w.t.Errorf("%s still has to send %+v", device.name, unsent)
			}
		}
		if left := countIn(w.t, device.Notebook, `waiting_revisions`); left > 0 {
			w.t.Errorf("%d revisions still wait on %s", left, device.name)
		}
	}
}

func firstDifference(got, want string) string {
	gotLines, wantLines := strings.Split(got, "\n"), strings.Split(want, "\n")
	for position := range min(len(gotLines), len(wantLines)) {
		if gotLines[position] != wantLines[position] {
			return fmt.Sprintf("line %d is\n%.1000s\ninstead of\n%.1000s", position, gotLines[position], wantLines[position])
		}
	}
	return fmt.Sprintf("%d lines instead of %d", len(gotLines), len(wantLines))
}

func countIn(t *testing.T, notebook *Notebook, source string, arguments ...any) (count int) {
	t.Helper()
	err := notebook.read(t.Context(), Owner(), func(s *session) error {
		return s.queryRow(`SELECT count(*) FROM `+source, arguments...).Scan(&count)
	})
	return must(t, count, err)
}

// databaseText writes all notes, revisions and derived data, without what may differ between two devices.
func databaseText(t *testing.T, notebook *Notebook) (text string) {
	t.Helper()
	err := notebook.read(t.Context(), Owner(), func(s *session) error {
		rows, err := queryAll(s, scanText, `SELECT * FROM (
			SELECT json_array('note', id, revision_id, hidden, created_at, updated_at, deleted_at, title, title_key, kind, aliases, properties, body) AS line FROM notes
			UNION ALL SELECT json_array('revision', note_id, id, parent_id, second_parent_id, parent_withheld, created_at, note_created_at, author, hex(hash),
				hidden, deleted, title, kind, aliases, properties, body) FROM revisions
			UNION ALL SELECT json_array('file', r.id, u.hash) FROM revision_attachments u JOIN revisions r ON r.sequence = u.revision
			UNION ALL SELECT json_array('alias', n.id, a.alias_key, a.since) FROM note_aliases a JOIN notes n ON n.number = a.note
			UNION ALL SELECT json_array('link', n.id, l.position, l.target, l.target_key, l.heading, l.label) FROM note_links l JOIN notes n ON n.number = l.note
			UNION ALL SELECT json_array('tag', n.id, g.tag) FROM note_tags g JOIN notes n ON n.number = g.note
			UNION ALL SELECT json_array('value', n.id, p.name, p.position, p.value_key, p.is_link) FROM note_properties p JOIN notes n ON n.number = p.note
			UNION ALL SELECT json_array('search', n.id, o.title, o.aliases, o.body) FROM search_owner o JOIN notes n ON n.number = o.rowid
			UNION ALL SELECT json_array('agents', n.id, o.title, o.aliases, o.body) FROM search_agents o JOIN notes n ON n.number = o.rowid
			) ORDER BY line`)
		text = strings.Join(rows, "\n")
		return err
	})
	return must(t, text, err)
}

// The random model.

// syncModel is a world in which people, agents and accidents do random things.
type syncModel struct {
	*syncWorld
	// words are all that was ever written, each in one place. A text is lost if its word is in no history any more.
	words map[string]bool
	step  int
	// mayShow lets the owner show hidden notes. Without it, a note that was ever hidden must stay so.
	mayShow bool
	hidden  map[string]bool
	backups []string // Of the server.
	did     map[string]int
	// orderly worlds have no changes that contradict each other: lines are added, and only the device that added a line switches it
	// on and off. So each line must be there once at the end, as its device left it.
	orderly  bool
	switched map[string]string // By the word of the line.
	defined  map[string]string // What the type of each device is meant for, by its name. Only that device changes it.
	files    []string          // The content of attachments that notes refer to and that have not arrived anywhere.
	written  int
	isInside bool // Something is happening between two calls of a round.
}

func syncSeed(t *testing.T) uint64 {
	if text := os.Getenv("KNOTEN_NOTES_SEED"); text != "" {
		seed, err := strconv.ParseUint(text, 10, 64)
		return must(t, seed, err)
	}
	return rand.Uint64()
}

// The kinds of worlds. In the first one, what was ever hidden stays hidden.
const (
	orderlyWorld = 1
	showingWorld = 2
)

func newSyncModel(t *testing.T, seed uint64, kind int) *syncModel {
	m := &syncModel{syncWorld: newSyncWorld(t, 3), words: map[string]bool{}, orderly: kind == orderlyWorld, mayShow: kind == showingWorld,
		hidden: map[string]bool{}, did: map[string]int{}, switched: map[string]string{}, defined: map[string]string{}}
	m.random = rand.New(rand.NewPCG(seed, 0))
	return m
}

// A failure can only be studied if the same seed leads to it again.
func TestTheSameSeedGivesTheSameWorld(t *testing.T) {
	seed := syncSeed(t)
	t.Logf("seed %d", seed)
	var courses [2]string
	for turn := range courses {
		m := newSyncModel(t, seed, int(seed%3))
		m.run()
		m.count()
		course := []string{fmt.Sprint(m.did), fmt.Sprint("next random number ", m.random.Uint64())}
		for _, place := range m.places() {
			err := place.read(t.Context(), Owner(), func(s *session) error {
				revisions, err := queryAll(s, scanText, `SELECT json_array(sequence, created_at, hidden, deleted, title, body) FROM revisions ORDER BY sequence`)
				course = append(course, revisions...)
				return err
			})
			must(t, 0, err)
		}
		courses[turn] = strings.Join(course, "\n")
	}
	if courses[0] != courses[1] {
		t.Errorf("the second time, %s", firstDifference(courses[1], courses[0]))
	}
}

// The model itself must not take the file of a waiting revision for unused.
func TestFilesOfWaitingRevisionsInTheModel(t *testing.T) {
	m := newSyncModel(t, 1, 0)
	m.files = []string{"late", "unused"}
	note := createNote(t, m.devices[0].Notebook, "Note", fmt.Sprintf("attachment:%x", sha256.Sum256([]byte("late"))))
	_, err := m.move(m.devices[0], m.server, m.devices[0].name, note.ID, nil, "")
	must(t, 0, err)
	m.bringFiles()
}

// Three devices and a server do random things while everything that can go wrong does. Then they sync until nothing waits. All
// databases must be the same and undamaged, no text may be lost, and no hidden note may be visible.
func TestRandomChangesOnDevices(t *testing.T) {
	worlds := 6
	if isFullGate() {
		worlds = 60
	}
	first := syncSeed(t)
	t.Logf("seed %d", first)
	did := map[string]int{}
	var counting sync.Mutex
	t.Run("worlds", func(t *testing.T) {
		for number := range worlds {
			seed := first + uint64(number)
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := newSyncModel(t, seed, number%3)
				m.run()
				m.count()
				counting.Lock()
				defer counting.Unlock()
				for event, times := range m.did {
					did[event] += times
				}
			})
		}
	})
	t.Logf("%v", did)
	if t.Failed() || !isFullGate() { // A few worlds do not have everything.
		return
	}
	for _, event := range []string{"merges", "conflict notes", "hidden with their origin", "joined without a common revision", "full comparisons", "stops",
		"stops inside a call", "repeated calls", "restores", "restores in a round", "copied devices", "wide notes", "equal titles", "wrong clocks", "missing files",
		"writes in a round", "rounds in a round", "backups in a round", "several newest shared revisions", "lines switched",
		"revisions with an id", "inbox entries with an id", "schema changes", "conflicts in the schema", "refused by the schema", "notes sorted",
		"renames", "notes changed by a rename", "notes with a new name at the end", "notes converted"} {
		if did[event] == 0 {
			t.Errorf("it never came to this: %s", event)
		}
	}
}

// severalStarts finds two merges with the same two parents, which is how two versions come to share two newest revisions.
const severalStarts = `revisions a JOIN revisions b ON a.id < b.id AND a.second_parent_id IS NOT NULL AND
	min(a.parent_id, a.second_parent_id) = min(b.parent_id, b.second_parent_id) AND max(a.parent_id, a.second_parent_id) = max(b.parent_id, b.second_parent_id)`

func (m *syncModel) count() {
	for event, source := range map[string]string{
		"merges":                           `revisions WHERE second_parent_id IS NOT NULL`,
		"conflict notes":                   `revisions WHERE author LIKE 'conflict:%'`,
		"hidden with their origin":         `revisions WHERE author = 'sync' AND second_parent_id IS NULL`,
		"joined without a common revision": `(SELECT note_id FROM revisions WHERE parent_id IS NULL GROUP BY note_id HAVING count(*) > 1)`,
		"several newest shared revisions":  severalStarts,
		"conflicts in the schema":          `revisions WHERE author = 'conflict:` + SchemaID + `'`,
		"notes":                            `notes`,
		"revisions":                        `revisions`,
	} {
		m.did[event] += countIn(m.t, m.server.Notebook, source)
	}
	m.did["notes received"] += m.received
	m.did["notes sent"] += m.sent
	m.did["full comparisons"] += m.compared
}

func (m *syncModel) chance(oneIn int) bool { return m.random.IntN(oneIn) == 0 }

func (m *syncModel) run() {
	m.disturb = m.disturbCall
	m.partSize = int64(m.random.IntN(3000))
	if m.chance(3) { // Two copies with one name, so the server cannot tell them apart.
		m.devices[1].name = m.devices[0].name
	}
	for _, place := range m.places() {
		m.setClock(place)
	}
	for m.step = range 120 {
		m.time = m.time.Add(time.Duration(1+m.random.IntN(60)) * time.Second)
		device := m.devices[m.random.IntN(len(m.devices))]
		switch m.random.IntN(16) {
		case 0, 1, 2:
			m.tryRound(device)
		case 3, 4:
			m.write(m.server)
		case 5:
			if !m.orderly {
				m.importEverywhere()
			}
		case 6:
			m.rareEvent()
		case 7:
			m.create(device)
		default:
			m.write(device)
		}
		m.requireHiddenNow()
		if m.t.Failed() {
			m.t.FailNow()
		}
	}
	for _, place := range m.places() {
		m.setClock(place)
	}
	m.settle()
	m.requireNothingLost()
	m.requireStillHidden()
	if m.orderly {
		m.requireLinesInOrder()
		m.requireNewNames()
	}
	m.bringFiles()
	// Imported notes bring their ids along, and those start with zeros.
	if equal := countIn(m.t, m.server.Notebook, `(SELECT 1 FROM notes WHERE id NOT LIKE '00000000-%' GROUP BY substr(id, 1, 13) HAVING count(*) > 1)`); equal > 0 {
		m.t.Errorf("%d times, several notes have ids from one millisecond, so the same seed can give another world", equal)
	}
}

// setClock makes a clock at most two minutes wrong.
func (m *syncModel) setClock(place *syncPlace) {
	place.ahead = time.Duration(m.random.IntN(240)-120)*time.Second + m.ownMilliseconds(place)
}

// ownMilliseconds keeps two places from having the same time, see passTime.
func (m *syncModel) ownMilliseconds(place *syncPlace) time.Duration {
	return time.Duration(slices.Index(m.places(), place)) * time.Millisecond
}

func (m *syncModel) tryRound(device *syncPlace) {
	if err := m.round(device); err != nil && !errors.Is(err, errStopped) {
		m.t.Fatalf("step %d: sync of %s: %v", m.step, device.name, err)
	}
}

// write is a change by the owner or an agent. On the server it is mostly an agent.
func (m *syncModel) write(place *syncPlace) {
	isAgent := m.chance(4)
	if place == m.server {
		isAgent = !isAgent
	}
	switch {
	case !isAgent && m.chance(8) && !(m.orderly && place == m.server): // A restored server loses what only it had.
		m.changeSchema(place)
	case m.orderly:
		m.writeInOrder(place, isAgent)
	case isAgent:
		m.agentWrites(place)
	default:
		m.change(place)
	}
}

// disturbCall lets something else happen before a call of a round, and then an accident.
func (m *syncModel) disturbCall(action func(context.Context) error) error {
	if !m.isInside && m.chance(8) {
		m.isInside = true
		switch device := m.devices[m.random.IntN(3)]; m.random.IntN(7) {
		case 0, 1:
			m.did["writes in a round"]++
			m.write(device)
		case 2, 3:
			m.did["writes in a round"]++
			m.write(m.server)
		case 4, 5: // It can be the device of the outer round.
			m.did["rounds in a round"]++
			m.tryRound(device)
		case 6:
			m.did["backups in a round"]++
			m.backups = append(m.backups, m.backup(m.server))
		}
		m.isInside = false
		m.passTime()
	}
	err := m.accidents(action)
	m.requireHiddenNow()
	return err
}

// stoppingContext ends at one of the statements that are run with it. A time limit would end each run elsewhere.
type stoppingContext struct {
	context.Context
	stop       context.CancelFunc
	statements int // Until the end.
}

func (c *stoppingContext) Done() <-chan struct{} {
	// This asks once for each statement, before it runs. Others ask too, some of them in the background.
	if caller, _, _, _ := runtime.Caller(1); runtime.FuncForPC(caller).Name() == "database/sql.(*Tx).grabConn" {
		if c.statements--; c.statements == 0 {
			c.stop()
		}
	}
	return c.Context.Done()
}

// accidents stops a round before, in or after a call, loses the answer of a call and repeats it, or restores the server.
func (m *syncModel) accidents(action func(context.Context) error) error {
	switch m.random.IntN(150) {
	case 0:
		m.did["stops"]++
		return errStopped
	case 1:
		m.did["stops"]++
		action(m.t.Context())
		return errStopped
	case 2:
		limited, cancel := context.WithCancel(m.t.Context())
		defer cancel()
		ctx := &stoppingContext{limited, cancel, 1 + m.random.IntN(mostStatements)}
		err := action(ctx)
		if ctx.Err() != nil {
			m.did["stops inside a call"]++
			return errStopped
		}
		return err
	case 3, 4, 5, 6:
		m.did["repeated calls"]++
		if err := action(m.t.Context()); err != nil {
			return err
		}
	case 7:
		if m.chance(3) {
			m.did["restores in a round"]++
			m.restoreServer()
		}
	}
	return action(m.t.Context())
}

// mostStatements is a little more than most calls of a round run.
const mostStatements = 30

func (m *syncModel) rareEvent() {
	event := m.random.IntN(8)
	if m.orderly {
		event = min(event, 2) // The others contradict what a device did, or write no lines.
	}
	switch event {
	case 0, 1:
		m.backups = append(m.backups, m.backup(m.server))
	case 2:
		m.did["restores"]++
		m.restoreServer()
	case 3:
		if from, to := m.random.IntN(3), m.random.IntN(3); from != to {
			m.did["copied devices"]++
			m.replace(m.devices[to], m.backup(m.devices[from]))
			m.forgetLost()
		}
	case 5, 6:
		place := m.places()[m.random.IntN(4)]
		if place.ahead > time.Hour {
			m.setClock(place)
		} else {
			m.did["wrong clocks"]++
			place.ahead = 400*24*time.Hour + m.ownMilliseconds(place)
		}
	case 7:
		done, err := m.places()[m.random.IntN(4)].Convert(m.t.Context(), Owner())
		must(m.t, done, err)
		m.did["notes converted"] += done.Notes
	case 4: // Two such values are over a limit, so two devices can each have one.
		device := m.devices[m.random.IntN(3)]
		if note, isThere := m.pick(device, Owner(), false); isThere {
			m.did["wide notes"]++
			value, _ := json.Marshal(m.word() + strings.Repeat("x", 600<<10))
			properties, err := note.Properties.With(map[string]json.RawMessage{fmt.Sprint("wide", m.random.IntN(3)): value}, nil)
			_, err = device.Edit(m.t.Context(), Owner(), note.ID, note.RevisionID, Change{Properties: pointer(must(m.t, properties, err))})
			m.wrote(properties.String(), err)
		}
	}
}

func (m *syncModel) restoreServer() {
	if len(m.backups) == 0 {
		return
	}
	// Mostly a new one, because after an old one little is left to go wrong.
	m.replace(m.server, m.copyOf(m.backups[max(m.random.IntN(len(m.backups)), m.random.IntN(len(m.backups)))]))
	m.forgetLost()
}

var wordPattern = regexp.MustCompile(`w\d+x\d+`)

func (m *syncModel) word() string {
	m.written++
	return fmt.Sprintf("w%dx%d", m.step, m.written)
}

// wrote remembers the words of a text that was saved.
func (m *syncModel) wrote(text string, err error) {
	m.t.Helper()
	if errors.Is(err, ErrTitleTaken) || errors.Is(err, ErrTooLong) {
		return
	}
	if err != nil {
		m.t.Fatal(err)
	}
	for _, word := range wordPattern.FindAllString(text, -1) {
		m.words[word] = true
	}
}

// pick returns a random note that a viewer can change, or false.
func (m *syncModel) pick(place *syncPlace, viewer Viewer, inTrash bool) (Note, bool) {
	var ids []string
	err := place.read(m.t.Context(), Owner(), func(s *session) (err error) {
		ids, err = queryAll(s, scanText, `SELECT id FROM notes n WHERE (deleted_at IS NOT NULL) = ? AND `+viewer.sees("n")+` ORDER BY id`, inTrash)
		return err
	})
	if len(must(m.t, ids, err)) == 0 {
		return Note{}, false
	}
	// Mostly the oldest ones, so that the devices change the same.
	position := min(m.random.IntN(len(ids)), m.random.IntN(len(ids)), m.random.IntN(len(ids)))
	note, err := place.Get(m.t.Context(), viewer, ids[position])
	return must(m.t, note, err), true
}

var syncTitles = []string{"Plan", "Food", "Trip", "Ideas", "Été", "Log"}

func (m *syncModel) title() string {
	title := syncTitles[m.random.IntN(len(syncTitles))]
	if m.chance(2) {
		title += fmt.Sprint(" ", m.random.IntN(5))
	}
	return title
}

func (m *syncModel) create(place *syncPlace) {
	body := fmt.Sprintf("%s\n\n- %s\n- %s\n\n[[%s]] #tag%d\n", m.word(), m.word(), m.word(), m.title(), m.random.IntN(3))
	if m.chance(4) {
		m.did["inbox entries with an id"]++
		_, _, err := place.CaptureAs(m.t.Context(), Owner(), newNoteID(place.now().UnixMilli()), "entry", body)
		m.wrote(body, err)
		return
	}
	content := Content{Title: m.title(), Body: body}
	if m.orderly { // In the inbox, so the type need not be defined yet.
		schema, _, err := place.Schema(m.t.Context(), Owner())
		name, _ := ownType(must(m.t, schema, err), slices.Index(m.places(), place))
		content.Properties, err = Properties{}.With(map[string]json.RawMessage{propertyType: jsonText(name)}, nil)
		must(m.t, 0, err)
	}
	_, err := place.Create(m.t.Context(), Owner(), content, false)
	m.wrote(body, err)
}

// ownType returns the name that the type of a device has in an orderly world, and the one that it does not have now.
func ownType(schema Schema, device int) (name, other string) {
	name = fmt.Sprint("type of ", device)
	other = name + " renamed"
	if _, isRenamed := schema.Types[other]; isRenamed {
		name, other = other, name
	}
	return name, other
}

func (m *syncModel) agentWrites(place *syncPlace) {
	agent := Agent("robot", WriteAccess)
	note, isThere := m.pick(place, agent, false)
	switch {
	case !isThere || m.chance(6):
		body := m.word() + "\n"
		_, err := place.Create(m.t.Context(), agent, Content{Title: m.title(), Body: body}, false)
		m.wrote(body, err)
	case m.chance(2):
		line := "- " + m.word() + "\n"
		_, err := place.Append(m.t.Context(), agent, note.ID, line)
		m.wrote(line, err)
	default:
		body := m.changedBody(note.Body)
		_, err := place.Edit(m.t.Context(), agent, note.ID, note.RevisionID, Change{Body: &body})
		m.wrote(body, err)
	}
}

func (m *syncModel) changedBody(body string) string {
	lines := strings.SplitAfter(body, "\n")
	position := m.random.IntN(len(lines))
	switch m.random.IntN(4) {
	case 0:
		return strings.Join(slices.Insert(lines, position, "- "+m.word()+"\n"), "")
	case 1:
		return strings.Join(slices.Delete(lines, position, position+1), "")
	default:
		lines[position] = fmt.Sprintf("- %s [[%s]] #tag%d\n", m.word(), m.title(), m.random.IntN(3))
		return strings.Join(lines, "")
	}
}

// changeSchema lets each device define its own type in an orderly world. Elsewhere, the changes contradict each other.
func (m *syncModel) changeSchema(place *syncPlace) {
	ctx := m.t.Context()
	schema, revisionID, err := place.Schema(ctx, Owner())
	must(m.t, 0, err)
	word, position := m.word(), slices.Index(m.places(), place)
	name := fmt.Sprint("type ", m.random.IntN(3))
	_, hasType := schema.Types[name]
	switch choice := m.random.IntN(11); {
	case m.orderly:
		var other string
		name, other = ownType(schema, position)
		if rule, exists := schema.Types[name]; exists && choice < 3 {
			_, notes, err := place.RenameType(ctx, Owner(), revisionID, name, other)
			must(m.t, notes, err)
			m.renamed(notes, err)
			if m.defined[name] == rule.MeantFor { // Otherwise the last one is in a conflict note, which keeps its name.
				delete(m.defined, name)
			}
			m.defined[other] = rule.MeantFor
			return
		}
		schema.Types[name] = TypeRule{Kind: KindNote, MeantFor: word}
		m.defined[name] = word
	case choice == 0:
		delete(schema.Types, name)
	case choice == 1:
		delete(schema.Properties, fmt.Sprint("list", m.random.IntN(2)))
	case choice == 2:
		form := forms[m.random.IntN(len(forms))]
		schema.Properties[fmt.Sprint("list", m.random.IntN(2))] = PropertyRule{Form: form, Several: true}
	case choice == 3:
		if hasType {
			schema.Today = name
		}
	case choice == 4 && hasType:
		_, notes, err := place.RenameType(ctx, Owner(), revisionID, name, fmt.Sprint("type ", m.random.IntN(3)))
		m.renamed(notes, err)
		return
	case choice == 5 || choice == 6:
		m.renameProperty(place)
		return
	default:
		schema.Types[name] = TypeRule{Kind: []string{KindNote, KindEntity}[m.random.IntN(2)], MeantFor: word, Suggests: []string{"url"}}
	}
	_, err = place.SaveSchema(ctx, Owner(), revisionID, schema)
	m.did["schema changes"]++
	if m.orderly { // The word is in no text of a note.
		must(m.t, 0, err)
		return
	}
	saved, _, readErr := place.Schema(ctx, Owner())
	if must(m.t, saved, readErr); saved.Types[name].MeantFor != word {
		word = ""
	}
	m.wroteByRules(word, err)
}

// renameProperty takes a property that a note has, if it finds one, and defines it before if the schema does not know it.
func (m *syncModel) renameProperty(place *syncPlace) {
	ctx := m.t.Context()
	from, to := fmt.Sprint("list", m.random.IntN(3)), fmt.Sprint("list", m.random.IntN(3))
	for range 5 {
		note, _ := m.pick(place, Owner(), false)
		if found := regexp.MustCompile(`"(list\d)":`).FindStringSubmatch(note.Properties.String()); found != nil {
			from = found[1]
			break
		}
	}
	schema, revisionID, err := place.Schema(ctx, Owner())
	must(m.t, 0, err)
	if _, exists := schema.Properties[from]; !exists {
		schema.Properties[from] = PropertyRule{Form: FormText, Several: true}
		if revisionID, err = place.SaveSchema(ctx, Owner(), revisionID, schema); err != nil {
			m.wroteByRules("", err)
			return
		}
	}
	_, notes, err := place.RenameProperty(ctx, Owner(), revisionID, from, to)
	m.renamed(notes, err)
}

// renamed counts what a rename did, if it changed notes. It writes no new words.
func (m *syncModel) renamed(notes int, err error) {
	m.t.Helper()
	if notes > 0 {
		m.did["renames"]++
		m.did["notes changed by a rename"] += notes
	}
	m.wroteByRules("", err)
}

// wroteByRules is wrote for a change that the schema can refuse.
func (m *syncModel) wroteByRules(text string, err error) {
	m.t.Helper()
	if errors.Is(err, ErrBreaksRules) {
		m.did["refused by the schema"]++
		return
	}
	m.wrote(text, err)
}

// sort gives a note a kind and what that needs. The source is often not there, or no source.
func (m *syncModel) sort(note Note) Change {
	m.did["notes sorted"]++
	kinds := []struct{ kind, typeName string }{{KindInbox, ""}, {KindNote, "idea"}, {KindNote, "type 0"}, {KindEntity, "topic"}, {KindEntity, "type 1"},
		{KindSource, "web"}, {KindSource, "web"}, {KindLiterature, ""}, {KindLiterature, ""}}
	chosen := kinds[m.random.IntN(len(kinds))]
	values := map[string]json.RawMessage{propertyType: jsonText(chosen.typeName)}
	switch chosen.kind {
	case KindSource:
		values["url"] = jsonText("https://example.org/" + fmt.Sprint(m.random.IntN(3)))
	case KindLiterature:
		values[propertySource] = jsonText("[[" + m.title() + "]]")
	}
	properties, err := note.Properties.With(values, nil)
	return Change{Kind: &chosen.kind, Properties: pointer(must(m.t, properties, err))}
}

func (m *syncModel) change(place *syncPlace) {
	ctx := m.t.Context()
	if m.chance(8) {
		if note, isThere := m.pick(place, Owner(), true); isThere {
			_, err := place.Restore(ctx, Owner(), note.ID, note.RevisionID, "")
			m.wrote("", err)
		}
		return
	}
	note, isThere := m.pick(place, Owner(), false)
	if !isThere {
		m.create(place)
		return
	}
	var change Change
	switch m.random.IntN(12) {
	case 0:
		change.Title = pointer(m.title())
	case 1:
		_, err := place.Delete(ctx, Owner(), note.ID, note.RevisionID)
		m.wroteByRules("", err)
		return
	case 2:
		if m.chance(2) {
			change.Hidden = pointer(true)
			m.hidden[note.ID] = true
		} else if m.mayShow {
			change.Hidden = pointer(false)
		}
	case 3:
		change.Aliases = pointer(append(slices.Clone(note.Aliases), fmt.Sprint("alias ", m.random.IntN(6))))
	case 4:
		value, _ := json.Marshal([]string{m.word(), "same", "[[" + m.title() + "]]"})
		properties, err := note.Properties.With(map[string]json.RawMessage{fmt.Sprint("list", m.random.IntN(2)): value}, nil)
		change.Properties = pointer(must(m.t, properties, err))
		_, err = place.Edit(ctx, Owner(), note.ID, note.RevisionID, change)
		m.wroteByRules(string(value), err)
		return
	case 5:
		change = m.sort(note)
	case 6:
		m.did["missing files"]++
		m.files = append(m.files, m.word())
		change.Body = pointer(fmt.Sprintf("%s\nattachment:%x\n", note.Body, sha256.Sum256([]byte(m.files[len(m.files)-1]))))
	default:
		change.Body = pointer(m.changedBody(note.Body))
	}
	if m.chance(3) { // As a web page does, also when nothing differs.
		m.did["revisions with an id"]++
		change = newRevision(change)
	}
	_, err := place.Edit(ctx, Owner(), note.ID, note.RevisionID, change)
	text := ""
	if change.Body != nil {
		text = *change.Body
	}
	m.wroteByRules(text, err)
}

// importEverywhere brings the same old note to two devices, sometimes with another text or another date.
func (m *syncModel) importEverywhere() {
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", m.step)
	title, body := "Old "+m.title(), m.word()+"\n"
	kind := []string{"", "permanent", "person"}[m.random.IntN(3)] // As before version 2.
	for _, position := range m.random.Perm(3)[:2] {
		if m.chance(4) {
			body += m.word() + "\n"
		}
		created := m.time.Add(-time.Duration(1000+m.random.IntN(2)) * time.Hour)
		_, err := m.devices[position].Import(m.t.Context(), Owner(), Imported{ID: id, Created: created, Updated: created.Add(time.Hour),
			Content: Content{Title: title, Kind: kind, Body: body}})
		m.wrote(body, err)
	}
}

// savedWords returns every word in the history of any note.
func (m *syncModel) savedWords(place *syncPlace) map[string]bool {
	m.t.Helper()
	words := map[string]bool{}
	err := place.read(m.t.Context(), Owner(), func(s *session) error {
		_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
			text, err := scanText(row)
			for _, word := range wordPattern.FindAllString(text, -1) {
				words[word] = true
			}
			return none, err
		}, `SELECT body || ' ' || replace(properties, 'xxxxxxxx', '') FROM revisions`)
		return err
	})
	return must(m.t, words, err)
}

// forgetLost forgets what was only in a database that was just replaced: nothing can bring that back.
func (m *syncModel) forgetLost() {
	left := map[string]bool{}
	for _, place := range m.places() {
		for word := range m.savedWords(place) {
			left[word] = true
		}
	}
	for word := range m.words {
		if !left[word] {
			delete(m.words, word)
		}
	}
	stillHidden := map[string]bool{}
	for id := range m.hidden {
		for _, place := range m.places() {
			if countIn(m.t, place.Notebook, `notes WHERE id = ? AND hidden = 1`, id) > 0 {
				stillHidden[id] = true
			}
		}
	}
	m.hidden = stillHidden
}

func (m *syncModel) requireNothingLost() {
	saved := m.savedWords(m.server)
	for word := range m.words {
		if !saved[word] {
			m.t.Errorf("%s is in no note and no history", word)
		}
	}
	m.did["texts"] += len(m.words)
	groups, err := m.server.EqualTitles(m.t.Context(), Owner())
	m.did["equal titles"] += len(must(m.t, groups, err))
}

const visibleConflictNotes = `revisions f JOIN notes n ON n.id = f.note_id JOIN notes o ON o.id = substr(f.author, 10)
	WHERE ` + isConflictNote + ` AND o.hidden = 1 AND n.hidden = 0`

func (m *syncModel) requireStillHidden() {
	if m.mayShow {
		return
	}
	for id := range m.hidden {
		if countIn(m.t, m.server.Notebook, `notes WHERE id = ? AND hidden = 0`, id) > 0 {
			m.t.Errorf("note %s was hidden, and agents can see it now", id)
		}
	}
	visible := countIn(m.t, m.server.Notebook, visibleConflictNotes)
	if visible > 0 {
		m.t.Errorf("agents can see %d conflict notes of hidden notes", visible)
	}
}

// requireHiddenNow requires that no place shows what it knows to be hidden, not even for a moment.
func (m *syncModel) requireHiddenNow() {
	if m.mayShow || m.orderly { // Nothing is hidden in an orderly world.
		return
	}
	for _, place := range m.places() {
		if countIn(m.t, place.Notebook, `notes n WHERE hidden = 0 AND EXISTS (SELECT 1 FROM revisions r WHERE r.note_id = n.id AND r.hidden = 1)`) > 0 {
			m.t.Fatalf("step %d: agents on %s can see a note that was hidden there", m.step, place.name)
		}
		if countIn(m.t, place.Notebook, visibleConflictNotes) > 0 {
			m.t.Fatalf("step %d: agents on %s can see the conflict note of a hidden note", m.step, place.name)
		}
		if countIn(m.t, place.Notebook, `search_agents WHERE rowid IN (SELECT number FROM notes WHERE hidden = 1)`) > 0 {
			m.t.Fatalf("step %d: agents on %s can find a hidden note", m.step, place.name)
		}
	}
}

var switchedLine = regexp.MustCompile(`(w\d+x\d+) of (\S+) (on|off)\n`)

// writeInOrder adds a line, or switches one that was added at the same place.
func (m *syncModel) writeInOrder(place *syncPlace, isAgent bool) {
	viewer := Owner()
	if isAgent {
		viewer = Agent("robot", WriteAccess)
	}
	note, isThere := m.pick(place, viewer, false)
	if !isThere || m.chance(8) {
		m.create(place)
		return
	}
	position := slices.Index(m.places(), place)
	if countIn(m.t, place.Notebook, `revisions WHERE note_id = ? AND author LIKE 'conflict:%'`, note.ID) == 0 && position > 0 && m.chance(2) {
		for _, line := range switchedLine.FindAllStringSubmatchIndex(note.Body, -1) {
			word, state := note.Body[line[2]:line[3]], note.Body[line[6]:line[7]]
			if note.Body[line[4]:line[5]] != strconv.Itoa(position) || !m.chance(2) {
				continue
			}
			next := map[string]string{"on": "off", "off": "on"}[state]
			_, err := place.Edit(m.t.Context(), viewer, note.ID, note.RevisionID, Change{Body: pointer(note.Body[:line[6]] + next + note.Body[line[7]:])})
			m.wrote("", err)
			m.switched[word] = next
			m.did["lines switched"]++
			return
		}
	}
	lines := strings.SplitAfter(note.Body, "\n")
	body := strings.Join(slices.Insert(lines, m.random.IntN(len(lines)), fmt.Sprintf("- %s of %d on\n", m.word(), position)), "")
	_, err := place.Edit(m.t.Context(), viewer, note.ID, note.RevisionID, Change{Body: &body})
	m.wrote(body, err)
}

// requireLinesInOrder looks at the notes as they are, not at their history: a wrong merge loses no text there.
func (m *syncModel) requireLinesInOrder() {
	var bodies []string
	err := m.server.read(m.t.Context(), Owner(), func(s *session) (err error) {
		bodies, err = queryAll(s, scanText, `SELECT body FROM notes`)
		return err
	})
	isThere, states := map[string]bool{}, map[string]bool{}
	for _, body := range must(m.t, bodies, err) {
		inThis := map[string]bool{}
		for _, word := range wordPattern.FindAllString(body, -1) {
			if inThis[word] {
				m.t.Errorf("the line %s is doubled in\n%s", word, body)
			}
			isThere[word], inThis[word] = true, true
		}
		for _, line := range switchedLine.FindAllStringSubmatch(body, -1) {
			states[line[1]+line[3]] = true
		}
	}
	for word := range m.words {
		if !isThere[word] {
			m.t.Errorf("the line %s is in no note any more", word)
		}
	}
	// Like a line, a definition can be in a conflict note, when two shared revisions give different results.
	var schemas []Schema
	err = m.server.read(m.t.Context(), Owner(), func(s *session) error {
		_, err := queryAll(s, func(row scanner) (stored string, err error) {
			if err = row.Scan(&stored); err != nil {
				return "", err
			}
			properties, err := ParseProperties([]byte(stored))
			schemas = append(schemas, readSchema(properties))
			return stored, err
		}, `SELECT properties FROM notes WHERE kind = ?`, kindSchema)
		return err
	})
	must(m.t, 0, err)
	for name, word := range m.defined {
		if !slices.ContainsFunc(schemas, func(schema Schema) bool { return schema.Types[name].MeantFor == word }) {
			m.t.Errorf("no version of the schema says that the %s is meant for %s, as its device said last", name, word)
		}
	}
	for word, state := range m.switched {
		if !states[word+state] {
			m.t.Errorf("the line %s was switched %s, and that was undone", word, state)
		}
	}
}

// requireNewNames looks for a rename that did not reach a note. After a conflict, a schema or a note can have the earlier name again, so these
// do not count.
func (m *syncModel) requireNewNames() {
	if countIn(m.t, m.server.Notebook, `revisions WHERE author = 'conflict:`+SchemaID+`'`) > 0 {
		return
	}
	schema, _, err := m.server.Schema(m.t.Context(), Owner())
	must(m.t, 0, err)
	for device := range m.places() {
		name, other := ownType(schema, device)
		has := func(typeName string) int {
			return countIn(m.t, m.server.Notebook, `notes n WHERE `+typeOf("n")+` = ? AND NOT EXISTS (SELECT 1 FROM revisions r
				WHERE r.note_id = n.id AND r.author LIKE 'conflict:%' OR r.author = 'conflict:' || n.id)`, typeName)
		}
		if missed := has(other); missed > 0 {
			m.t.Errorf("%d notes still have the type %q, which is now %q", missed, other, name)
		}
		if strings.HasSuffix(name, "renamed") {
			m.did["notes with a new name at the end"] += has(name)
		}
	}
}

// bringFiles lets the files arrive after everything else. No place may take them for unused. A round that was stopped can leave
// revisions waiting on the server, and those need their files too.
func (m *syncModel) bringFiles() {
	for _, content := range m.files {
		file, err := m.server.AddAttachment(m.t.Context(), Owner(), "late.txt", "", strings.NewReader(content))
		must(m.t, file, err)
	}
	used := countIn(m.t, m.server.Notebook, `attachments WHERE hash IN (SELECT hash FROM revision_attachments
		UNION SELECT f.value FROM waiting_revisions w JOIN json_each(w.attachments) f)`)
	removed, err := m.server.RemoveUnusedAttachments(m.t.Context(), Owner(), m.time.Add(time.Hour))
	if must(m.t, removed, err); used+removed != len(m.files) {
		m.t.Errorf("%d of %d files are used, and %d were removed", used, len(m.files), removed)
	}
	requireHealthy(m.t, m.server.Notebook)
	for _, device := range m.devices {
		requireHealthy(m.t, device.Notebook) // Missing files are no damage.
		wanted := wantedFiles(m.t, device.Notebook)
		for _, contentHash := range wanted {
			moveFile(m.t, m.server.Notebook, device.Notebook, contentHash)
		}
		removed, err := device.RemoveUnusedAttachments(m.t.Context(), Owner(), m.time.Add(time.Hour))
		if must(m.t, removed, err); removed > 0 || len(wantedFiles(m.t, device.Notebook)) > 0 || !slices.Equal(filesToSend(m.t, device.Notebook, 0), wanted) {
			m.t.Errorf("%s wanted the files %v. Now %d were removed, and it still wants %v", device.name, wanted, removed, wantedFiles(m.t, device.Notebook))
		}
		requireHealthy(m.t, device.Notebook)
	}
}
