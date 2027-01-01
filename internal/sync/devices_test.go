package sync

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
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

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
	"github.com/vcoeur/knoten/internal/store"
)

// world is a server with three laptops that sync with it over HTTP, while people, agents and accidents do random things. The rules
// for one note have a random test of their own in internal/notes, without a network. This one is about what a round makes of them.
type world struct {
	*site
	random  *rand.Rand
	laptops []*laptop
	backups []string // Of the server.
	// words are all that was ever written, each in one place. A text is lost if its word is in no history any more.
	words  map[string]bool
	hidden map[string]bool   // The notes that somebody has hidden.
	files  map[string]string // The content of each file that a note refers to, by its hash.
	// orderly worlds have no changes that contradict each other: lines are only added. So each line must be in a note at the end.
	orderly bool
	// mayRefuse lets the server refuse a note or a file for good, and send a damaged one.
	mayRefuse bool
	isCalm    bool // Nothing goes wrong any more.
	isInside  bool // Something is happening during a round.

	step, written, restores, pairings int
	soonRestored                      *soonRestored
	// takenBack are the files that the server had before a restore. No device that has one of them was made to ask about all files since.
	takenBack map[string]bool

	did    map[string]int
	course []string // What happened, for whoever studies a failure.
}

// laptop is a database, with one or two programs that use it.
type laptop struct {
	name         string // As the server knows it.
	path         string
	programs     []*program
	isSyncing    bool
	offlineUntil int // The step until which it reaches no server.
	// comparedAt is how often the server had been restored when a program compared everything last. Only a restore needs that.
	comparedAt int
}

// program has a Device value of its own, as each running program does.
type program struct {
	*device
	on *laptop
	// refused has the notes and files that the server refused for good, or sent damaged, since this program compared everything last.
	refused map[string]bool
	running *runningRound
}

// runningRound is what the test knows of a round.
type runningRound struct {
	cancel      context.CancelFunc
	stopAt      int  // The request at which the round is stopped, or 0.
	isAnswered  bool // It is stopped after the answer.
	asked       int
	isStopped   bool
	isDisturbed bool
	restores    int
	// toHide has the notes whose hiding must reach the server before anything else is asked, by their ids.
	toHide map[string]notes.UnsentNote
}

// soonRestored is a restore of the server from a backup that is only a few requests old. A device must notice that these are gone.
type soonRestored struct {
	event                      string
	path                       string // Only requests with this path count, or all if it is empty.
	backUpAt, restoreAt, asked int    // Numbers of requests. The backup is there already if its number is 0.
}

// held is what some databases have.
type held struct {
	words, hidden map[string]bool // The words of all histories, and the ids of hidden notes.
	stored, named map[string]bool // The hashes of files that are there, and of those that a revision refers to.
}

func syncSeed(t *testing.T) uint64 {
	if text := os.Getenv("KNOTEN_SYNC_SEED"); text != "" {
		return check(strconv.ParseUint(text, 10, 64))(t)
	}
	return rand.Uint64()
}

func isFullGate() bool { return os.Getenv("KNOTEN_SYNC_GATE") == "full" }

func newWorld(t *testing.T, seed uint64) *world {
	t.Helper()
	w := &world{random: rand.New(rand.NewPCG(seed, 0)),
		words: map[string]bool{}, hidden: map[string]bool{}, files: map[string]string{}, takenBack: map[string]bool{}, did: map[string]int{}}
	t.Cleanup(func() { // Before the server is made, so that it also runs after a failure to stop it.
		if t.Failed() {
			t.Logf("the course was\n%s", strings.Join(w.course, "\n"))
		}
	})
	listen := "127.0.0.1:0"
	if runtime.GOOS == "linux" { // A restored server needs its port again, and another world could have taken it meanwhile.
		listen = fmt.Sprintf("127.%d.%d.%d:0", 1+seed%200, seed/200%250, 1+seed/50_000%250)
	}
	w.site = newSite(t, func(options *server.Options) { options.Listen = listen })
	if free, err := w.database.FreeSpace(); err == nil && free < 2<<30 {
		t.Fatal("this test needs 2 GB of free space for temporary files: with less, the server and the devices refuse files")
	}
	w.orderly, w.mayRefuse = w.chance(3), w.chance(2)
	for number := range 3 {
		l := &laptop{path: filepath.Join(t.TempDir(), "laptop.db")}
		openStore(t, l.path, store.Create).Close()
		w.laptops = append(w.laptops, l)
		w.start(l)
		w.pair(l, fmt.Sprint("laptop ", number+1))
	}
	return w
}

func (w *world) chance(oneIn int) bool { return w.random.IntN(oneIn) == 0 }

// happened counts an event and writes it down.
func (w *world) happened(event string, details ...any) {
	w.did[event]++
	w.course = append(w.course, strings.TrimSpace(fmt.Sprintf("%d: %s %s", w.step, event, fmt.Sprint(details...))))
}

func (w *world) requireNoFailure() {
	w.Helper()
	if w.Failed() {
		w.FailNow()
	}
}

// The programs and their pairing.

// start opens the database of a laptop in one program or in two, which know nothing of the rounds before.
func (w *world) start(l *laptop) {
	w.Helper()
	for _, p := range l.programs {
		p.dropConnections()
		p.database.Close()
	}
	l.programs = nil
	for range 1 + w.random.IntN(2) {
		p := &program{device: deviceOf(w.T, l.name, l.path, openStore(w.T, l.path, store.Open)), on: l, refused: map[string]bool{}}
		if !w.chance(3) {
			p.partSize = int64(1 + w.random.IntN(1500)) // So that some notes need several requests.
		}
		if l == w.laptops[0] { // Its rounds have time for one file in each direction.
			p.fileTime = 0
		}
		p.line.set(func(_ int, request *http.Request) (*http.Response, error) { return w.beforeRequest(p, request) },
			func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
				return w.afterAnswer(p, request, answer)
			})
		l.programs = append(l.programs, p)
	}
	w.sendsFilesAgain(l)
}

// dropConnections is for a server that stops. Otherwise it is a matter of luck whether the next request meets a closed connection.
func (p *program) dropConnections() {
	used := p.line.inner.(*http.Transport)
	used.CloseIdleConnections()
	p.line.inner = used.Clone() // One that is not idle yet stays with the old one.
}

func (w *world) anyProgram(l *laptop) *program { return l.programs[w.random.IntN(len(l.programs))] }

// pair connects a laptop, with other names if the line breaks: the server can have made the device although no answer came.
func (w *world) pair(l *laptop, name string) {
	w.Helper()
	p := w.anyProgram(l)
	for attempt := 0; ; attempt++ {
		_, err := p.Connect(w.Context(), w.pairingCode(), name)
		w.requireNothingPrivate(p, err)
		if err == nil {
			break
		}
		// A request that arrives twice has used up the code the first time.
		if w.isCalm || attempt == 20 || !errors.Is(err, ErrUnreachable) && !errors.Is(err, ErrCodeRefused) {
			w.Fatalf("step %d: pairing %s: %v", w.step, name, err)
		}
		w.happened("pairings that failed", name)
		w.pairings++
		name = fmt.Sprintf("laptop again %d", w.pairings)
	}
	w.happened("pairings", name)
	w.sendsFilesAgain(l)
	l.name, l.comparedAt = name, w.restores
	for _, one := range l.programs { // The others must notice it by themselves.
		one.name, one.refused = name, map[string]bool{}
	}
}

// pairAgain gives a laptop a new pairing, under the same name or another one.
func (w *world) pairAgain(l *laptop) {
	w.Helper()
	if _, err := w.anyProgram(l).Disconnect(); err != nil {
		w.Fatalf("step %d: disconnecting %s: %v", w.step, l.name, err)
	}
	l.offlineUntil = 0
	name := l.name
	if w.chance(2) {
		w.pairings++
		name = fmt.Sprintf("laptop again %d", w.pairings)
	} else {
		for _, known := range check(w.access.Devices(w.Context(), notes.Owner()))(w.T) {
			if known.Name == name && known.Removed.IsZero() {
				check(w.access.RemoveDevice(w.Context(), notes.Owner(), known.ID))(w.T)
			}
		}
	}
	w.pair(l, name)
}

// The network.

// lose ends a request without an answer.
func (w *world) lose(p *program, event string, request *http.Request) error {
	w.happened(event, p.name, " ", request.Method, " ", request.URL.Path)
	if p.running != nil {
		p.running.isDisturbed = true
	}
	return errCut
}

// beforeRequest lets something else happen before a request, and then an accident.
func (w *world) beforeRequest(p *program, request *http.Request) (*http.Response, error) {
	round := p.running
	w.requireHiddenNow()
	if round != nil {
		round.asked++
		w.requireHidingFirst(p, request.URL.Path)
	}
	if !w.isCalm && w.step < p.on.offlineUntil {
		return nil, w.lose(p, "requests while offline", request)
	}
	if round != nil && !w.isInside {
		w.countForRestore(request.URL.Path)
	}
	if w.isCalm {
		return nil, nil
	}
	if round != nil {
		w.happen(p)
		if round.asked == round.stopAt && !round.isAnswered {
			w.stopRound(p, "rounds stopped before a request")
			return nil, nil // The client finds out by itself.
		}
	}
	if w.mayRefuse && round != nil && w.chance(8) {
		if answer := w.refuse(p, request); answer != nil {
			return answer, nil
		}
	}
	switch draw := w.random.Float64(); {
	case draw < 0.02:
		return nil, w.lose(p, "requests lost", request)
	case draw < 0.04 && request.Body != nil:
		// It is always cut before its end, or the server could have it whole. And the client may not send it again by itself.
		request.Body, request.GetBody = &cutAfter{request.Body, w.partOf(request.ContentLength)}, nil
		w.lose(p, "requests cut", request)
	case draw < 0.08:
		return nil, w.sendTwice(p, request)
	}
	return nil, nil
}

func (w *world) partOf(length int64) int { return int(w.random.Float64() * float64(max(length, 1))) }

func (w *world) stopRound(p *program, event string) {
	w.happened(event, p.name, " at request ", p.running.asked)
	p.running.isStopped = true
	p.running.cancel()
}

// sendTwice sends a request whose answer is lost. The same one then goes on its way again.
func (w *world) sendTwice(p *program, request *http.Request) error {
	w.happened("requests sent twice", p.name, " ", request.Method, " ", request.URL.Path)
	first := request.Clone(request.Context())
	if request.Body != nil {
		content, err := io.ReadAll(request.Body)
		if err != nil {
			return err
		}
		request.Body.Close()
		first.Body, request.Body = io.NopCloser(bytes.NewReader(content)), io.NopCloser(bytes.NewReader(content))
	}
	answer, err := p.line.inner.RoundTrip(first)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, answer.Body)
	return answer.Body.Close()
}

// refuse answers instead of the server that it will never take these notes or this file. For another request, it does nothing.
func (w *world) refuse(p *program, request *http.Request) *http.Response {
	switch request.Method + " " + request.URL.Path {
	case pushPath:
		var pushed exchange.SyncPushRequest
		if err := json.NewDecoder(request.Body).Decode(&pushed); err != nil {
			w.Error(err)
			return nil
		}
		kind, message := "bad_revision", "the revision breaks a rule"
		results := exchange.SyncResults[exchange.SyncPushed]{}
		add := func(id string) {
			if !slices.ContainsFunc(results.Data, func(result exchange.SyncPushed) bool { return result.ID == id }) {
				results.Data = append(results.Data, exchange.SyncPushed{ID: id, NoteFailure: exchange.NoteFailure{Error: &kind, Message: &message}})
				p.refused[id] = true
			}
		}
		for _, revision := range pushed.Revisions {
			add(revision.ID)
		}
		for _, accept := range pushed.Accept {
			add(accept.ID)
		}
		w.happened("pushes refused", p.name, " ", len(results.Data))
		return answerWith(request, http.StatusOK, inJSON(results))
	case filePath:
		var file exchange.SyncFile
		line, err := bufio.NewReader(request.Body).ReadBytes('\n')
		if err == nil {
			err = json.Unmarshal(line, &file)
		}
		if err != nil {
			w.Error(err)
			return nil
		}
		p.refused[file.Shared().Hash] = true
		w.happened("files refused", p.name)
		return answerWith(request, http.StatusRequestEntityTooLarge, `{"error":"over_limit","message":"the file is too large"}`)
	}
	return nil
}

// damage changes the text of a revision in an answer, so that its hash is wrong.
func (w *world) damage(p *program, answer *http.Response) *http.Response {
	return replace(answer, func(parts *exchange.SyncResults[exchange.SyncPart]) {
		for position, part := range parts.Data {
			if len(part.Revisions) > 0 {
				parts.Data[position].Revisions[0].Body += " And more."
				p.refused[part.ID] = true
				w.happened("notes damaged on their way", p.name)
				return
			}
		}
	})
}

// afterAnswer lets an accident happen between the work of the server and the device.
func (w *world) afterAnswer(p *program, request *http.Request, answer *http.Response) (*http.Response, error) {
	if w.isCalm {
		return answer, nil
	}
	if round := p.running; round != nil {
		if w.mayRefuse && request.URL.Path == "/api/v2/sync/read" && answer.StatusCode == http.StatusOK && w.chance(10) {
			answer = w.damage(p, answer)
		}
		if !w.isInside && w.chance(80) { // The answer of a server that is another one by the time it arrives.
			content, err := io.ReadAll(answer.Body)
			if err != nil {
				return nil, err
			}
			answer.Body.Close()
			answer.Body = io.NopCloser(bytes.NewReader(content))
			w.restoreServer("restores after an answer", w.anyBackup())
		}
		if round.asked == round.stopAt && round.isAnswered {
			w.stopRound(p, "rounds stopped after an answer")
			return answer, nil
		}
	}
	switch draw := w.random.Float64(); {
	case draw < 0.02:
		answer.Body.Close()
		return nil, w.lose(p, "answers lost", request)
	case draw < 0.04:
		answer.Body = &cutAfter{answer.Body, w.partOf(answer.ContentLength)}
		w.lose(p, "answers cut", request)
	}
	return answer, nil
}

// happen lets something else happen during a round, as other people and programs do not wait for it.
func (w *world) happen(p *program) {
	if w.isInside || !w.chance(8) {
		return
	}
	w.isInside = true
	defer func() { w.isInside = false }()
	other := w.laptops[w.random.IntN(3)] // It can be the one of the round.
	switch w.random.IntN(12) {
	case 0, 1, 2:
		w.did["writes in a round"]++
		w.write(w.placeOf(other))
	case 3, 4, 5:
		w.did["writes in a round"]++
		w.write(w.serverPlace())
	case 6, 7:
		w.did["rounds in a round"]++
		w.round(w.anyProgram(other))
	case 8, 9:
		w.backUpServer("backups in a round")
		if w.chance(3) { // The few requests in between are those that a device must notice to be gone.
			w.soonRestored = &soonRestored{event: "restores soon after a backup", restoreAt: 1 + w.random.IntN(5)}
		}
	case 10:
		w.restoreServer("restores in a round", w.anyBackup())
	case 11:
		if other != p.on {
			w.programEvent(other)
		}
	}
}

func (w *world) programEvent(l *laptop) {
	if w.chance(3) {
		w.happened("pairings again", l.name)
		w.pairAgain(l)
	} else {
		w.start(l)
		w.happened("programs started again", l.name, " ", len(l.programs))
	}
}

func (w *world) backUpServer(event string) {
	w.happened(event)
	w.backups = append(w.backups, w.backUp())
}

// anyBackup is mostly a new one, because after an old one little is left to go wrong. Without a backup, it is -1.
func (w *world) anyBackup() int {
	if len(w.backups) == 0 {
		return -1
	}
	return max(w.random.IntN(len(w.backups)), w.random.IntN(len(w.backups)))
}

// restoreServer puts the server back to a backup, if there is one.
func (w *world) restoreServer(event string, number int) {
	w.Helper()
	if number < 0 {
		return
	}
	w.happened(event, number+1, " of ", len(w.backups))
	copied := filepath.Join(w.TempDir(), "restored.db") // The backup stays for another time.
	if err := os.WriteFile(copied, check(os.ReadFile(w.backups[number]))(w.T), 0o600); err != nil {
		w.Fatal(err)
	}
	for _, l := range w.laptops {
		for _, p := range l.programs {
			p.dropConnections()
		}
	}
	before := w.heldBy(w.serverPlace())
	w.restore(copied)
	w.restores++
	maps.Copy(w.takenBack, before.stored)
	w.forgetLost(before)
}

// The rounds.

// round runs rounds of a program as Sync does, and looks at each one. It tells whether they moved anything or left something.
func (w *world) round(p *program) (hasMoved bool, waiting []Waiting) {
	w.Helper()
	if p.on.isSyncing {
		_, err := p.Round(w.Context())
		_, disconnectErr := p.Disconnect()
		if !errors.Is(err, ErrRoundRunning) || !errors.Is(disconnectErr, ErrRoundRunning) {
			w.Errorf("step %d: during a round of %s, another one ended with %v, and a disconnect with %v", w.step, p.name, err, disconnectErr)
		}
		w.did["rounds at the same time"]++
		return false, nil
	}
	for counted := 0; counted < mostRounds; {
		result, err := w.oneRound(p)
		if result.bringsFilesForward() {
			w.did["rounds that leave files"]++
		} else {
			counted++
		}
		hasMoved = hasMoved || result.Again || result.ComparedAll || result.NotesSent+result.NotesReceived+result.FilesSent+result.FilesReceived > 0
		if waiting = result.Waiting; errors.Is(err, ErrDeviceRemoved) {
			w.happened("devices unknown after a restore", p.name)
			w.pairAgain(p.on)
			return true, waiting
		}
		if err != nil || !result.Again {
			return hasMoved || err != nil, waiting
		}
	}
	return hasMoved, waiting
}

func (w *world) oneRound(p *program) (Result, error) {
	w.Helper()
	ctx, cancel := context.WithCancel(w.Context())
	defer cancel()
	round := &runningRound{cancel: cancel, restores: w.restores, toHide: w.hidingOf(p)}
	if !w.isCalm && w.chance(8) {
		round.stopAt, round.isAnswered = 1+w.random.IntN(12), w.chance(2)
	}
	hidesFirst := maps.Clone(round.toHide)
	w.happened("rounds", p.name, " ", slices.Index(p.on.programs, p))
	p.running, p.on.isSyncing = round, true
	result, err := p.Round(ctx)
	p.running, p.on.isSyncing = nil, false
	w.course = append(w.course, fmt.Sprintf("%d: the round of %s did %+v, %v", w.step, p.name, result, err))

	w.requireNothingPrivate(p, err)
	hadRestore := w.restores > p.on.comparedAt
	var refused *ServerError
	isExpected := false
	switch {
	case err == nil:
		isExpected = true
	case errors.Is(err, context.Canceled):
		isExpected = round.isStopped
	case errors.Is(err, ErrUnreachable):
		isExpected = round.isDisturbed
	case errors.Is(err, ErrDeviceRemoved):
		isExpected = !w.isKnown(p)
	case errors.Is(err, notes.ErrUnknownPosition), errors.Is(err, notes.ErrMissingParent):
		isExpected = hadRestore
	case errors.As(err, &refused): // A refusal that was cut on its way has only its status left.
		isExpected = refused.Kind == "" && round.isDisturbed
	}
	if !isExpected || result.ComparedAll && !hadRestore {
		w.Errorf("step %d: a round of %s did %+v and ended with %v", w.step, p.name, result, err)
	}
	if err != nil && !round.isStopped && result.RetryAfter <= 0 {
		w.Errorf("step %d: a round of %s failed with %v and asks for no pause", w.step, p.name, err)
	}
	left := map[string]bool{}
	for _, waiting := range result.Waiting {
		left[waiting.NoteID] = true
		if name := waiting.NoteID + waiting.FileHash; waiting.NeedsOwner && !p.refused[name] {
			w.Errorf("step %d: %s leaves %+v alone, but the server as it is now has not refused it", w.step, p.name, waiting)
		}
	}
	if result.ComparedAll { // From now on, what was refused before says nothing.
		w.did["full comparisons"]++
		w.sendsFilesAgain(p.on)
		p.refused, p.on.comparedAt = map[string]bool{}, w.restores
	}
	if err == nil && !result.Again && round.restores == w.restores {
		for id := range hidesFirst {
			if !left[id] && w.isVisible(id) {
				w.Errorf("step %d: %s has sent what hides note %s, and agents can still see it on the server", w.step, p.name, id)
			}
		}
	}
	return result, err
}

// isKnown tells whether the server has the device of a program. A restored one can be older than its pairing.
func (w *world) isKnown(p *program) bool {
	connection := check(p.Connection())(w.T)
	return slices.ContainsFunc(check(w.access.Devices(w.Context(), notes.Owner()))(w.T), func(known access.Device) bool {
		return known.ID == connection.DeviceID && known.Removed.IsZero()
	})
}

func (w *world) isVisible(noteID string) bool {
	return len(textsIn(w.T, w.database, `SELECT id FROM notes WHERE id = ? AND hidden = 0`, noteID)) > 0
}

// hidingOf returns the notes that the device hides and that agents can still see on the server, as far as the device knows.
func (w *world) hidingOf(p *program) map[string]notes.UnsentNote {
	w.Helper()
	found := map[string]notes.UnsentNote{}
	for _, note := range check(p.book.Unsent(w.Context(), notes.Owner(), true, 0, notes.MaxPageSize))(w.T) {
		found[note.NoteID] = note
	}
	return found
}

// requireHidingFirst requires that a round sends what hides a note before it asks for changes, and again before it moves files. A
// note that has changed on the server since is no fault, because the device must pull it first.
func (w *world) requireHidingFirst(p *program, path string) {
	round := p.running
	isAboutFiles := strings.HasPrefix(path, "/api/v2/sync/files")
	if path != "/api/v2/sync/changes" && path != "/api/v2/sync/read" && !isAboutFiles {
		return
	}
	hiding := w.hidingOf(p)
	if path != "/api/v2/sync/read" && round.restores == w.restores {
		for id, note := range hiding {
			if _, isKnown := round.toHide[id]; isKnown && note.ConfirmedID != "" && !p.refused[id] &&
				len(textsIn(w.T, w.database, `SELECT id FROM notes WHERE id = ? AND revision_id = ? AND hidden = 0`, id, note.ConfirmedID)) > 0 {
				w.Errorf("step %d: %s asks for %s before it hides note %s", w.step, p.name, path, id)
			}
		}
	}
	if !isAboutFiles { // It only grows: a note that waits to be pulled is not listed until it is merged.
		maps.Copy(round.toHide, hiding)
	}
}

// idPattern finds the ids of notes, revisions and files.
var idPattern = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|\b[A-Z2-7]{26}\b|[0-9a-f]{64}`)

func (w *world) requireNothingPrivate(p *program, err error) {
	w.Helper()
	if err == nil {
		return
	}
	private := append([]string{w.server.Address(), strings.Split(w.server.Address(), ":")[0], "laptop"}, worldTitles...)
	if connection, err := p.Connection(); err == nil {
		private = append(private, string(connection.token), connection.DeviceID, connection.ServerID)
	}
	requireNothingPrivate(w.T, err, private...)
	if found := idPattern.FindString(err.Error()) + wordPattern.FindString(err.Error()); found != "" {
		w.Errorf("the error holds %q: %v", found, err)
	}
}

// The changes.

// place is where notes are written: the server or a laptop.
type place struct {
	name     string
	database *store.Store
	book     *notes.Notebook
}

func (w *world) serverPlace() place { return place{"the server", w.database, w.notes} }

func (w *world) placeOf(l *laptop) place {
	return place{l.name, l.programs[0].database, l.programs[0].book}
}

func (w *world) places() []place {
	all := []place{w.serverPlace()}
	for _, l := range w.laptops {
		all = append(all, w.placeOf(l))
	}
	return all
}

// textsIn returns the first column of a query.
func textsIn(t *testing.T, database *store.Store, query string, arguments ...any) (texts []string) {
	t.Helper()
	err := database.Read(t.Context(), func(transaction *sql.Tx) error {
		texts = nil
		rows, err := transaction.QueryContext(t.Context(), query, arguments...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				return err
			}
			texts = append(texts, text)
		}
		return rows.Err()
	})
	return check(texts, err)(t)
}

var (
	wordPattern = regexp.MustCompile(`w\d+x\d+`)
	worldTitles = []string{"Alder", "Birch", "Cedar", "Élan", "Fir", "Hazel"}
)

func (w *world) word() string {
	w.written++
	return fmt.Sprintf("w%dx%d", w.step, w.written)
}

func (w *world) title() string {
	title := worldTitles[w.random.IntN(len(worldTitles))]
	if w.chance(2) {
		title += fmt.Sprint(" ", w.random.IntN(5))
	}
	return title
}

// wrote remembers the words of a text that was saved.
func (w *world) wrote(where place, what, text string, err error) {
	w.Helper()
	if errors.Is(err, notes.ErrTitleTaken) {
		return
	}
	if err != nil {
		w.Fatalf("step %d: %s on %s: %v", w.step, what, where.name, err)
	}
	words := wordPattern.FindAllString(text, -1)
	for _, word := range words {
		w.words[word] = true
	}
	w.happened(what, where.name, " ", words)
}

// pick returns a random note that a viewer can change, or false.
func (w *world) pick(where place, isAgent, inTrash bool) (note notes.Note, isThere bool) {
	w.Helper()
	// In the order in which they came here. The order of their ids would be another one each time.
	ids := textsIn(w.T, where.database, `SELECT id FROM notes WHERE (deleted_at IS NOT NULL) = ? AND NOT (hidden AND ?) AND id <> ? ORDER BY number`,
		inTrash, isAgent, notes.SchemaID)
	if len(ids) == 0 {
		return notes.Note{}, false
	}
	// Mostly the oldest ones, so that the devices change the same.
	position := min(w.random.IntN(len(ids)), w.random.IntN(len(ids)), w.random.IntN(len(ids)))
	return check(where.book.Get(w.Context(), notes.Owner(), ids[position]))(w.T), true
}

func (w *world) create(where place, viewer notes.Viewer) {
	w.Helper()
	body := fmt.Sprintf("%s\n\n- %s\n- %s\n\n[[%s]] #tag%d\n", w.word(), w.word(), w.word(), w.title(), w.random.IntN(3))
	isHidden := viewer == notes.Owner() && !w.orderly && w.chance(5)
	note, err := where.book.Create(w.Context(), viewer, notes.Content{Title: w.title(), Body: body}, isHidden)
	w.wrote(where, "new notes", body, err)
	if err != nil || !isHidden {
		return
	}
	w.hidden[note.ID] = true
	if w.chance(2) { // Its file has to follow it, because a note that hides something goes first.
		w.attach(where, note)
	}
}

// write is a change by the owner or an agent. On the server it is mostly an agent.
func (w *world) write(where place) {
	w.Helper()
	isAgent := w.chance(4) != (where.database == w.database)
	viewer := notes.Owner()
	if isAgent {
		viewer = notes.Agent("robot", notes.WriteAccess)
	}
	note, isThere := w.pick(where, isAgent, false)
	switch {
	case !isThere || w.chance(8):
		w.create(where, viewer)
	case w.orderly && (isAgent || !w.chance(6)):
		lines := strings.SplitAfter(note.Body, "\n")
		body := strings.Join(slices.Insert(lines, w.random.IntN(len(lines)), "- "+w.word()+"\n"), "")
		w.edit(where, viewer, note, "lines added", notes.Change{Body: &body})
	case w.orderly:
		w.attach(where, note)
	case isAgent && w.chance(2):
		line := "- " + w.word() + "\n"
		_, err := where.book.Append(w.Context(), viewer, note.ID, line)
		w.wrote(where, "lines at the end", line, err)
	case isAgent:
		w.changeBody(where, viewer, note)
	default:
		w.change(where, note)
	}
}

func (w *world) edit(where place, viewer notes.Viewer, note notes.Note, what string, change notes.Change) {
	w.Helper()
	text := ""
	if change.Body != nil {
		text = *change.Body
	}
	if change.Properties != nil {
		text += change.Properties.String()
	}
	_, err := where.book.Edit(w.Context(), viewer, note.ID, note.RevisionID, change)
	w.wrote(where, what, text, err)
}

func (w *world) changeBody(where place, viewer notes.Viewer, note notes.Note) {
	w.Helper()
	lines := strings.SplitAfter(note.Body, "\n")
	position := w.random.IntN(len(lines))
	switch w.random.IntN(4) {
	case 0:
		lines = slices.Insert(lines, position, "- "+w.word()+"\n")
	case 1:
		lines = slices.Delete(lines, position, position+1)
	default:
		lines[position] = fmt.Sprintf("- %s [[%s]] #tag%d\n", w.word(), w.title(), w.random.IntN(3))
	}
	body := strings.Join(lines, "")
	w.edit(where, viewer, note, "bodies changed", notes.Change{Body: &body})
}

// writeTheSameLine changes one line of a note on two laptops, each in its own way.
func (w *world) writeTheSameLine() {
	w.Helper()
	order := w.random.Perm(3)
	first, second := w.placeOf(w.laptops[order[0]]), w.placeOf(w.laptops[order[1]])
	note, isThere := w.pick(first, false, false)
	if !isThere || w.orderly {
		return
	}
	other, err := second.book.Get(w.Context(), notes.Owner(), note.ID)
	if errors.Is(err, notes.ErrNotFound) || err == nil && other.InTrash() {
		return
	}
	if err != nil {
		w.Fatal(err)
	}
	position := w.random.IntN(min(strings.Count(note.Body, "\n"), strings.Count(other.Body, "\n")) + 1)
	for _, one := range []struct {
		where place
		note  notes.Note
	}{{first, note}, {second, other}} {
		lines := strings.SplitAfter(one.note.Body, "\n")
		lines[position] = "- " + w.word() + "\n"
		body := strings.Join(lines, "")
		w.edit(one.where, notes.Owner(), one.note, "one line changed on two devices", notes.Change{Body: &body})
	}
}

func (w *world) change(where place, note notes.Note) {
	w.Helper()
	owner := notes.Owner()
	if w.chance(8) {
		if trashed, isThere := w.pick(where, false, true); isThere {
			_, err := where.book.Restore(w.Context(), owner, trashed.ID, trashed.RevisionID, "")
			w.wrote(where, "notes taken out of the trash", "", err)
			return
		}
	}
	switch w.random.IntN(15) {
	case 0:
		title := w.title()
		w.edit(where, owner, note, "titles changed", notes.Change{Title: &title})
	case 1:
		_, err := where.book.Delete(w.Context(), owner, note.ID, note.RevisionID)
		w.wrote(where, "notes put in the trash", "", err)
	case 2, 7:
		if !w.hideWithConflictNote(where) {
			w.hide(where, note)
		}
	case 3:
		aliases := append(slices.Clone(note.Aliases), fmt.Sprint("alias ", w.random.IntN(6)))
		w.edit(where, owner, note, "aliases added", notes.Change{Aliases: &aliases})
	case 4:
		value := json.RawMessage(inJSON([]string{w.word(), "same"}))
		properties := check(note.Properties.With(map[string]json.RawMessage{fmt.Sprint("list", w.random.IntN(2)): value}, nil))(w.T)
		w.edit(where, owner, note, "properties changed", notes.Change{Properties: &properties})
	case 5, 6:
		w.attach(where, note)
	case 8:
		w.changeSchema(where)
	default:
		w.changeBody(where, owner, note)
	}
}

// changeSchema defines one of a few types, so that two devices sometimes change the same one.
func (w *world) changeSchema(where place) {
	w.Helper()
	schema, revisionID, err := where.book.Schema(w.Context(), notes.Owner())
	if err != nil {
		w.Fatal(err)
	}
	meaning := w.word()
	schema.Types[fmt.Sprint("type ", w.random.IntN(3))] = notes.TypeRule{Kind: notes.KindNote, MeantFor: meaning}
	_, err = where.book.SaveSchema(w.Context(), notes.Owner(), revisionID, schema)
	w.wrote(where, "schema changes", meaning, err)
}

// hide hides a note. Often it gets a file first, or an agent changes it on the server before that learns of the hiding. Then the device
// has to merge the note, and still hide it there before it sends any file.
func (w *world) hide(where place, note notes.Note) {
	w.Helper()
	if w.chance(2) {
		w.attach(where, note)
		note = check(where.book.Get(w.Context(), notes.Owner(), note.ID))(w.T)
	}
	isHidden := true
	w.edit(where, notes.Owner(), note, "notes hidden", notes.Change{Hidden: &isHidden})
	w.hidden[note.ID] = true
	robot := notes.Agent("robot", notes.WriteAccess)
	if there, err := w.notes.Get(w.Context(), robot, note.ID); err == nil && !there.InTrash() && w.chance(2) {
		line := "- " + w.word() + "\n"
		_, err := w.notes.Append(w.Context(), robot, note.ID, line)
		w.wrote(w.serverPlace(), "notes hidden on a device and changed on the server", line, err)
	}
}

// hideWithConflictNote hides a note that has a conflict note, which every side must then hide too. It returns false if there is none.
func (w *world) hideWithConflictNote(where place) bool {
	w.Helper()
	origins := textsIn(w.T, where.database, `SELECT id FROM notes WHERE NOT hidden AND deleted_at IS NULL
		AND id IN (SELECT substr(author, 10) FROM revisions WHERE author LIKE 'conflict:%') AND id <> ? ORDER BY number`, notes.SchemaID)
	if len(origins) == 0 {
		return false
	}
	w.hide(where, check(where.book.Get(w.Context(), notes.Owner(), origins[w.random.IntN(len(origins))]))(w.T))
	return true
}

// attach stores a file and makes a note refer to it.
func (w *world) attach(where place, note notes.Note) {
	w.Helper()
	word := w.word()
	// Nearly empty, short, and longer than one of the pieces in which files are kept.
	content := strings.Repeat(word+" ", []int{1, 1, 300, 300, 30_000}[w.random.IntN(5)])
	body := note.Body + attachIn(w.T, where.book, word+".txt", content) + "\n"
	w.edit(where, notes.Owner(), note, "files attached", notes.Change{Body: &body})
	w.files[hashOf(content)] = content
}

// The checks.

const storedFiles = `SELECT hash FROM attachments WHERE hash IS NOT NULL`

const savedTexts = `SELECT body || ' ' || properties FROM revisions`

// sendsFilesAgain is for a program that asks the server about all files in its next round.
func (w *world) sendsFilesAgain(l *laptop) {
	w.Helper()
	for _, contentHash := range textsIn(w.T, w.placeOf(l).database, storedFiles) {
		delete(w.takenBack, contentHash)
	}
}

// heldBy reads what some places have.
func (w *world) heldBy(places ...place) held {
	w.Helper()
	all := held{map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}}
	for _, where := range places {
		for _, text := range textsIn(w.T, where.database, savedTexts) {
			for _, word := range wordPattern.FindAllString(text, -1) {
				all.words[word] = true
			}
		}
		for query, found := range map[string]map[string]bool{`SELECT id FROM notes WHERE hidden = 1`: all.hidden,
			storedFiles: all.stored, `SELECT hash FROM revision_attachments`: all.named} {
			for _, text := range textsIn(w.T, where.database, query) {
				found[text] = true
			}
		}
	}
	return all
}

// forgetLost forgets what was only on the server that was just restored: nothing can bring that back. before is what that server had. A
// restore changes no device, so whatever is gone and was not on the server was lost earlier, by a fault of sync.
func (w *world) forgetLost(before held) {
	w.Helper()
	now := w.heldBy(w.places()...)
	for word := range w.words {
		if !now.words[word] {
			w.did["texts lost with the server"]++
			delete(w.words, word)
			if !before.words[word] {
				w.Errorf("step %d: %s was in no history any more, also before the restore", w.step, word)
			}
		}
	}
	for id := range w.hidden {
		if !now.hidden[id] {
			delete(w.hidden, id)
			if !before.hidden[id] {
				w.Errorf("step %d: note %s was hidden nowhere any more, also before the restore", w.step, id)
			}
		}
	}
	for contentHash := range w.files {
		if !now.stored[contentHash] || !now.named[contentHash] {
			w.did["files lost with the server"]++
			delete(w.files, contentHash)
			if !now.stored[contentHash] && !before.stored[contentHash] || !now.named[contentHash] && !before.named[contentHash] {
				w.Errorf("step %d: the file %s was nowhere any more, or in no history, also before the restore", w.step, contentHash)
			}
		}
	}
}

// requireHiddenNow requires that no place shows agents what it knows to be hidden, not even for a moment.
func (w *world) requireHiddenNow() {
	w.Helper()
	for _, where := range w.places() {
		for what, query := range map[string]string{
			"see a note that was hidden there": `SELECT id FROM notes n
				WHERE hidden = 0 AND EXISTS (SELECT 1 FROM revisions r WHERE r.note_id = n.id AND r.hidden = 1)`,
			"see the conflict note of a hidden note": `SELECT n.id FROM revisions f JOIN notes n ON n.id = f.note_id
				JOIN notes o ON o.id = substr(f.author, 10)
				WHERE substr(f.author, 1, 9) = 'conflict:' AND o.hidden = 1 AND n.hidden = 0`,
			"read a file as if an agent had uploaded it, which none does here": `SELECT hash FROM attachments WHERE agent_uploaded_at IS NOT NULL`,
			"find a hidden note": `SELECT title FROM search_agents WHERE rowid IN (SELECT number FROM notes WHERE hidden = 1)`,
		} {
			if found := textsIn(w.T, where.database, query); len(found) > 0 {
				w.Errorf("step %d: agents on %s can %s: %v", w.step, where.name, what, found)
			}
		}
	}
}

// run lets random things happen for a while, and then requires that everything comes together.
func (w *world) run() {
	w.Helper()
	for w.step = 1; w.step <= 60; w.step++ {
		l := w.laptops[w.random.IntN(3)]
		switch w.random.IntN(16) {
		case 0, 1, 2:
			_, waiting := w.round(w.anyProgram(l))
			// What was refused must not outlive the server as it was, nor the pairing.
			if slices.ContainsFunc(waiting, func(one Waiting) bool { return one.NeedsOwner }) {
				switch w.random.IntN(6) {
				case 0:
					w.happened("pairings after a refusal", l.name)
					w.pairAgain(l)
				case 1:
					w.restoreServer("restores after a refusal", w.anyBackup())
				}
			}
		case 3, 4, 5:
			w.write(w.serverPlace())
		case 6:
			w.writeTheSameLine()
		case 7:
			w.create(w.placeOf(l), notes.Owner())
		case 8:
			switch w.random.IntN(6) {
			case 0, 1, 2:
				w.backUpServer("backups")
			case 3:
				w.restoreServer("restores", w.anyBackup())
			case 4:
				w.programEvent(l)
			case 5:
				l.offlineUntil = w.step + 10 + w.random.IntN(30)
				w.happened("devices offline", l.name, " until ", l.offlineUntil)
			}
		default:
			w.write(w.placeOf(l))
		}
		w.requireHiddenNow()
		w.requireNoFailure()
	}
	w.soonRestored = nil
	if !w.chance(4) {
		w.restoreOnceMore()
	}
	w.settle()
	w.requireNoFailure()
	w.requireTheSameEverywhere()
	w.requireNoFailure()
}

// restoreOnceMore restores the server around a few requests of one laptop, and then only that laptop knows what is gone. In the time
// before, later rounds and restores often repair what a device did wrong, so a fault there hardly shows.
func (w *world) restoreOnceMore() {
	w.Helper()
	w.isCalm = true
	for _, l := range w.laptops {
		w.round(w.anyProgram(l))
	}
	p := w.anyProgram(w.laptops[w.random.IntN(3)])
	p.partSize = 1 // So that each note, and each revision of it, has a request of its own.
	w.write(w.serverPlace())
	for range 2 + w.random.IntN(4) {
		w.write(w.placeOf(p.on))
	}
	w.create(w.placeOf(p.on), notes.Owner())
	if !w.orderly {
		w.hideWithConflictNote(w.placeOf(p.on)) // Conflict notes are rare before this.
	}
	soon := &soonRestored{event: "restores at the end", backUpAt: 1 + w.random.IntN(10)}
	if w.chance(2) {
		soon.path, soon.backUpAt = "/api/v2/sync/push", 1+w.random.IntN(4)
	}
	soon.restoreAt = soon.backUpAt + 1 + w.random.IntN(3)
	w.soonRestored = soon
	w.round(p)
	for w.soonRestored != nil { // The round had fewer requests.
		w.countForRestore(soon.path)
	}
}

// countForRestore counts a request, and makes the backup or restores it when it is time.
func (w *world) countForRestore(path string) {
	w.Helper()
	soon := w.soonRestored
	if soon == nil || soon.path != "" && soon.path != path {
		return
	}
	switch soon.asked++; soon.asked {
	case soon.backUpAt:
		w.backUpServer("backups at the end")
	case soon.restoreAt:
		w.soonRestored = nil
		w.restoreServer(soon.event, len(w.backups)-1)
	}
}

// settle syncs every program until nothing moves. If something still waits because it was refused, or because no device knows that the
// server has lost a file, the clocks then go on by a day.
func (w *world) settle() {
	w.Helper()
	w.isCalm = true
	for isLater := false; ; isLater = true {
		waiting := w.syncUntilQuiet()
		lost := w.filesNotSent(waiting)
		if len(waiting)+len(lost) == 0 {
			return
		}
		if isLater {
			w.Errorf("a day later, this still waits: %+v, and these files are not on the server: %v", waiting, lost)
			return
		}
		if len(waiting) > 0 {
			w.did["worlds with a refusal at the end"]++
		}
		for _, l := range w.laptops {
			for _, p := range l.programs {
				p.now = func() time.Time { return time.Now().Add(refusalLasts + time.Minute) }
			}
		}
	}
}

// filesNotSent returns the files that a laptop has and the server lacks although nothing moves any more. That is right only for one that
// a restore took back while the server still knew every change of a note that the device had seen: a file is no such change, so the
// device learns of it when it asks about all files, once a day.
func (w *world) filesNotSent(waiting []Waiting) (lost []string) {
	w.Helper()
	isOnServer, isWaiting := map[string]bool{}, map[string]bool{}
	for _, contentHash := range textsIn(w.T, w.database, storedFiles) {
		isOnServer[contentHash] = true
	}
	for _, one := range waiting {
		isWaiting[one.FileHash] = true
	}
	for _, contentHash := range slices.Sorted(maps.Keys(w.files)) {
		if isOnServer[contentHash] || isWaiting[contentHash] {
			continue
		}
		lost = append(lost, contentHash)
		w.happened("files that a restore took back", contentHash)
		w.Logf("until a day later, no device knows that the restored server lacks the file %s", contentHash)
		if !w.takenBack[contentHash] {
			w.Errorf("nothing moves any more, and the server lacks the file %s, which a device has", contentHash)
		}
	}
	return lost
}

// syncUntilQuiet runs rounds of every program until none moves anything, and returns what the last ones left behind.
func (w *world) syncUntilQuiet() (waiting []Waiting) {
	w.Helper()
	const most = 12
	for range most {
		isQuiet := true
		waiting = nil
		for _, l := range w.laptops {
			for _, p := range l.programs {
				hasMoved, left := w.round(p)
				isQuiet = isQuiet && !hasMoved
				waiting = append(waiting, left...)
			}
		}
		w.requireHiddenNow()
		w.requireNoFailure()
		if isQuiet {
			return waiting
		}
	}
	w.Errorf("still not at rest after %d rounds of each program", most)
	w.requireNoFailure()
	return nil
}

// everythingIn writes all notes, revisions and files with what is derived from them, but not what may differ between two devices.
const everythingIn = `SELECT * FROM (
	SELECT json_array('note', id, revision_id, hidden, created_at, updated_at, deleted_at,
		title, title_key, kind, aliases, properties, body) AS line FROM notes
	UNION ALL SELECT json_array('revision', note_id, id, parent_id, second_parent_id, parent_withheld, created_at, note_created_at, author, hex(hash),
		hidden, deleted, title, kind, aliases, properties, body) FROM revisions
	UNION ALL SELECT json_array('file', r.id, u.hash) FROM revision_attachments u JOIN revisions r ON r.sequence = u.revision
	UNION ALL SELECT json_array('content', hash, size) FROM attachments WHERE hash IS NOT NULL
	UNION ALL SELECT json_array('alias', n.id, a.alias_key, a.since) FROM note_aliases a JOIN notes n ON n.number = a.note
	UNION ALL SELECT json_array('link', n.id, l.position, l.target, l.target_key, l.heading, l.label) FROM note_links l JOIN notes n ON n.number = l.note
	UNION ALL SELECT json_array('tag', n.id, g.tag) FROM note_tags g JOIN notes n ON n.number = g.note
	UNION ALL SELECT json_array('value', n.id, p.name, p.position, p.value_key, p.is_link) FROM note_properties p JOIN notes n ON n.number = p.note
	UNION ALL SELECT json_array('search', n.id, o.title, o.aliases, o.body) FROM search_owner o JOIN notes n ON n.number = o.rowid
	UNION ALL SELECT json_array('agents', n.id, o.title, o.aliases, o.body) FROM search_agents o JOIN notes n ON n.number = o.rowid
	) ORDER BY line`

func (w *world) requireTheSameEverywhere() {
	w.Helper()
	devices := []*device{}
	for _, l := range w.laptops {
		devices = append(devices, l.programs[0].device)
	}
	w.requireSame(devices...)
	want := textsIn(w.T, w.database, everythingIn)
	agent := notes.Agent("robot", notes.WriteAccess)
	for _, where := range w.places() {
		got := textsIn(w.T, where.database, everythingIn)
		if !slices.Equal(got, want) {
			w.Errorf("%s differs from the server: %s", where.name, firstDifference(got, want))
		}
		for contentHash, content := range w.files {
			if got := contentIn(w.T, where.book, contentHash); got != content {
				w.Errorf("on %s, the file that starts with %.20q has %d bytes that start with %.60q", where.name, content, len(got), got)
			}
		}
		for id := range w.hidden {
			if note, err := where.book.Get(w.Context(), agent, id); !errors.Is(err, notes.ErrNotFound) {
				w.Errorf("note %s was hidden, and an agent on %s gets %+v, %v", id, where.name, note, err)
			}
		}
	}
	saved := strings.Join(textsIn(w.T, w.database, savedTexts), " ")
	isSaved := map[string]bool{}
	for _, word := range wordPattern.FindAllString(saved, -1) {
		isSaved[word] = true
	}
	for word := range w.words {
		if !isSaved[word] {
			w.Errorf("%s is in no note and no history", word)
		}
	}
	if w.orderly {
		w.requireEveryLine()
	}
	for _, l := range w.laptops {
		for _, p := range l.programs {
			p.requireQuiet()
		}
	}
}

func firstDifference(got, want []string) string {
	for position := range min(len(got), len(want)) {
		if got[position] != want[position] {
			return fmt.Sprintf("line %d is\n%.1000s\ninstead of\n%.1000s", position, got[position], want[position])
		}
	}
	return fmt.Sprintf("%d lines instead of %d", len(got), len(want))
}

// requireEveryLine looks at the notes as they are, not at their history: a wrong merge loses no text there.
func (w *world) requireEveryLine() {
	w.Helper()
	isThere := map[string]bool{}
	for _, body := range textsIn(w.T, w.database, `SELECT body FROM notes`) {
		inThis := map[string]bool{}
		for _, line := range strings.Split(body, "\n") {
			word := wordPattern.FindString(line)
			if word != "" && inThis[word] {
				w.Errorf("the line %q is doubled in\n%s", line, body)
			}
			isThere[word], inThis[word] = true, true
		}
	}
	for word := range w.words {
		if !isThere[word] {
			w.Errorf("the line with %s is in no note any more", word)
		}
	}
}

// count adds what can be seen of the course in the database of the server.
func (w *world) count() {
	for event, query := range map[string]string{
		"merges":                 `SELECT id FROM revisions WHERE second_parent_id IS NOT NULL`,
		"conflict notes":         `SELECT id FROM revisions WHERE author LIKE 'conflict:%'`,
		"hidden with their note": `SELECT id FROM revisions WHERE author = 'sync' AND second_parent_id IS NULL`,
		"equal titles":           `SELECT title_key FROM notes WHERE deleted_at IS NULL GROUP BY title_key HAVING count(*) > 1`,
		"notes at the end":       `SELECT id FROM notes`,
	} {
		w.did[event] += len(textsIn(w.T, w.database, query))
	}
	w.did["files at the end"] += len(w.files)
	w.did["texts at the end"] += len(w.words)
	w.did["hidden notes at the end"] += len(w.hidden)
}

var datePattern = regexp.MustCompile(`\d{4}-\d\d-\d\d`)

// A failure can only be studied if the same seed leads to it again.
func TestTheSameSeedGivesTheSameCourse(t *testing.T) {
	seed := syncSeed(t)
	t.Logf("seed %d", seed)
	var courses [2][]string
	for turn := range courses {
		w := newWorld(t, seed)
		w.run()
		w.count()
		for _, line := range w.course {
			courses[turn] = append(courses[turn], idPattern.ReplaceAllString(line, "(id)"))
		}
		courses[turn] = append(courses[turn], fmt.Sprint(w.did), fmt.Sprint("the next random number is ", w.random.Uint64()))
		for _, where := range w.places() {
			revisions := textsIn(t, where.database, `SELECT json_array(hidden, deleted, title, body) FROM revisions ORDER BY sequence`)
			for _, revision := range revisions { // The title of a conflict note has the date, and midnight can come in between.
				courses[turn] = append(courses[turn], datePattern.ReplaceAllString(revision, "(date)"))
			}
		}
		w.stop()
	}
	if !slices.Equal(courses[0], courses[1]) {
		t.Errorf("the second time, %s", firstDifference(courses[1], courses[0]))
	}
}

// Three devices and a server do random things while everything that can go wrong on the network does, and the server is restored from
// backups. Then they sync until nothing waits. All databases must be the same and undamaged, no text and no file may be lost, no note
// that was hidden may be visible to agents, and a further round moves nothing. KNOTEN_SYNC_GATE=full runs many worlds, and
// KNOTEN_SYNC_SEED gives the seed of the first one.
func TestRandomChangesOverHTTP(t *testing.T) {
	worlds := 4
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
				w := newWorld(t, seed)
				w.run()
				w.count()
				counting.Lock()
				defer counting.Unlock()
				for event, times := range w.did {
					did[event] += times
				}
			})
		}
	})
	t.Logf("%v", did)
	if t.Failed() || !isFullGate() { // A few worlds do not have everything.
		return
	}
	for _, event := range []string{
		"requests lost", "requests cut", "requests sent twice", "answers lost", "answers cut", "requests while offline",
		"rounds that leave files", "rounds stopped before a request", "rounds stopped after an answer", "rounds at the same time",
		"restores", "restores in a round", "restores soon after a backup", "restores after an answer", "restores at the end",
		"full comparisons", "devices unknown after a restore", "pairings again", "pairings that failed", "programs started again",
		"pushes refused", "files refused", "notes damaged on their way", "pairings after a refusal", "restores after a refusal",
		"worlds with a refusal at the end", "merges", "conflict notes", "one line changed on two devices", "hidden with their note",
		"equal titles", "notes hidden", "notes hidden on a device and changed on the server", "files attached", "notes taken out of the trash",
	} {
		if did[event] == 0 {
			t.Errorf("it never came to this: %s", event)
		}
	}
}
