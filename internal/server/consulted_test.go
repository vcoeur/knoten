package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
)

const consultedPath = "/api/v2/consulted"

func requireTitles(t *testing.T, page response, want ...string) {
	t.Helper()
	got := []string{}
	for position := range strings.Count(page.body, `"title":`) {
		got = append(got, page.text(fmt.Sprintf("data.%d.title", position)))
	}
	if !slices.Equal(got, want) {
		t.Errorf("%s gives %q, want %q", page.what, got, want)
	}
}

func TestConsultedNotesOfTheOwner(t *testing.T) {
	r := newServer(t)
	r.asOwner("GET", consultedPath, "").require(http.StatusOK, `{"data":[],"total":0}`)
	tree, leaf, root := r.create("Tree", "", false), r.create("Leaf", "", false), r.create("Root", "", true)
	open := func(id string) response {
		t.Helper()
		return r.asOwner("POST", "/api/v2/notes/"+id+"/consulted", "")
	}
	for _, note := range []notes.Note{tree, leaf, root, tree} {
		if got := open(note.ID).require(http.StatusOK); got.body != `{"consulted":true}`+"\n" {
			t.Errorf("got %s", got.body)
		}
	}
	require := func(query, total string, titles ...string) {
		t.Helper()
		got := r.asOwner("GET", consultedPath+query, "").require(http.StatusOK, `"total":`+total)
		requireTitles(t, got, titles...)
	}
	require("", "3", "Tree", "Root", "Leaf")
	require("?limit=1&offset=1", "3", "Root")
	r.asOwner("GET", consultedPath+"?limit=201", "").require(http.StatusBadRequest, `"error":"usage"`)
	open(noID).require(http.StatusNotFound, `"error":"not_found"`)

	now := r.asOwner("GET", "/api/v2/notes/"+tree.ID, "").require(http.StatusOK)
	if now.text("revision") != tree.RevisionID || now.text("updated") != tree.Updated.UTC().Format("2006-01-02T15:04:05.000Z") {
		t.Errorf("the note has changed: %s", now.body)
	}
	r.delete(root.ID)
	require("", "2", "Tree", "Leaf")
}

// An agent gets the same answers whether the owner has consulted a note or not, and whether the note exists or not.
func TestAgentsLearnNothingOfConsultedNotes(t *testing.T) {
	r := newServer(t)
	hidden, visible := r.create("Secret", "", true), r.create("Tree", "", false)
	writer, device := r.token("helper", notes.WriteAccess), r.device("phone")
	answers := func() (all []string) {
		t.Helper()
		all = append(all, r.ask("GET", consultedPath, "", writer).require(http.StatusForbidden).body)
		for _, id := range []string{hidden.ID, visible.ID, noID} {
			all = append(all, r.ask("POST", "/api/v2/notes/"+id+"/consulted", "", writer).require(http.StatusForbidden, `"error":"forbidden"`).body)
		}
		return all
	}
	before := answers()
	r.asOwner("POST", "/api/v2/notes/"+hidden.ID+"/consulted", "").require(http.StatusOK)
	for position, after := range answers() {
		if after != before[position] || after != before[0] {
			t.Errorf("answer %d is %s, and was %s", position, after, before[position])
		}
	}
	if got := r.ask("GET", consultedPath, "", device); got.status < http.StatusBadRequest {
		t.Errorf("a device gets %d %s", got.status, got.body)
	}
	r.ask("GET", consultedPath, "").require(http.StatusUnauthorized)
	r.asOwner("GET", consultedPath, "").require(http.StatusOK, `"total":1`)
}

func TestOrderOfTheNotes(t *testing.T) {
	r := newServer(t)
	helper := r.token("helper", notes.ReadAccess)
	first := r.create("First", "", false)
	r.create("Hidden", "", true)
	r.create("Second", "", false)
	body := "again"
	if _, err := r.Notes.Edit(t.Context(), notes.Owner(), first.ID, first.RevisionID, notes.Change{Body: &body}); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string][]string{"": {"First", "Second"}, "?order=": {"First", "Second"}, "?order=updated": {"First", "Second"},
		"?order=created": {"Second", "First"}, "?order=created&limit=1&offset=1": {"First"}, "?order=created&kind=inbox": {"Second", "First"}} {
		requireTitles(t, r.ask("GET", "/api/v2/notes"+query, "", helper).require(http.StatusOK, `"total":2`), want...)
	}
	requireTitles(t, r.asOwner("GET", "/api/v2/notes?order=created", ""), "Second", "Hidden", "First")
	for _, query := range []string{"?order=title", "?order=Created", "?order=created&order=updated", "?title=First&order=created"} {
		r.ask("GET", "/api/v2/notes"+query, "", helper).require(http.StatusBadRequest, `"error":"usage"`)
	}
}
