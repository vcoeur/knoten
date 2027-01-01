package cli

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// commandCase runs a command in a vault, once for people and once with --json, each time in its own copy of the vault.
type commandCase struct {
	command   string
	arguments func(*home) []string // What follows the name of the command.
	text      string               // A part of what people see.
	json      map[string]string    // Fields of the JSON document.
}

func fixed(arguments ...string) func(*home) []string {
	return func(*home) []string { return arguments }
}

var commandCases = []commandCase{
	{"status", fixed(), "encrypted", map[string]string{"encrypted": "true", "notes": "5", "trash": "1", "inbox": "3", "agent": "<nil>", "access": "owner"}},
	{"version", fixed(), "knoten", map[string]string{}},
	{"licenses", fixed(), "The licenses of knoten", map[string]string{"licenses": "The licenses of knoten\n"}},
	{"schema", fixed(), "  web  (1 note)\n    for       A page on a website\n    requires  url\n", map[string]string{"today": "journal",
		"kinds.0.kind": "source", "kinds.0.notes": "1", "kinds.0.types.4.type": "web", "kinds.0.types.4.notes": "1", "kinds.0.types.4.requires.0": "url", "kinds.1.requires.0": "source", "kinds.1.suggests.0": "location",
		"kinds.3.types.3.type": "topic", "kinds.3.types.3.notes": "1", "kinds.4.kind": "inbox", "kinds.4.types": "[]", "properties.authors.form": "link", "properties.authors.to.types.0": "person",
		"properties.authors.fixed": "false", "properties.date.fixed": "true", "properties.date.to": "<nil>"}},
	{"schema commands", fixed(), "rename NOTE TITLE", map[string]string{"flags.0.name": "--access"}},
	{"problems", fixed(), "Oak\n    url, \"oak\": this is not a web address", map[string]string{"data.0.title": "Oak", "data.0.problems.0.property": "url", "data.0.problems.0.reason": "not_a_url",
		"data.0.problems.0.value": "oak", "data.0.problems.0.message": "url, \"oak\": this is not a web address that starts with http:// or https://", "data.0.more_problems": "0", "total": "1"}},
	{"read", fixed("Trees"), "properties  {\"height\":1.50,\"type\":\"topic\"}", map[string]string{"title": "Tree", "kind": "entity", "body": "See [[Leaf|leaves]] and [[Nowhere]] #wood", "aliases.0": "Trees",
		"properties.height": "1.50", "deleted": "<nil>", "hidden": "false"}},
	{"list", fixed("--tag", "#wood", "--limit", "1"), "1 of 2", map[string]string{"data.0.title": "Leaf", "total": "2"}},
	{"search", fixed("lea", "--kind", "entity"), "See [[Leaf|leaves]]", map[string]string{"data.0.title": "Tree", "data.0.excerpt": "See [[Leaf|leaves]] and [[Nowhere]] #wood", "total": "1"}},
	{"links", fixed("Tree"), "leads nowhere", map[string]string{"data.0.note.title": "Leaf", "data.0.text": "leaves", "data.1.target": "Nowhere", "data.1.note": "<nil>", "total": "2"}},
	{"backlinks", fixed("Leaf"), "Tree", map[string]string{"data.0.title": "Tree", "total": "1"}},
	{"graph", fixed("Tree"), "Tree  →  Leaf", map[string]string{"nodes.0.title": "Tree", "nodes.0.distance": "0", "nodes.1.title": "Leaf", "nodes.1.distance": "1"}},
	{"unresolved", fixed(), "[[Nowhere]]", map[string]string{"data.0.target": "Nowhere", "data.0.from.title": "Tree", "total": "1"}},
	{"tags", fixed(), "2  #wood", map[string]string{"data.0.tag": "wood", "data.0.notes": "2", "total": "1"}},
	{"kinds", fixed(), "1  entity", map[string]string{"data.0.kind": "entity", "data.0.notes": "1", "data.1.kind": "inbox", "total": "3"}},
	{"duplicates", fixed(), "Twin", map[string]string{"data.0.notes.0.title": "Twin", "data.0.notes.0.hidden": "true", "data.0.notes.1.title": "Twin", "total": "1"}},
	{"create", fixed("New", "--body", "text", "--alias", "a", "--alias", "b", "--set-property", "type=person", "--kind", "entity"), `Created "New"`, map[string]string{"title": "New", "kind": "entity"}},
	{"edit", func(h *home) []string {
		return []string{"Tree", "--from", h.revision("Tree"), "--body", "See [[Leaf]] #wood", "--set-property-json", "width=[2]", "--unset-property", "height"}
	}, `Saved "Tree"`, map[string]string{"title": "Tree"}},
	{"append", fixed("Leaf", "--body", "more"), `Added to "Leaf"`, map[string]string{"title": "Leaf"}},
	{"rename", fixed("Leaf", "Foliage"), `Renamed to "Foliage"`, map[string]string{"title": "Foliage"}},
	{"delete", fixed("Leaf"), "Moved to the trash", map[string]string{"title": "Foliage"}},
	{"trash", fixed(), "Foliage", map[string]string{"data.0.title": "Foliage", "data.1.title": "Old", "total": "2"}},
	{"restore", fixed("Foliage", "--title", "Leaf"), `Restored "Leaf"`, map[string]string{"title": "Leaf", "deleted": "<nil>"}},
	{"purge", fixed("Old", "--yes"), `Removed "Old" for good`, map[string]string{}},
	{"hide", fixed("Leaf"), "Hidden from agents", map[string]string{"hidden": "true"}},
	{"unhide", fixed("Leaf"), "Agents can see", map[string]string{"hidden": "false", "changed": "true"}},
	{"history", fixed("Tree"), "owner", map[string]string{"data.0.author": "owner", "data.1.parent": "<nil>", "total": "2"}},
	{"history show", func(h *home) []string { return []string{h.json("history", "Tree").text("data.1.revision")} }, "See [[Leaf|leaves]]",
		map[string]string{"title": "Tree", "kind": "entity", "body": "See [[Leaf|leaves]] and [[Nowhere]] #wood", "author": "owner"}},
	{"revert", func(h *home) []string { return []string{"Tree", h.json("history", "Tree").text("data.1.revision")} }, `Reverted "Tree"`, map[string]string{"title": "Tree"}},
	{"upload", func(h *home) []string { return []string{h.write("a [b].png", "content of a file")} }, "![a \\[b\\].png](attachment:", map[string]string{"name": "a [b].png",
		"media_type": "image/png", "size": "17"}},
	{"download", func(h *home) []string {
		return []string{"attachment:" + h.json("upload", h.path("a [b].png")).text("hash")}
	}, "Saved 17 bytes", map[string]string{"name": "a [b].png", "size": "17"}},
	{"attachments clean", fixed("--yes"), "0 unused files", map[string]string{"removed": "0"}},
	{"inbox add", fixed("A quick thought"), "a-quick-thought", map[string]string{"kind": "inbox"}},
	{"inbox list", fixed(), "a-quick-thought", map[string]string{"data.0.kind": "inbox", "total": "4"}},
	{"backup", fixed("copy.db"), "Copied and checked", map[string]string{}},
	{"backup restore", fixed("copy.db", "--yes"), "To undo this", map[string]string{"encrypted": "true", "key_changed": "false"}},
	{"check", fixed(), "No problem", map[string]string{"ok": "true", "total": "0"}},
	{"repair", fixed(), "built again", map[string]string{"ok": "true"}},
	{"convert", func(h *home) []string { h.importOld("Kim Scott", "person"); return nil }, "  person → entity of the type person\n", map[string]string{
		"complete": "true", "dry_run": "false", "notes": "1", "changes.0.old_kind": "person", "changes.0.kind": "entity", "changes.0.type": "person", "changes.0.notes": "1",
		"to_repair.total": "1", "to_repair.data.0.title": "Oak", "to_repair.data.0.problems.0.property": "url"}},
	{"compact", fixed(), "The database had", map[string]string{}},
	{"skill install", fixed("--project"), "Installed", map[string]string{"replaced": "false"}},
	{"skill status", fixed(), "current", map[string]string{"data.0.installed": "false", "data.1.current": "true", "total": "3"}},
	{"token create", fixed("helper", "--access", "append", "--expires", "2099-01-31"), "It is not shown again", map[string]string{"name": "helper", "access": "append", "revoked": "<nil>", "last_used": "<nil>"}},
	{"token list", fixed(), "helper", map[string]string{"data.0.name": "helper", "total": "1"}},
	{"token revoke", fixed("helper"), "is revoked", map[string]string{"name": "helper"}},
	{"device list", fixed(), "There is no device", map[string]string{"total": "0"}},
	{"device add", fixed("--public-url", "https://notes.example.org/"), "for 10 minutes", map[string]string{}},
	{"device remove", func(h *home) []string { h.pair("laptop"); return []string{"laptop"} }, "The notes that are on it stay there", map[string]string{"name": "laptop"}},
	// These four follow each other, with one server for each run of the list.
	{"connect", func(h *home) []string {
		return []string{newVault(h.T).serve().pairingCode(), "--yes", "--name", "laptop"}
	}, "Nothing was exchanged yet", map[string]string{"name": "laptop"}},
	{"sync", fixed(), "0 notes and 0 files received", map[string]string{"notes_received": "0", "compared_all": "false", "more_waiting": "0"}},
	{"sync status", fixed(), "Has synced  yes", map[string]string{"connection.name": "laptop", "has_synced": "true", "notes_to_send": "0", "notes_to_hide": "0",
		"notes_to_receive": "0", "files_to_receive": "0", "more_problems": "0"}},
	{"disconnect", fixed(), "Every note stays here", map[string]string{"disconnected": "true", "connection.name": "laptop"}},
	{"password remove", fixed(), "There was no password", map[string]string{"removed": "false"}},
	{"init", fixed("--database", "another.db"), "Keep a copy of the key", map[string]string{"encrypted": "true", "key_created": "false"}},
}

func commandVault(t *testing.T) *home {
	h := newVault(t)
	h.create("Tree", "--kind", "entity", "--set-property", "type=topic", "--alias", "Trees", "--set-property-json", "height=1.50", "--body", "See [[Leaf|leaves]] and [[Nowhere]] #wood")
	h.create("Leaf", "--body", "Green. #wood")
	h.create("Twin", "--hidden")
	h.with(agentVariable + "=helper").create("Twin")
	h.create("Old")
	h.succeed("delete", "Old")
	h.json("edit", "Leaf", "--from", h.revision("Leaf"), "--body", "Green #wood")
	h.createMisfit("Oak")
	return h
}

// createMisfit makes a note of the type web whose url is "oak", at a moment when the schema allows that.
func (h *home) createMisfit(title string, flags ...string) {
	h.Helper()
	opened := h.openStore()
	defer opened.Close()
	notebook, err := notes.New(h.Context(), opened)
	if err != nil {
		h.Fatal(err)
	}
	setForm := func(form notes.Form) {
		schema, revision, err := notebook.Schema(h.Context(), notes.Owner())
		if err != nil {
			h.Fatal(err)
		}
		schema.Properties["url"] = notes.PropertyRule{Form: form, Several: true}
		if _, err := notebook.SaveSchema(h.Context(), notes.Owner(), revision, schema); err != nil {
			h.Fatal(err)
		}
	}
	setForm(notes.FormText)
	h.create(append([]string{title, "--kind", "source", "--set-property", "type=web", "--set-property", "url=oak"}, flags...)...)
	setForm(notes.FormURL)
}

func (h *home) removeType(name string) {
	h.Helper()
	opened := h.openStore()
	defer opened.Close()
	notebook, err := notes.New(h.Context(), opened)
	if err != nil {
		h.Fatal(err)
	}
	schema, revision, err := notebook.Schema(h.Context(), notes.Owner())
	if err != nil {
		h.Fatal(err)
	}
	delete(schema.Types, name)
	if _, err := notebook.SaveSchema(h.Context(), notes.Owner(), revision, schema); err != nil {
		h.Fatal(err)
	}
}

// importOld makes a note as version 1 left it. Its id comes from the title.
func (h *home) importOld(title, kind string) {
	h.Helper()
	opened := h.openStore()
	defer opened.Close()
	notebook, err := notes.New(h.Context(), opened)
	if err != nil {
		h.Fatal(err)
	}
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	hash := sha256.Sum256([]byte(title))
	_, err = notebook.Import(h.Context(), notes.Owner(), notes.Imported{ID: fmt.Sprintf("00000000-0000-4000-8000-%x", hash[:6]), Created: day, Updated: day,
		Content: notes.Content{Title: title, Kind: kind, Body: "A text."}})
	if err != nil {
		h.Fatal(err)
	}
}

func TestCommandsForPeople(t *testing.T) {
	h := commandVault(t)
	for _, test := range commandCases {
		got := h.succeed(append(strings.Fields(test.command), test.arguments(h)...)...)
		if !strings.Contains(got, test.text) || !strings.HasSuffix(got, "\n") {
			t.Errorf("%s: %q is not in\n%s", test.command, test.text, got)
		}
	}
}

func TestCommandsInJSON(t *testing.T) {
	h := commandVault(t)
	for _, test := range commandCases {
		found := h.json(append(strings.Fields(test.command), test.arguments(h)...)...)
		for path, want := range test.json {
			found.require(path, want)
		}
	}
	if got := h.readFile(h.path("work/a [b].png")); got != "content of a file" {
		t.Errorf("the downloaded file holds %q", got)
	}
	if got := h.readFile(h.path("work/.agents/skills/knoten/SKILL.md")); got != skillText {
		t.Errorf("the installed skill has %d bytes, want %d", len(got), len(skillText))
	}
}

func TestEveryCommandHasAJSONTest(t *testing.T) {
	tested, existing := []string{"serve", "open", "password set"}, []string{} // These have tests of their own.
	for _, test := range commandCases {
		tested = append(tested, test.command)
	}
	for _, command := range realCommands(newProgram(os.Stdin, io.Discard, io.Discard).commands()) {
		existing = append(existing, strings.TrimPrefix(command.CommandPath(), "knoten "))
	}
	slices.Sort(tested)
	slices.Sort(existing)
	if tested = slices.Compact(tested); !slices.Equal(tested, existing) {
		t.Errorf("tested: %q\nexisting: %q", tested, existing)
	}
}

// The notebook gives a long history in pages, and the command shows all of it.
func TestAHistoryLongerThanAPage(t *testing.T) {
	h := newVault(t)
	id := h.create("Tree")
	opened := h.openStore()
	defer opened.Close()
	notebook, err := notes.New(t.Context(), opened)
	if err != nil {
		t.Fatal(err)
	}
	const total = notes.MaxPageSize + 2
	for range total - 1 {
		if _, err := notebook.Append(t.Context(), notes.Owner(), id, "x"); err != nil {
			t.Fatal(err)
		}
	}
	history := h.json("history", id)
	history.require("total", strconv.Itoa(total))
	revisions := map[string]bool{}
	for position := range total {
		revisions[history.text(fmt.Sprintf("data.%d.revision", position))] = true
	}
	if len(revisions) != total {
		t.Errorf("%d different revisions, want %d", len(revisions), total)
	}
	if lines := strings.Count(h.succeed("history", id), "\n"); lines != total {
		t.Errorf("%d lines, want %d", lines, total)
	}
}
