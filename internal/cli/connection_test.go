package cli

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/sync"
)

// ownerPage is a browser in which the owner is logged in.
type ownerPage struct {
	*served
	cookie string
}

func (s *served) logIn() ownerPage {
	s.Helper()
	link := strings.TrimPrefix(s.start.text("login_link"), s.start.text("url"))
	cookie, _, _ := strings.Cut(s.require(http.StatusSeeOther, "knoten-", "GET", link, "", ""), ";")
	return ownerPage{s, "Cookie: " + cookie}
}

func (o ownerPage) connection() document {
	o.Helper()
	body := o.require(http.StatusOK, "", "GET", "/api/v1/connection", "", o.cookie)
	if strings.Contains(body, "knoten_") {
		o.Errorf("the answer has a token: %s", body)
	}
	return answer{o.T, "the state of the sync", body, "", 0}.document()
}

func (o ownerPage) eventuallyIs(state string) (found document) {
	o.Helper()
	o.eventually("the state "+state, func() bool { found = o.connection(); return found.text("state") == state })
	return found
}

func TestTheServerTellsItsOwnerHowItSyncs(t *testing.T) {
	s, laptop := newVault(t).serve("--max-upload", "1"), newVault(t)
	own := laptop.serve()
	page := own.logIn()
	none := page.connection()
	none.require("state", "not_connected")
	none.require("connection", "<nil>")
	none.require("last_success", "<nil>")

	laptop.connectTo(s, "laptop")
	works := page.eventuallyIs("works")
	works.require("connection.address", s.start.text("url"))
	works.require("connection.name", "laptop")
	works.require("message", "sync works")
	works.require("error", "<nil>")
	if works.text("last_success") == "<nil>" {
		t.Errorf("it works, and the answer is %v", works)
	}

	hash := laptop.json("upload", laptop.write("large.bin", strings.Repeat("x", 3<<19))).text("hash")
	laptop.create("Tree", "--body", "attachment:"+hash)
	needs := page.eventuallyIs("needs_owner")
	needs.require("need_owner", "1")
	needs.require("waiting.0.file", hash)
	needs.require("waiting.0.error", "over_limit")
	needs.require("waiting.0.needs_owner", "true")

	device := needs.text("connection.device_id")
	s.succeed("device", "remove", device)
	laptop.create("Leaf")
	stopped := page.eventuallyIs("stopped")
	stopped.require("error", "unauthorized")
	stopped.require("waiting.0.file", hash) // What was known before stays known.
	stopped.require("notes_to_send", "1")
	for _, part := range []string{"sync has stopped", "knoten disconnect", "knoten connect"} {
		if message := stopped.text("message"); !strings.Contains(message, part) {
			t.Errorf("%q is not in %s", part, message)
		}
	}

	laptop.write("notes.db.connection", `{"token":"knoten_device_0123456789"`)
	damaged := page.eventuallyIs("bad_connection")
	damaged.require("error", "file")
	damaged.require("connection", "<nil>")
	if message := damaged.text("message"); !strings.Contains(message, "knoten disconnect") {
		t.Errorf("got %s", message)
	}

	// A server that cannot be reached.
	s.stop()
	if err := os.Remove(laptop.path("notes.db.connection")); err != nil {
		t.Fatal(err)
	}
	laptop.connectByHand(s.start.text("url"))
	failed := page.eventuallyIs("failed")
	failed.require("error", "unreachable")
	failed.require("last_success", "<nil>")
	failed.require("waiting", "[]")
	own.stop()
	for _, private := range []string{"knoten_", device, "laptop", "Tree", hash, s.start.text("listen")} {
		if strings.Contains(own.log.String(), private) {
			t.Errorf("the log has %q:\n%s", private, own.log)
		}
	}
}

// Without being asked, the server of the laptop would ask the other one again after a minute.
func TestTheOwnerSyncsAtOnce(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t)
	page := laptop.serve().logIn()
	syncNow := func() document {
		t.Helper()
		body := page.require(http.StatusOK, `"syncing":`, "POST", "/api/v1/connection/sync", "", page.cookie)
		return answer{t, "sync now", body, "", 0}.document()
	}
	none := syncNow()
	none.require("state", "not_connected")
	none.require("syncing", "false")

	laptop.connectTo(s, "laptop")
	page.eventuallyIs("works")
	hasEnded := func() bool { return page.connection().text("syncing") == "false" }
	page.eventually("the end of the first sync", hasEnded)
	before := page.connection().text("last_success")
	tree := s.create("Tree", "--body", "An oak.")
	started := time.Now()
	syncNow()
	page.eventually("the end of the sync", hasEnded)
	if after := page.connection(); after.text("last_success") == before || !laptop.hasText(tree, "An oak.") {
		t.Errorf("after the sync the state is %v", after)
	}
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Errorf("it took %v, so it can have come by itself", elapsed)
	}
}

func TestSyncTellsOfConflictNotes(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t)
	laptop.connectTo(s, "laptop")
	tree := laptop.create("Tree", "--body", "A tree.")
	laptop.json("sync").require("conflicts", "0")
	contradict := func(one, other string) {
		t.Helper()
		s.succeed("edit", tree, "--from", s.revision(tree), "--body", one)
		laptop.succeed("edit", tree, "--from", laptop.revision(tree), "--body", other)
	}
	contradict("An oak.", "An elm.")
	laptop.json("sync").require("conflicts", "1")
	contradict("A beech.", "A birch.")
	got := laptop.run("sync")
	for _, part := range []string{"Conflict notes made: 1", "`knoten search conflict`", "web pages"} {
		if got.code != 0 || !strings.Contains(got.output, part) {
			t.Errorf("%q is not in exit code %d with %s%s", part, got.code, got.output, got.errors)
		}
	}
	if found := laptop.run("search", "conflict"); found.code != 0 || strings.Count(found.output, "Tree (conflict") != 2 {
		t.Errorf("the search finds\n%s%s", found.output, found.errors)
	}
	if none := syncResult(sync.Result{}); strings.Contains(none.text, "onflict") {
		t.Errorf("without a conflict it says %s", none.text)
	}
	s.stop()
}
