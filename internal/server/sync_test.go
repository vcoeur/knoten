package server

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// syncDevice is a device with a database of its own, which reaches the server only over HTTP.
type syncDevice struct {
	*testing.T
	*notes.Notebook
	server   *running
	name     string
	login    header
	partSize int64 // Of what it sends in one request.
	// calls counts the requests, by the last part of their address.
	calls map[string]int
	// filesSentUntil is the change up to which every file is on the server, or 0 to ask about the files of all notes.
	filesSentUntil int64
	unsentFiles    map[string]string // Why, by hash.
	filePage       int
	// disturb is called between the steps of a round. An error ends the round there.
	disturb func() error
}

func (r *running) syncDevice(name string) *syncDevice {
	r.Helper()
	database := openStore(r.T, filepath.Join(r.TempDir(), "device.db"), store.Key{}, store.Create)
	notebook, err := notes.New(r.Context(), database)
	if err != nil {
		r.Fatal(err)
	}
	return &syncDevice{r.T, notebook, r, name, r.device(name), 1 << 20, map[string]int{}, 0, map[string]string{}, notes.MaxPageSize, func() error { return nil }}
}

func check[T any](t *testing.T, value T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return value
}

var errOfKind = map[string]error{"unknown_position": notes.ErrUnknownPosition, "missing_parent": notes.ErrMissingParent, "outdated": notes.ErrOutdated,
	"bad_revision": notes.ErrBadRevision, "over_limit": notes.ErrTooLong, "waiting_full": notes.ErrWaitingFull, "changed_meanwhile": notes.ErrChangedMeanwhile, "not_found": notes.ErrNotFound}

// errorOf returns the error of a kind, as a device must tell them apart.
func (d *syncDevice) errorOf(kind string) error {
	if errOfKind[kind] == nil {
		return fmt.Errorf("the server says %q", kind)
	}
	return errOfKind[kind]
}

// call sends one request, and returns the error that the whole answer has.
func (d *syncDevice) call(method, path string, body, answer any) error {
	d.Helper()
	text := ""
	if body != nil {
		text = inJSON(body)
	}
	name, _, _ := strings.Cut(path, "?")
	d.calls[name]++
	got := d.server.ask(method, "/api/v2/sync/"+path, text, d.login)
	if got.status != http.StatusOK {
		return d.errorOf(got.text("error"))
	}
	return json.Unmarshal([]byte(got.body), answer)
}

func (d *syncDevice) state() notes.SyncState {
	d.Helper()
	state, err := d.SyncState(d.Context(), notes.Owner())
	return check(d.T, state, err)
}

func (d *syncDevice) proof() *exchange.Position {
	proof := exchange.Position(d.state().Proof)
	return &proof
}

func positionText(position notes.Position) string {
	text, _ := exchange.Position(position).MarshalText()
	return string(text)
}

// sync runs rounds until nothing is left to do.
func (d *syncDevice) sync() {
	d.Helper()
	for range 5 {
		isDone, err := d.round()
		if err != nil {
			d.Fatalf("sync of %s: %v", d.name, err)
		}
		if isDone {
			return
		}
	}
	d.Fatalf("%s is never done", d.name)
}

func (d *syncDevice) round() (isDone bool, err error) {
	compare := func(err error) (bool, error) {
		if errors.Is(err, notes.ErrUnknownPosition) || errors.Is(err, notes.ErrMissingParent) {
			d.filesSentUntil = 0
			return false, d.CompareAll(d.Context(), notes.Owner())
		}
		return false, err
	}
	if _, err := d.sendAll(true); err != nil {
		return compare(err)
	}
	if err := d.takeAllChanges(); err != nil {
		return compare(err)
	}
	wanted, err := d.Wanted(d.Context(), notes.Owner(), 0, mostSyncNotes)
	check(d.T, wanted, err)
	if err := d.pull(wanted); err != nil {
		return compare(err)
	}
	isDone = true
	for _, hiding := range []bool{true, false} {
		if !hiding { // What hides a note waits for no file.
			if err := d.sendFiles(); err != nil {
				return false, err
			}
		}
		isSent, err := d.sendAll(hiding)
		if err != nil {
			return compare(err)
		}
		isDone = isDone && isSent
	}
	return isDone, d.fetchFiles()
}

func (d *syncDevice) takeAllChanges() error {
	for {
		if err := d.disturb(); err != nil {
			return err
		}
		state := d.state()
		query := url.Values{"after": {positionText(state.Read)}, "proof": {positionText(state.Proof)}, "limit": {"3"}}
		var page exchange.SyncChanges
		if err := d.call("GET", "changes?"+query.Encode(), nil, &page); err != nil {
			return err
		}
		list := notes.ChangeList{Last: notes.Position(page.Last), Newest: notes.Position(page.Newest), More: page.More}
		for _, changed := range page.Data {
			list.Notes = append(list.Notes, notes.ChangedNote{NoteID: changed.ID, RevisionID: changed.Revision, Number: changed.Number})
		}
		if err := d.TakeChanges(d.Context(), notes.Owner(), state.Read, list); err != nil {
			return err
		}
		if !page.More {
			return nil
		}
	}
}

// pull asks for all wanted notes at once, and again for what was not in the answer.
func (d *syncDevice) pull(wanted []notes.WantedNote) error {
	for len(wanted) > 0 {
		if err := d.disturb(); err != nil {
			return err
		}
		request := exchange.SyncReadRequest{Proof: d.proof()}
		for _, note := range wanted {
			request.Notes = append(request.Notes, exchange.SyncReadNote{ID: note.NoteID, Have: note.Have, After: note.After})
		}
		var answer exchange.SyncResults[exchange.SyncPart]
		if err := d.call("POST", "read", request, &answer); err != nil {
			return err
		}
		if len(answer.Data) == 0 {
			return errors.New("the answer has no note")
		}
		left := wanted[len(answer.Data):]
		for position, part := range answer.Data {
			note, newest := wanted[position], notes.Position(part.Newest)
			if part.ID != note.NoteID {
				return errors.New("the answer has other notes")
			}
			if part.Error != nil {
				if err := d.SetProblem(d.Context(), notes.Owner(), note, d.errorOf(*part.Error), newest); err != nil {
					return err
				}
				continue
			}
			received := []notes.SharedRevision{}
			for _, revision := range part.Revisions {
				shared, err := revision.Shared()
				received = append(received, check(d.T, shared, err))
			}
			if problems, err := d.Receive(d.Context(), notes.Owner(), "", received, notes.Position{}); err != nil || len(problems) > 0 {
				return fmt.Errorf("the device refuses %v, %w", problems, err)
			}
			if part.More {
				note.After = received[len(received)-1].ID
				left = append(left, note)
				continue
			}
			if _, err := d.Merge(d.Context(), notes.Owner(), note, *part.Head, d.name, newest); err != nil {
				return err
			}
		}
		wanted = left
	}
	return nil
}

func (d *syncDevice) sendAll(hiding bool) (isSent bool, err error) {
	unsent, err := d.Unsent(d.Context(), notes.Owner(), hiding, 0, mostSyncNotes)
	check(d.T, unsent, err)
	isSent = true
	for _, note := range unsent {
		err := d.send(note)
		if errors.Is(err, notes.ErrOutdated) {
			isSent = false
		} else if err != nil {
			return false, err
		}
	}
	return isSent, nil
}

// send sends a note in as many requests as it needs. The last one also asks to accept it.
func (d *syncDevice) send(note notes.UnsentNote) error {
	for after := ""; ; {
		if err := d.disturb(); err != nil {
			return err
		}
		part, err := d.RevisionsAfter(d.Context(), notes.Owner(), note.NoteID, []string{note.ConfirmedID}, after, notes.Position{}, d.partSize)
		check(d.T, part, err)
		request := exchange.SyncPushRequest{Proof: d.proof(), Revisions: exchange.ListOf(part.Revisions, exchange.NewSyncRevision).Data}
		if !part.More {
			request.Accept = []exchange.SyncAccept{{ID: note.NoteID, Revision: part.Head}}
		}
		result, err := d.push(request)
		if err != nil {
			return err
		}
		if result.Error != nil {
			return d.errorOf(*result.Error)
		}
		if result.Accepted == part.More {
			return fmt.Errorf("accepted is %v", result.Accepted)
		}
		if result.Accepted {
			return d.Confirm(d.Context(), notes.Owner(), note.NoteID, part.Head, notes.Position(*result.Newest))
		}
		after = part.Revisions[len(part.Revisions)-1].ID
	}
}

// push sends a request about one note.
func (d *syncDevice) push(request exchange.SyncPushRequest) (exchange.SyncPushed, error) {
	var answer exchange.SyncResults[exchange.SyncPushed]
	if err := d.call("POST", "push", request, &answer); err != nil {
		return exchange.SyncPushed{}, err
	}
	if len(answer.Data) != 1 {
		return exchange.SyncPushed{}, fmt.Errorf("the answer has %d notes", len(answer.Data))
	}
	return answer.Data[0], nil
}

// pushOf is the whole request for a note that the server does not have.
func (d *syncDevice) pushOf(note notes.Note) exchange.SyncPushRequest {
	d.Helper()
	part, err := d.RevisionsAfter(d.Context(), notes.Owner(), note.ID, nil, "", notes.Position{}, 1<<30)
	check(d.T, part, err)
	return exchange.SyncPushRequest{Proof: d.proof(), Revisions: exchange.ListOf(part.Revisions, exchange.NewSyncRevision).Data,
		Accept: []exchange.SyncAccept{{ID: note.ID, Revision: part.Head}}}
}

func createIn(t *testing.T, notebook *notes.Notebook, title, body string) notes.Note {
	t.Helper()
	note, err := notebook.Create(t.Context(), notes.Owner(), notes.Content{Title: title, Body: body}, false)
	return check(t, note, err)
}

func changeIn(t *testing.T, notebook *notes.Notebook, id string, change notes.Change) notes.Note {
	t.Helper()
	note, err := notebook.Get(t.Context(), notes.Owner(), id)
	note, err = notebook.Edit(t.Context(), notes.Owner(), id, check(t, note, err).RevisionID, change)
	return check(t, note, err)
}

func writeIn(t *testing.T, notebook *notes.Notebook, id, body string) notes.Note {
	t.Helper()
	return changeIn(t, notebook, id, notes.Change{Body: &body})
}

// conflict lets the server and a device write different texts into a note, and returns the note that keeps the one of the device.
func (r *running) conflict(d *syncDevice, id, ofServer, ofDevice string) (kept notes.Summary) {
	r.Helper()
	d.sync()
	writeIn(r.T, r.Notes, id, ofServer)
	writeIn(r.T, d.Notebook, id, ofDevice)
	d.sync()
	found, err := r.Notes.OpenConflicts(r.Context(), notes.Owner(), id, notes.Page{Limit: 1})
	if check(r.T, found, err); len(found.Items) != 1 {
		r.Fatalf("sync made no conflict note")
	}
	return found.Items[0].Conflict
}

// revisionsOf has the schema too, which is a note for sync.
func revisionsOf(t *testing.T, notebook *notes.Notebook) map[string]string {
	t.Helper()
	list, err := notebook.Changes(t.Context(), notes.Owner(), notes.Position{}, notes.Position{}, notes.MaxPageSize)
	found := map[string]string{}
	for _, changed := range check(t, list, err).Notes {
		found[changed.NoteID] = changed.RevisionID
	}
	return found
}

// requireSame requires that every device has the notes of the server, each with the same latest revision, whose hash covers all.
func (r *running) requireSame(devices ...*syncDevice) {
	r.Helper()
	want := inJSON(revisionsOf(r.T, r.Notes))
	for _, d := range devices {
		if got := inJSON(revisionsOf(r.T, d.Notebook)); got != want {
			r.Errorf("%s has %s, and the server %s", d.name, got, want)
		}
	}
	for _, notebook := range []*notes.Notebook{r.Notes, devices[0].Notebook} {
		if problems, err := notebook.Check(r.Context(), notes.Owner()); err != nil || len(problems) > 0 {
			r.Errorf("the check finds %v, %v", problems, err)
		}
	}
}

func TestDevicesExchangeNotes(t *testing.T) {
	r := newServer(t)
	laptop, tablet := r.syncDevice("private-laptop"), r.syncDevice("private-tablet")
	helper := r.token("helper", notes.WriteAccess)
	properties, err := notes.ParseProperties([]byte(`{"year":2026.10,"text":"\u2028<é>"}`))
	check(t, properties, err)
	tree, err := laptop.Create(t.Context(), notes.Owner(), notes.Content{Title: "private-tree", Body: "one\n\ntwo\n\nthree\n", Aliases: []string{"Trees"}, Properties: properties}, false)
	check(t, tree, err)
	secret := createIn(t, laptop.Notebook, "private-secret", "sees nobody")
	for number := range 7 {
		createIn(t, laptop.Notebook, fmt.Sprint("private ", number), "")
	}
	laptop.sync()
	tablet.sync()
	r.requireSame(laptop, tablet)

	// The tablet hides one while the laptop writes on it, and both change other lines of the first one.
	hidden := true
	changeIn(t, tablet.Notebook, secret.ID, notes.Change{Hidden: &hidden})
	writeIn(t, laptop.Notebook, secret.ID, "sees nobody at all")
	writeIn(t, laptop.Notebook, tree.ID, "one of the laptop\n\ntwo\n\nthree\n")
	writeIn(t, tablet.Notebook, tree.ID, "one\n\ntwo\n\nthree of the tablet\n")
	r.ask("GET", "/api/v2/notes/"+secret.ID, "", helper).require(http.StatusOK)
	for range 2 {
		tablet.sync()
		laptop.sync()
	}
	r.requireSame(laptop, tablet)
	r.ask("GET", "/api/v2/notes/"+secret.ID, "", helper).require(http.StatusNotFound)
	merged, err := r.Notes.Get(t.Context(), notes.Owner(), tree.ID)
	if check(t, merged, err).Body != "one of the laptop\n\ntwo\n\nthree of the tablet\n" || merged.Properties != properties {
		t.Errorf("the server has %+v", merged)
	}
	r.asOwner("GET", "/api/v2/notes/"+secret.ID, "").require(http.StatusOK, "sees nobody at all")

	r.stop()
	for _, private := range append([]string{"private", tree.ID, tree.RevisionID}, r.devices()[0].ID, r.devices()[1].ID) {
		if strings.Contains(r.log.String(), private) {
			t.Errorf("the log holds %q", private)
		}
	}
}

func TestALongHistoryInParts(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.syncPage = 4000 })
	laptop, tablet := r.syncDevice("laptop"), r.syncDevice("tablet")
	laptop.partSize = 4000
	note := createIn(t, laptop.Notebook, "Long", "0")
	for number := range 40 {
		writeIn(t, laptop.Notebook, note.ID, fmt.Sprint(number+1))
	}
	writeIn(t, laptop.Notebook, note.ID, strings.Repeat("large ", 5000)) // More than one page alone.
	for number := range 5 {
		createIn(t, laptop.Notebook, fmt.Sprint("Other ", number), "")
	}
	laptop.sync()
	tablet.sync()
	r.requireSame(laptop, tablet)
	history, err := tablet.Revisions(t.Context(), notes.Owner(), note.ID, notes.Page{Limit: 100})
	if check(t, history, err).Total != 42 {
		t.Errorf("the tablet has %d revisions", history.Total)
	}
	if laptop.calls["push"] < 8 || tablet.calls["read"] < 8 {
		t.Errorf("few requests: %v and %v", laptop.calls, tablet.calls)
	}

	// The large one comes alone, and what does not fit after it is left out.
	small := createIn(t, r.Notes, "Small", "")
	large := createIn(t, r.Notes, "Large", strings.Repeat("large ", 5000))
	var answer exchange.SyncResults[exchange.SyncPart]
	for _, order := range [][]string{{small.ID, large.ID}, {large.ID, small.ID}} {
		request := exchange.SyncReadRequest{Proof: tablet.proof(), Notes: []exchange.SyncReadNote{{ID: order[0]}, {ID: order[1]}}}
		check(t, 0, tablet.call("POST", "read", request, &answer))
		if len(answer.Data) != 1 || answer.Data[0].ID != order[0] || len(answer.Data[0].Revisions) != 1 || answer.Data[0].More {
			t.Errorf("got %+v", answer)
		}
	}
}

func TestRepeatedAndOutdatedPushes(t *testing.T) {
	r := newServer(t)
	laptop, tablet := r.syncDevice("laptop"), r.syncDevice("tablet")
	note := createIn(t, laptop.Notebook, "Note", "1")
	first := laptop.pushOf(note)
	for range 2 { // The first answer is lost.
		result, err := laptop.push(first)
		if check(t, result, err); !result.Accepted || result.Newest == nil || result.Error != nil {
			t.Errorf("got %+v", result)
		}
	}
	laptop.sync()
	tablet.sync()
	r.requireSame(laptop, tablet)
	if history, err := r.Notes.Revisions(t.Context(), notes.Owner(), note.ID, notes.Page{}); check(t, history, err).Total != 1 {
		t.Errorf("the note has %d revisions", history.Total)
	}

	writeIn(t, laptop.Notebook, note.ID, "by the laptop")
	laptop.sync()
	changed := writeIn(t, tablet.Notebook, note.ID, "by the tablet")
	result, err := tablet.push(tablet.pushOf(changed))
	if check(t, result, err); result.Accepted || result.Newest != nil || result.Error == nil || *result.Error != "outdated" {
		t.Errorf("got %+v", result)
	}
	result, err = laptop.push(first) // Much later. The server has gone on from there.
	if check(t, result, err); !result.Accepted {
		t.Errorf("got %+v", result)
	}
	if got, err := r.Notes.Get(t.Context(), notes.Owner(), note.ID); check(t, got, err).Body != "by the laptop" {
		t.Errorf("the server has %q", got.Body)
	}
	tablet.sync()
	laptop.sync()
	r.requireSame(laptop, tablet)
}

// One bad note does not stop the others, and each error tells the device what to do.
func TestEachNoteHasItsOwnResult(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	request := exchange.SyncPushRequest{Proof: laptop.proof()}
	want := map[string]string{}
	add := func(kind string, change func(*exchange.SyncPushRequest)) {
		note := createIn(t, laptop.Notebook, "Note "+kind+fmt.Sprint(len(want)), "1")
		writeIn(t, laptop.Notebook, note.ID, "2")
		one := laptop.pushOf(note)
		change(&one)
		request.Revisions, request.Accept = append(request.Revisions, one.Revisions...), append(request.Accept, one.Accept...)
		want[note.ID] = kind
	}
	add("", func(*exchange.SyncPushRequest) {})
	add("bad_revision", func(p *exchange.SyncPushRequest) { p.Revisions[1].Body = "altered" })
	add("bad_revision", func(p *exchange.SyncPushRequest) { p.Revisions[0].Title = "a|b" })
	add("bad_revision", func(p *exchange.SyncPushRequest) { p.Revisions[0].Properties = "[]" })
	add("bad_revision", func(p *exchange.SyncPushRequest) { p.Revisions[0].Created = 1 << 60 })
	add("over_limit", func(p *exchange.SyncPushRequest) { p.Revisions[1].Body = strings.Repeat("x", notes.MaxBodySize+1) })
	add("missing_parent", func(p *exchange.SyncPushRequest) { p.Revisions = p.Revisions[1:] })
	add("waits", func(p *exchange.SyncPushRequest) { p.Accept = nil })
	add("", func(*exchange.SyncPushRequest) {})
	var answer exchange.SyncResults[exchange.SyncPushed]
	check(t, 0, laptop.call("POST", "push", request, &answer))
	if len(answer.Data) != len(want) {
		t.Errorf("%d results for %d notes", len(answer.Data), len(want))
	}
	for _, result := range answer.Data {
		kind := want[result.ID]
		isRight := result.Error != nil && *result.Error == kind && result.Message != nil
		if kind == "" || kind == "waits" {
			isRight = result.Error == nil
		}
		if !isRight || result.Accepted != (kind == "") || result.Accepted != (result.Newest != nil) {
			t.Errorf("%q: got %s", kind, inJSON(result))
		}
	}
	if saved := len(revisionsOf(t, r.Notes)); saved != 3 {
		t.Errorf("%d notes are saved", saved)
	}
}

// The device needs the newest position with "not found", as its proof.
func TestReadingANoteThatIsGone(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	gone, stays := r.create("Gone", "", false), r.create("Stays", "", false)
	check(t, 0, laptop.takeAllChanges())
	deleted, err := r.Notes.Delete(t.Context(), notes.Owner(), gone.ID, gone.RevisionID)
	check(t, 0, r.Notes.Purge(t.Context(), notes.Owner(), gone.ID, check(t, deleted, err).RevisionID))
	before := laptop.state().Proof
	wanted, err := laptop.Wanted(t.Context(), notes.Owner(), 0, 10)
	if len(check(t, wanted, err)) != 2 {
		t.Fatalf("the device wants %+v", wanted)
	}
	check(t, 0, laptop.pull(wanted))
	if left, err := laptop.Wanted(t.Context(), notes.Owner(), 0, 10); len(check(t, left, err)) != 0 || laptop.state().Proof.Number <= before.Number {
		t.Errorf("the device wants %+v and has the proof %+v after %+v", left, laptop.state().Proof, before)
	}
	r.requireSame(laptop)
	got := r.ask("POST", "/api/v2/sync/read", inJSON(exchange.SyncReadRequest{Proof: laptop.proof(), Notes: []exchange.SyncReadNote{{ID: gone.ID}, {ID: stays.ID}}}), laptop.login).require(http.StatusOK)
	if got.text("data.0.error") != "not_found" || got.text("data.0.newest") != positionText(laptop.state().Proof) || got.text("data.0.head") != "<nil>" || got.text("data.1.error") != "<nil>" {
		t.Errorf("got %s", got.body)
	}
}

func TestAServerRestoredFromABackup(t *testing.T) {
	folder := t.TempDir()
	r := newServer(t)
	laptop, tablet := r.syncDevice("laptop"), r.syncDevice("tablet")
	note := createIn(t, laptop.Notebook, "Note", "1")
	laptop.sync()
	backup := filepath.Join(folder, "backup.db")
	check(t, 0, r.Store.Backup(t.Context(), backup))
	writeIn(t, laptop.Notebook, note.ID, "2")
	sent := createIn(t, laptop.Notebook, "Sent before the restore", "")
	laptop.sync()
	tablet.sync()
	check(t, 0, laptop.takeAllChanges()) // So that it has also read what it sent.

	restored := serve(t, r.key, openStore(t, backup, r.key, store.Open))
	laptop.server, tablet.server = restored, restored
	restored.create("Made after the restore", "", false) // It gets a number that the devices know, with another mark.
	restored.create("Another", "", false)
	state := laptop.state()
	for _, query := range []url.Values{{"after": {positionText(state.Read)}, "proof": {"0"}}, {"after": {"0"}, "proof": {positionText(state.Proof)}}} {
		restored.ask("GET", "/api/v2/sync/changes?"+query.Encode(), "", laptop.login).require(http.StatusConflict, `"error":"unknown_position"`)
	}
	read := exchange.SyncReadRequest{Proof: laptop.proof(), Notes: []exchange.SyncReadNote{{ID: sent.ID}}}
	restored.ask("POST", "/api/v2/sync/read", inJSON(read), laptop.login).require(http.StatusConflict, `"error":"unknown_position"`)
	restored.ask("POST", "/api/v2/sync/push", inJSON(laptop.pushOf(sent)), laptop.login).require(http.StatusConflict, `"error":"unknown_position"`)
	if _, isThere := revisionsOf(t, restored.Notes)[sent.ID]; isThere {
		t.Error("the restored server has accepted a note without a proof")
	}
	laptop.sync()
	tablet.sync()
	laptop.sync()
	restored.requireSame(laptop, tablet)
	if got, err := restored.Notes.Get(t.Context(), notes.Owner(), note.ID); check(t, got, err).Body != "2" || len(revisionsOf(t, restored.Notes)) != 5 {
		t.Errorf("the restored server has %+v", got)
	}
}

// slowRequest sends the first byte of a body, and returns what sends the rest and waits for the answer.
func (r *running) slowRequest(path, body string, headers ...header) (finish func() response) {
	r.Helper()
	source, target := io.Pipe()
	request := r.request("POST", path, body, headers...)
	request.Body, request.ContentLength = source, -1
	answered := make(chan response, 1)
	go func() { answered <- r.send(request) }()
	io.WriteString(target, body[:1])
	time.Sleep(300 * time.Millisecond) // The server has let the request in and waits for the rest.
	return func() response {
		io.WriteString(target, body[1:])
		target.Close()
		return <-answered
	}
}

func (d *syncDevice) remove() {
	d.Helper()
	for _, found := range d.server.devices() {
		if found.Name == d.name {
			removed, err := d.server.Access.RemoveDevice(d.Context(), notes.Owner(), found.ID)
			check(d.T, removed, err)
		}
	}
}

func TestADeviceRemovedInTheMiddle(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	first, second := createIn(t, laptop.Notebook, "First", ""), createIn(t, laptop.Notebook, "Second", "")
	whole := laptop.pushOf(second)
	result, err := laptop.push(exchange.SyncPushRequest{Proof: whole.Proof, Revisions: whole.Revisions})
	if check(t, result, err).Accepted || result.Error != nil {
		t.Errorf("got %+v", result)
	}
	finish := r.slowRequest("/api/v2/sync/push", inJSON(laptop.pushOf(first)), laptop.login)
	laptop.remove()
	finish().require(http.StatusUnauthorized, `"error":"unauthorized"`)
	// Its revisions wait for nobody else, not even for a device with the same name.
	again := r.syncDevice("laptop")
	result, err = again.push(exchange.SyncPushRequest{Proof: whole.Proof, Accept: whole.Accept})
	if check(t, result, err).Error == nil || *result.Error != "missing_parent" {
		t.Errorf("got %+v", result)
	}
	if saved := revisionsOf(t, r.Notes); len(saved) != 1 {
		t.Errorf("the server has %v", saved)
	}
}

// Someone with a stolen session or token starts a request, and sends the rest of its body only after the owner has ended everything.
func TestWhatEndsWhileABodyArrives(t *testing.T) {
	r := newServer(t, public)
	endSessions := func(r *running) { r.asOwner("DELETE", "/api/v2/sessions", "").require(http.StatusOK) }
	for name, test := range map[string]struct {
		path, body string
		login      header
		end        func(*running)
	}{
		"a pairing code": {"/api/v2/devices/code", "{}", r.logIn(), endSessions},
		"a token":        {"/api/v2/tokens", `{"name":"stranger","access":"write"}`, "", endSessions},
		"a note of an agent": {"/api/v2/notes", `{"title":"Late"}`, r.token("helper", notes.WriteAccess), func(r *running) {
			token, err := r.Access.RevokeToken(t.Context(), notes.Owner(), "helper")
			check(t, token, err)
		}},
	} {
		if test.login == "" {
			test.login = r.logIn()
		}
		finish := r.slowRequest(test.path, test.body, test.login, r.origin(), r.host())
		test.end(r)
		if got := finish(); got.status != http.StatusUnauthorized {
			t.Errorf("%s: status %d: %s", name, got.status, got.body)
		}
	}
	if tokens, err := r.Access.Tokens(t.Context(), notes.Owner()); len(check(t, tokens, err)) != 1 || len(revisionsOf(t, r.Notes)) != 1 {
		t.Errorf("the server has the tokens %+v", tokens)
	}
}

func TestOnlyDevicesSync(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	push := inJSON(laptop.pushOf(createIn(t, laptop.Notebook, "Note", "")))
	for name, headers := range map[string][]header{"an agent": {r.token("helper", notes.WriteAccess)}, "the owner": {r.logIn(), r.origin()}} {
		for path, body := range map[string]string{"changes?after=0&proof=0": "", "files/" + strings.Repeat("0", 64): "", "files/missing": `{}`, "files": fileBody(sharedFile("a.txt", "content"), "content"), "read": `{"proof":"0"}`, "push": push} {
			method := "POST"
			if body == "" {
				method = "GET"
			}
			if got := r.ask(method, "/api/v2/sync/"+path, body, headers...); got.status != http.StatusForbidden {
				t.Errorf("%s: %s gives %d", name, path, got.status)
			}
		}
	}
	if len(revisionsOf(t, r.Notes)) != 1 {
		t.Error("a note was saved")
	}
	r.requireNoAttachments()
	if viewer := (&request{visitor: visitor{level: owner}}).viewerForSync(); viewer != (notes.Viewer{}) {
		t.Errorf("someone else gets the rights of a device: %+v", viewer)
	}
}

func TestBadRequestsForSync(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.hugeJSONSize = 20_000 })
	laptop := r.device("laptop")
	for query, part := range map[string]string{"": "after is needed", "after=0": "proof is needed", "after=0&proof=": "position", "after=5&proof=0": "position", "after=0&proof=0&limit=201": "limit"} {
		r.ask("GET", "/api/v2/sync/changes?"+query, "", laptop).require(http.StatusBadRequest, `"error":"usage"`, part)
	}
	many := make([]exchange.SyncReadNote, mostSyncNotes+1)
	accept := make([]exchange.SyncAccept, mostSyncNotes+1)
	zero := &exchange.Position{}
	for _, test := range []struct {
		path, body string
		status     int
		part       string
	}{
		{"read", `{}`, 400, "proof"},
		{"read", `{"proof":"x"}`, 400, "position"},
		{"read", inJSON(exchange.SyncReadRequest{Proof: zero, Notes: many}), 413, "200 notes"},
		{"read", `{"proof":"0","notes":[{"id":"a"},{"id":"b"},{"id":"a"}]}`, 400, "twice"},
		{"push", `{}`, 400, "proof"},
		{"push", `{"proof":"0","sender":"x"}`, 400, "sender"},
		{"push", `{"proof":"0","accept":[{"id":"a","revision":"b"},{"id":"a","revision":"c"}]}`, 400, "twice"},
		{"push", inJSON(exchange.SyncPushRequest{Proof: zero, Accept: accept}), 413, "at most"},
		{"push", `{"proof":"` + strings.Repeat("0", 20_000) + `"}`, 413, "20000 bytes"},
	} {
		r.ask("POST", "/api/v2/sync/"+test.path, test.body, laptop).require(test.status, test.part)
	}
	r.ask("POST", "/api/v2/sync/push", `{"proof":"0"}`, laptop).require(http.StatusOK, `{"data":[]}`)
	revisions := func(count int) string { return `{"proof":"0","revisions":[{}` + strings.Repeat(",{}", count-1) + `]}` }
	r.ask("POST", "/api/v2/sync/push", revisions(notes.MaxPartRevisions+1), laptop).require(http.StatusRequestEntityTooLarge, "1000 revisions")
	r.ask("POST", "/api/v2/sync/push", revisions(notes.MaxPartRevisions), laptop).require(http.StatusOK, `"error":"bad_revision"`)
}

func TestAFullDiskTakesNoNotes(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	note := createIn(t, laptop.Notebook, "Note", "")
	usual := r.limits.freeSpace
	r.limits.freeSpace = 1 << 63
	got := r.ask("POST", "/api/v2/sync/push", inJSON(laptop.pushOf(note)), laptop.login).require(http.StatusInsufficientStorage, `"error":"disk_full"`, "too little free space")
	if strings.Contains(got.body, filepath.Dir(storePath(t, r))) {
		t.Errorf("the answer names a folder: %s", got.body)
	}
	r.create("The owner goes on", "", false)
	check(t, 0, laptop.takeAllChanges()) // Reading goes on.
	r.limits.freeSpace = usual
	laptop.sync()
	r.requireSame(laptop)
}

func (r *running) waitingRevisions() (count int) {
	r.Helper()
	err := r.Store.Read(r.Context(), func(t *sql.Tx) error { return t.QueryRow(`SELECT count(*) FROM waiting_revisions`).Scan(&count) })
	return check(r.T, count, err)
}

// What waits of a refused note would only take the place of the others.
func TestARefusedNoteLeavesNothingWaiting(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	note := createIn(t, laptop.Notebook, "Note", "1")
	writeIn(t, laptop.Notebook, note.ID, "2")
	push := laptop.pushOf(note)
	result, err := laptop.push(exchange.SyncPushRequest{Proof: push.Proof, Revisions: push.Revisions[:1]})
	if check(t, result, err); r.waitingRevisions() != 1 {
		t.Fatalf("got %+v", result)
	}
	for properties, kind := range map[string]string{"[]": "bad_revision", `{"a":"` + strings.Repeat("x", notes.MaxDetailsSize) + `"}`: "over_limit"} {
		push.Revisions[1].Properties = properties
		result, err = laptop.push(push)
		if check(t, result, err); result.Error == nil || *result.Error != kind || !strings.Contains(*result.Message, "properties") {
			t.Errorf("%s: got %s", kind, inJSON(result))
		}
		if waiting := r.waitingRevisions(); waiting != 0 {
			t.Errorf("%s: %d revisions still wait", kind, waiting)
		}
	}
}

func TestAPartNeedsAKnownProof(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	push := laptop.pushOf(createIn(t, laptop.Notebook, "Note", ""))
	push.Proof, push.Accept = &exchange.Position{Number: 77, Mark: "0123456789abcdef"}, nil
	r.ask("POST", "/api/v2/sync/push", inJSON(push), laptop.login).require(http.StatusConflict, `"error":"unknown_position"`)
	if waiting := r.waitingRevisions(); waiting != 0 {
		t.Errorf("%d revisions wait", waiting)
	}
}

// Each value needs several hundred bytes of memory, however short it is. What a note or a part can hold must still pass.
func TestBodiesOfManyShortValues(t *testing.T) {
	r := newServer(t)
	laptop, helper := r.syncDevice("laptop"), r.token("helper", notes.WriteAccess)
	for _, test := range []struct {
		path, start, item, end string
		login                  header
		most                   int
	}{
		{"/api/v2/sync/push", `{"proof":"0","revisions":[`, "{}", `]}`, laptop.login, mostSyncValues},
		{"/api/v2/sync/push", `{"proof":"0","revisions":[`, "0", `]}`, laptop.login, mostSyncValues},
		{"/api/v2/sync/read", `{"proof":"0","notes":[`, "0", `]}`, laptop.login, mostSyncValues},
		{"/api/v2/notes", `{"title":"Many","properties":{"a":[`, "[]", `]}}`, helper, mostValues},
		{"/api/v2/notes", `{"title":"Many","other":[`, "0", `]}`, helper, mostValues},
	} {
		body := test.start + strings.Repeat(test.item+",", test.most) + test.item + test.end
		r.ask("POST", test.path, body, test.login).require(http.StatusRequestEntityTooLarge, `"error":"over_limit"`, fmt.Sprint(test.most, " JSON values"))
	}

	most := `{"a":[` + strings.Repeat("[],", (notes.MaxDetailsSize-100)/3) + `[]]}`
	r.ask("POST", "/api/v2/notes", `{"title":"Most values","properties":`+most+`}`, helper).require(http.StatusOK)
	properties, err := notes.ParseProperties([]byte(most))
	check(t, properties, err)
	_, err = laptop.Create(t.Context(), notes.Owner(), notes.Content{Title: "Most values on the laptop", Properties: properties}, false)
	check(t, 0, err)
	aliases := make([]string, notes.MaxEntries)
	for number := range aliases {
		aliases[number] = strconv.FormatInt(int64(number), 36)
	}
	note, err := laptop.Create(t.Context(), notes.Owner(), notes.Content{Title: "Most aliases", Aliases: aliases}, false)
	check(t, note, err)
	for number := range 25 { // More aliases than one request can have.
		writeIn(t, laptop.Notebook, note.ID, fmt.Sprint(number))
	}
	laptop.partSize = r.limits.syncPage
	laptop.sync()
	r.requireSame(laptop)
}

// What the core allows must reach the server, whoever wrote it and however long its JSON is.
func TestTheLargestNotesPass(t *testing.T) {
	r := newServer(t)
	helper, laptop := r.token("helper", notes.WriteAccess), r.syncDevice(strings.Repeat("é", 30))
	agent := notes.Agent(strings.Repeat("a", 100), notes.WriteAccess)
	long := strings.Repeat("t", notes.MaxNameSize-10)
	for number, properties := range []string{`{"a":"` + strings.Repeat("<", notes.MaxDetailsSize-notes.MaxNameSize-10) + `"}`,
		`{"` + strings.Repeat(`\u0001`, notes.MaxDetailsSize/6-notes.MaxNameSize) + `":0}`, `{"a":` + strings.Repeat("1", notes.MaxDetailsSize-notes.MaxNameSize-10) + `}`} {
		parsed, err := notes.ParseProperties([]byte(properties))
		check(t, parsed, err)
		title := fmt.Sprint(long, number)
		saved, err := laptop.Create(t.Context(), agent, notes.Content{Title: title, Body: strings.Repeat("\x01", notes.MaxBodySize>>(8*number)), Properties: parsed}, false)
		check(t, saved, err)
		r.ask("POST", "/api/v2/notes", `{"title":"Small","properties":`+properties+`}`, helper).require(http.StatusOK)
		found, err := r.Notes.Resolve(t.Context(), notes.Owner(), "Small")
		check(t, found, err)
		r.ask("DELETE", "/api/v2/notes/"+found.ID, "", helper).require(http.StatusOK)
	}
	aliases := make([]string, 1000)
	for number := range aliases {
		aliases[number] = fmt.Sprintf("%0*d", notes.MaxNameSize, number)
	}
	tags := strings.Builder{}
	for number := range notes.MaxEntries - len(aliases) {
		fmt.Fprintf(&tags, "#t%d ", number)
	}
	note, err := laptop.Create(t.Context(), notes.Owner(), notes.Content{Title: long, Aliases: aliases, Body: tags.String()}, false)
	check(t, note, err)
	r.ask("POST", "/api/v2/inbox", inJSON(map[string]string{"text": strings.Repeat("x", notes.MaxBodySize-100)}), helper).require(http.StatusOK)
	changed := r.create("Changed", "", false)
	key := strings.Repeat("k", notes.MaxDetailsSize-100)
	for _, change := range []string{`"set_properties":{"` + key + `":0}`, `"unset_properties":["` + key + `"]`} {
		r.ask("PATCH", "/api/v2/notes/"+changed.ID, `{"from":"`+changed.RevisionID+`",`+change+`}`, helper).require(http.StatusOK, `"changed":true`)
		now, err := r.Notes.Get(t.Context(), notes.Owner(), changed.ID)
		changed = check(t, now, err)
	}
	laptop.partSize = r.limits.syncPage
	laptop.sync()
	r.requireSame(laptop)
}

// Until a note is hidden, agents can read it.
func TestANearlyFullDiskStillHidesNotes(t *testing.T) {
	r := newServer(t)
	laptop := r.syncDevice("laptop")
	helper := r.token("helper", notes.ReadAccess)
	secret, other := createIn(t, laptop.Notebook, "Secret", ""), createIn(t, laptop.Notebook, "Other", "")
	large := createIn(t, laptop.Notebook, "Large", strings.Repeat("wood ", mostSizeToHide/5))
	laptop.sync()
	hide := func(note notes.Note) exchange.SyncPushRequest {
		hidden := true
		changed := changeIn(t, laptop.Notebook, note.ID, notes.Change{Hidden: &hidden})
		push := laptop.pushOf(changed)
		push.Revisions = push.Revisions[len(push.Revisions)-1:]
		return push
	}
	waits := laptop.pushOf(createIn(t, laptop.Notebook, "Waits", "visible"))
	result, err := laptop.push(exchange.SyncPushRequest{Proof: waits.Proof, Revisions: waits.Revisions})
	check(t, result, err)
	hiding, visible := hide(secret), laptop.pushOf(writeIn(t, laptop.Notebook, other.ID, "changed"))
	both := exchange.SyncPushRequest{Proof: hiding.Proof, Revisions: slices.Concat(hiding.Revisions, visible.Revisions), Accept: hiding.Accept}
	visibleFirst := exchange.SyncPushRequest{Proof: hiding.Proof, Revisions: slices.Concat(visible.Revisions, hiding.Revisions), Accept: hiding.Accept}
	r.limits.freeSpace = 1 << 63
	for name, push := range map[string]exchange.SyncPushRequest{"a visible note": visible, "a visible note too": both, "a visible note first": visibleFirst, "a large note": hide(large),
		"what waits":     {Proof: hiding.Proof, Accept: hiding.Accept},
		"what waits too": {Proof: hiding.Proof, Revisions: hiding.Revisions, Accept: slices.Concat(hiding.Accept, waits.Accept)}} {
		if got := r.ask("POST", "/api/v2/sync/push", inJSON(push), laptop.login); got.status != http.StatusInsufficientStorage {
			t.Errorf("%s: status %d: %.300s", name, got.status, got.body)
		}
	}
	usual := r.limits.freeSpaceToHide
	r.limits.freeSpaceToHide = 1 << 63
	r.ask("POST", "/api/v2/sync/push", inJSON(hiding), laptop.login).require(http.StatusInsufficientStorage)
	r.limits.freeSpaceToHide = usual
	r.ask("GET", "/api/v2/notes/"+secret.ID, "", helper).require(http.StatusOK)
	r.ask("POST", "/api/v2/sync/push", inJSON(hiding), laptop.login).require(http.StatusOK, `"accepted":true`)
	r.ask("GET", "/api/v2/notes/"+secret.ID, "", helper).require(http.StatusNotFound)
}

// The status is 200, so only the kind of the error tells the owner.
func TestTheLogTellsOfADamagedNote(t *testing.T) {
	r := newServer(t)
	laptop := r.device("laptop")
	note := r.create("private-title", "", false)
	err := r.Store.Write(t.Context(), func(t *sql.Tx) error {
		_, err := t.Exec(`UPDATE revisions SET aliases = 'private-damage'`)
		return err
	})
	check(t, 0, err)
	r.ask("POST", "/api/v2/sync/read", fmt.Sprintf(`{"proof":"0","notes":[{"id":%q}]}`, note.ID), laptop).require(http.StatusOK, `"error":"damaged"`, brokenMessage)
	r.stop()
	log := r.log.String()
	if !strings.Contains(log, "route=/api/v2/sync/read status=200") || !strings.Contains(log, "error=damaged") || strings.Contains(log, "private") || strings.Contains(log, note.ID) {
		t.Errorf("got the log\n%s", log)
	}
}

// When there is room again, the same note can be sent, unlike one that is over a limit.
func TestAFullWaitingPlaceIsNotForGood(t *testing.T) {
	if name := exchange.KindOf(fmt.Errorf("a note: %w", notes.ErrWaitingFull)).Name; name != "waiting_full" || !isOfOneNote(notes.ErrWaitingFull) {
		t.Errorf("the kind is %s", name)
	}
}

func TestDevicesTakeTurns(t *testing.T) {
	r := newServer(t, func(s *settings) { s.limits.turn = 50 * time.Millisecond })
	laptop, tablet, phone := r.syncDevice("laptop"), r.syncDevice("tablet"), r.syncDevice("phone")
	helper := r.token("helper", notes.WriteAccess)
	const changes = "/api/v2/sync/changes?after=0&proof=0"
	busy := func(method, path, body string, login header) {
		t.Helper()
		r.ask(method, path, body, login).require(http.StatusServiceUnavailable, `"error":"in_use"`)
	}
	finishLaptop := r.slowRequest("/api/v2/sync/push", `{"proof":"0"}`, laptop.login)
	busy("GET", changes, "", laptop.login) // One request of each device.
	r.ask("GET", changes, "", tablet.login).require(http.StatusOK)
	finishTablet := r.slowRequest("/api/v2/sync/read", `{"proof":"0"}`, tablet.login)
	busy("POST", "/api/v2/sync/push", `{"proof":"0"}`, phone.login) // Two bodies for all devices, however slow they are.
	r.ask("GET", changes, "", phone.login).require(http.StatusOK)
	// Neither the owner nor an agent waits for a slow line.
	large := inJSON(map[string]string{"title": "Large", "body": strings.Repeat("wood ", 300_000)})
	r.asOwner("POST", "/api/v2/notes", large).require(http.StatusOK)
	r.ask("POST", "/api/v2/notes", strings.Replace(large, "Large", "Other", 1), helper).require(http.StatusOK)
	finishLaptop().require(http.StatusOK)
	finishTablet().require(http.StatusOK)

	// The work itself takes turns with the large notes of agents, and never the turn of the owner.
	done, err := r.largeNotes.Take(t.Context(), "other", time.Second)
	check(t, 0, err)
	busy("POST", "/api/v2/sync/push", `{"proof":"0"}`, phone.login)
	done()
	done, err = r.largeNotes.Take(t.Context(), "", time.Second)
	check(t, 0, err)
	r.ask("POST", "/api/v2/sync/push", `{"proof":"0"}`, phone.login).require(http.StatusOK)
	done()
	if atWork := len(r.transfers) + len(r.deviceCalls.Of("\x00"+r.devices()[0].ID)); atWork != 0 {
		t.Errorf("%d places are still taken", atWork)
	}
}

// A line that goes on is given time, and one that stops is not.
func TestSlowLinesOfDevices(t *testing.T) {
	r := newServer(t, func(s *settings) {
		s.limits.uploadPause, s.limits.json, s.limits.send = time.Second, 200*time.Millisecond, time.Second
	})
	laptop := r.device("laptop")
	const body = `{"proof":"0"}`
	head := r.head("POST /api/v2/sync/push", laptop, "Content-Type: application/json", header(fmt.Sprintf("Content-Length: %d", len(body)))) + "\r\n"
	stalled := r.connect(head + body[:3])
	if answer, err := http.ReadResponse(bufio.NewReader(stalled), nil); err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("a line that stops: got %+v, %v", answer, err)
	}
	slow := r.connect(head)
	for _, letter := range body {
		time.Sleep(r.limits.uploadPause / 10) // Longer in all than one pause may take.
		io.WriteString(slow, string(letter))
	}
	if answer, err := http.ReadResponse(bufio.NewReader(slow), nil); err != nil || answer.StatusCode != http.StatusOK {
		t.Errorf("a slow line: got %+v, %v", answer, err)
	}

	note := r.create("Large", strings.Repeat("0123456789abcdef", notes.MaxBodySize/16), false)
	question := fmt.Sprintf(`{"proof":"0","notes":[{"id":%q}]}`, note.ID)
	reading := r.connect(r.head("POST /api/v2/sync/read", laptop, "Content-Type: application/json", header(fmt.Sprintf("Content-Length: %d", len(question)))) + "\r\n" + question)
	answer, err := http.ReadResponse(bufio.NewReader(reading), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got int64
	for {
		count, err := io.CopyN(io.Discard, answer.Body, 1<<20)
		if got += count; err != nil {
			break
		}
		time.Sleep(r.limits.send / 5) // Longer in all than one piece may take.
	}
	if got != answer.ContentLength || got < notes.MaxBodySize {
		t.Errorf("%d of %d bytes arrived", got, answer.ContentLength)
	}
	deaf := r.connect(r.head("POST /api/v2/sync/read", laptop, "Content-Type: application/json", header(fmt.Sprintf("Content-Length: %d", len(question)))) + "\r\n" + question)
	r.eventually("the server gives up", func() bool { return strings.Count(r.log.String(), "route=/api/v2/sync/read") == 2 })
	if got, _ := io.Copy(io.Discard, deaf); got >= notes.MaxBodySize {
		t.Error("the whole answer was sent to someone who does not read")
	}
}

// Devices and people change the same notes at the same time.
func TestDevicesSyncAtTheSameTime(t *testing.T) {
	r := newServer(t)
	devices := []*syncDevice{r.syncDevice("laptop"), r.syncDevice("tablet"), r.syncDevice("phone")}
	shared := createIn(t, devices[0].Notebook, "Shared", "start\n")
	devices[0].sync()
	want := []string{}
	var group sync.WaitGroup
	for position, d := range devices {
		if position > 0 {
			d.sync()
		}
		for number := range 4 {
			want = append(want, fmt.Sprintf("%s %d", d.name, number))
		}
	}
	for _, d := range devices {
		group.Go(func() {
			for number := range 4 {
				line := fmt.Sprintf("\n%s %d\n", d.name, number)
				if _, err := d.Append(context.WithoutCancel(t.Context()), notes.Owner(), shared.ID, line); err != nil {
					t.Error(err)
					return
				}
				if _, err := d.round(); err != nil {
					t.Errorf("%s: %v", d.name, err)
				}
			}
		})
	}
	group.Wait()
	for range 3 {
		for _, d := range devices {
			d.sync()
		}
	}
	r.requireSame(devices...)
	found, err := r.Notes.List(t.Context(), notes.Owner(), notes.Filter{}, notes.Page{})
	all := ""
	for _, summary := range check(t, found, err).Notes {
		note, err := r.Notes.Get(t.Context(), notes.Owner(), summary.ID)
		all += check(t, note, err).Body
	}
	if missing := slices.DeleteFunc(want, func(line string) bool { return strings.Contains(all, line) }); len(missing) > 0 {
		t.Errorf("lost: %q", missing)
	}
}
