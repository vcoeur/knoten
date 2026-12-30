package server

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func TestConflictsOfTheOwner(t *testing.T) {
	r := newServer(t)
	device := r.syncDevice("laptop")
	tree, leaf := r.create("Tree", "A tree.", false), r.create("Leaf", "A leaf.", true)
	r.asOwner("GET", "/api/v1/conflicts", "").require(http.StatusOK, `{"data":[],"total":0}`)
	ofTree := r.conflict(device, tree.ID, "An oak.", "An elm.")
	ofLeaf := r.conflict(device, leaf.ID, "A green leaf.", "A red leaf.")
	r.requireConflicts("", ofLeaf.ID, ofTree.ID)
	r.requireConflicts("?limit=1", ofLeaf.ID)
	r.requireConflicts("?limit=1&offset=1", ofTree.ID)
	r.requireConflicts("?note="+strings.ToUpper(tree.ID), ofTree.ID)
	r.requireConflicts("?note="+ofTree.ID, ofTree.ID)
	r.requireConflicts("?note=" + noID)
	r.asOwner("GET", "/api/v1/conflicts?limit=0", "").require(http.StatusBadRequest)

	r.delete(tree.ID)
	open := r.asOwner("GET", "/api/v1/conflicts?note="+tree.ID, "")
	if open.text("data.0.first.id") != tree.ID || open.text("data.0.first.deleted") == "<nil>" || ofTree.ID != open.text("data.0.conflict.id") {
		t.Errorf("with the first note in the trash: %s", open.body)
	}
	if err := r.Notes.Purge(t.Context(), notes.Owner(), tree.ID, r.get(tree.ID).RevisionID); err != nil {
		t.Fatal(err)
	}
	r.asOwner("GET", "/api/v1/conflicts?note="+ofTree.ID, "").require(http.StatusOK, `"first":null`)
	r.delete(ofTree.ID)
	changeIn(t, r.Notes, ofLeaf.ID, notes.Change{Title: new("Red leaf")})
	r.requireConflicts("")
}

func (r *running) get(id string) notes.Note {
	r.Helper()
	note, err := r.Notes.Get(r.Context(), notes.Owner(), id)
	return check(r.T, note, err)
}

func (r *running) delete(id string) {
	r.Helper()
	note, err := r.Notes.Delete(r.Context(), notes.Owner(), id, r.get(id).RevisionID)
	check(r.T, note, err)
}

func (r *running) requireConflicts(query string, want ...string) {
	r.Helper()
	answer := r.asOwner("GET", "/api/v1/conflicts"+query, "").require(http.StatusOK)
	got := []string{}
	for position := range strings.Count(answer.body, `"conflict":`) {
		got = append(got, answer.text(fmt.Sprintf("data.%d.conflict.id", position)))
	}
	if !slices.Equal(got, want) {
		r.Errorf("%q gives the conflicts %v, want %v", query, got, want)
	}
}

// An agent gets the same answers from a server with a conflict of hidden notes as from one without. A conflict note that agents may
// read is a note like any other to them: nothing says what it was made from.
func TestAgentsNeverLearnOfConflicts(t *testing.T) {
	base := newServer(t)
	device := base.syncDevice("laptop")
	tree, secret := base.create("Tree", "A tree.", false), base.create("Secret", "A plan.", true)
	device.sync()
	without := filepath.Join(t.TempDir(), "without.db")
	if err := base.Store.Backup(t.Context(), without); err != nil {
		t.Fatal(err)
	}
	other := serve(t, base.key, openStore(t, without, base.key, store.Open))
	hidden := base.conflict(device, secret.ID, "A new plan.", "Another plan.")
	if !hidden.Hidden {
		t.Fatal("the conflict note of a hidden note is visible")
	}
	paths := []string{"/api/v1/conflicts", "/api/v1/conflicts?limit=1", "/api/v1/notes", "/api/v1/trash", "/api/v1/inbox", "/api/v1/unresolved",
		"/api/v1/duplicates", "/api/v1/search?q=plan", "/api/v1/search?q=conflict", "/api/v1/notes?title=Secret+(conflict"}
	for _, id := range []string{tree.ID, secret.ID, hidden.ID, noID} {
		paths = append(paths, "/api/v1/conflicts?note="+id, "/conflicts/"+id)
		for _, end := range []string{"", "/links", "/backlinks", "/graph", "/revisions"} {
			paths = append(paths, "/api/v1/notes/"+id+end)
		}
	}
	for _, level := range []notes.Access{notes.ReadAccess, notes.AppendAccess, notes.WriteAccess} {
		with, without := base.token(level.String(), level), other.token(level.String(), level)
		for _, path := range paths {
			got, want := base.ask("GET", path, "", with), other.ask("GET", path, "", without)
			if got.status != want.status || got.body != want.body {
				t.Errorf("%s %s:\nwith a conflict    %d %s\nwithout a conflict %d %s", level, path, got.status, got.body, want.status, want.body)
			}
			if strings.HasPrefix(path, "/api/v1/conflicts") {
				got.require(http.StatusForbidden, `"error":"forbidden"`)
			}
		}
	}

	visible := base.conflict(device, tree.ID, "An oak.", "An elm.")
	robot := base.token("robot", notes.WriteAccess)
	for _, id := range []string{tree.ID, visible.ID} {
		base.ask("GET", "/api/v1/conflicts?note="+id, "", robot).require(http.StatusForbidden)
		for _, end := range []string{"", "/links", "/backlinks", "/revisions"} {
			answer := base.ask("GET", "/api/v1/notes/"+id+end, "", robot).require(http.StatusOK)
			if strings.Contains(answer.body, "conflict:") || id == visible.ID && strings.Contains(answer.body, tree.ID) {
				t.Errorf("an agent learns where the note comes from: %s", answer.body)
			}
		}
	}
}
