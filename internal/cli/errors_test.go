package cli

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func TestEveryKindOfError(t *testing.T) {
	h := newVault(t)
	seen := map[string]bool{}
	fails := func(h *home, kind string, arguments ...string) document {
		t.Helper()
		seen[kind] = true
		return h.requireFailure(kind, arguments...)
	}
	h.create("Tree")
	h.create("Leaf")
	h.create("Old")
	h.succeed("delete", "Old")
	h.create("Old")
	h.succeed("delete", "Old")

	fails(h, "usage", "read")
	found := fails(h, "not_found", "read", "Treee")
	found.require("close_titles.0.title", "Tree")
	fails(h, "not_found", "restore", "Tre")
	fails(h, "not_found", "history", "show", "ABC")
	fails(h, "not_found", "revert", "Tree", h.revision("Leaf"))
	fails(h, "not_found", "download", strings.Repeat("0", 64))
	h.succeed("create", "Names a file", "--body", "attachment:"+strings.Repeat("1", 64))
	fails(h, "content_missing", "download", strings.Repeat("1", 64))
	if found = fails(h, "ambiguous", "restore", "old"); found.text("candidates.0.id") == found.text("candidates.1.id") {
		t.Errorf("the candidates are the same: %v", found.value)
	}
	fails(h, "conflict", "delete", "Tree", "--from", "OLD").require("current_revision", h.revision("Tree"))
	fails(h, "title_taken", "create", "TREE").require("taken_by", h.json("read", "Tree").text("id"))
	trashed := h.json("trash").text("data.0.id")
	fails(h, "in_trash", "append", trashed, "--body", "x")
	fails(h, "in_trash", "edit", trashed, "--from", h.revision(trashed), "--body", "x")
	fails(h, "not_in_trash", "restore", h.json("read", "Tree").text("id"))
	fails(h, "not_in_trash", "purge", h.json("read", "Tree").text("id"), "--yes")
	fails(h, "over_limit", "create", strings.Repeat("t", notes.MaxNameSize+1))
	fails(h, "over_limit", "create", "Large", "--body-file", h.write("large.md", strings.Repeat("a", notes.MaxBodySize+1)))
	for _, arguments := range [][]string{{"create", "a#b"}, {"read", "a|b"}, {"create", "A", "--kind", "Two words"}, {"create", "A", "--properties-file", h.write("bad.json", `{"a":1,"a":2}`)},
		{"create", "A", "--set-property-json", "k=nothing"}, {"create", "A", "--set-property-json", `k=1,"other":2`}, {"create", "A", "--batch", h.path("bad.json")}, {"upload", h.path("bad.json"), "--name", "a/b"}} {
		kind := "invalid"
		if arguments[len(arguments)-2] == "--batch" {
			kind = "usage"
		}
		fails(h, kind, arguments...)
	}
	fails(h, "invalid", "create", "--batch", h.path("bad.json"))
	fails(h.with(agentVariable+"=helper"), "forbidden", "purge", "Old", "--yes")
	fails(h, "confirmation_needed", "purge", trashed)
	fails(h, "unavailable", "mcp")
	makeSyncErrors(h, func(kind string, arguments ...string) document { t.Helper(); return fails(h, kind, arguments...) })
	fails(h, "exists", "init")
	fails(h, "exists", "backup", h.path("notes.key"))
	fails(h, "file", "create", "A", "--body-file", "missing.md")
	fails(h, "file", "upload", "missing.md")
	fails(h, "file", "upload", h.folder)
	fails(h, "file", "backup", "missing/copy.db")
	fails(h, "file", "backup", "restore", "missing.db", "--yes")
	fails(h, "no_database", "list", "--database", "missing.db")
	fails(h, "not_a_database", "list", "--database", h.path("bad.json"))
	fails(h, "key", "list", "--key-file", "missing.key")

	opened := h.openStore()
	h.succeed("backup", "copy.db")
	fails(h, "in_use", "backup", "restore", "copy.db", "--yes")
	opened.Close()

	h.succeed("backup", h.path("newer.db"))
	setVersion(t, h, h.path("newer.db"))
	fails(h, "newer_version", "list", "--database", h.path("newer.db"))
	h.write("halfway.db.replaced-2026-01-01-000000", "")
	fails(h, "restore_interrupted", "list", "--database", h.path("halfway.db"))
	fails(h, "restore_interrupted", "init", "--database", h.path("halfway.db"))
	damage(t, h.path("work/copy.db"))
	fails(h, "damaged", "backup", "restore", "copy.db", "--yes")
	fails(h.with("HOME=", "XDG_DATA_HOME=", "LOCALAPPDATA=", databaseVariable+"="), "system", "list")
	seen[kindStopped] = true // TestStopping covers it.
	// Making a real command this slow would take a minute. TestSlowSearchesEnd makes the error itself.
	if kind := kindOf(notes.ErrTooSlow); kind.code == exitUserError {
		seen[kind.name] = true
	}
	for _, kind := range errorKinds {
		if !seen[kind.name] {
			t.Errorf("no test makes the error %s", kind.name)
		}
	}
	h.succeed("check")
}

// setVersion makes a database look as if a later knoten had changed it.
func setVersion(t *testing.T, h *home, path string) {
	t.Helper()
	key, err := store.ReadKeyFile(h.path("notes.key"))
	if err != nil {
		t.Fatal(err)
	}
	opened, err := store.Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	err = opened.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(context.Background(), `PRAGMA user_version=99`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// damage changes some bytes in the middle of a file.
func damage(t *testing.T, path string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for position := len(content) / 2; position < len(content)/2+20000; position += 100 {
		content[position] ^= 0xff
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckReportsDamage(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body-file", h.write("tree.md", strings.Repeat("wood ", 20000))) // Too long for an argument on Windows.
	damage(t, h.path("notes.db"))
	got := h.run("check", "--json")
	if got.code == 0 {
		t.Fatalf("no damage was found: %s", got.output)
	}
	// The damage can also keep the database from being opened.
	if found := got.document(); strings.Contains(got.output, `"ok"`) {
		found.require("ok", "false")
		found.require("data.0.repairable", "false")
	} else {
		got.requireKind("damaged")
	}
}

func TestUsageErrors(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	for _, arguments := range [][]string{
		{"nothing"}, {"read"}, {"read", "a", "b"}, {"read", "--unknown", "a"}, {"list", "--limit", "x"}, {"list", "--limit", "0"}, {"list", "--limit", "501"},
		{"list", "--offset", "-1"}, {"list", "extra"}, {"graph", "Tree", "--depth", "6"}, {"graph", "Tree", "--direction", "up"}, {"history", "show"},
		{"inbox"}, {"inbox", "remove"}, {"attachments"}, {"skill"}, {"create"}, {"create", "A", "--body", "x", "--body-file", "y"}, {"create", "A", "--set-property", "novalue"},
		{"create", "--batch", "x", "--body", "y"}, {"create", "A", "--body-file", "-", "--properties-file", "-"}, {"edit"}, {"edit", "Tree"}, {"edit", "Tree", "--body", "x"},
		{"edit", "Tree", "--from", "R"}, {"edit", "Tree", "--from", "R", "--alias", "a", "--no-aliases"}, {"edit", "--batch", "x", "--from", "R"}, {"append", "Tree"},
		{"inbox", "add"}, {"inbox", "add", "x", "--as-text", "--as-url"}, {"inbox", "add", " "}, {"inbox", "add", "x", "--body-file", "y"}, {"inbox", "add", "x", "--as-url"},
		{"skill", "install", "--user", "--claude"}, {"list", "--database", ""}, {"list", "--access", "read"}, {"list", "--agent", ""}, {"list", "--agent", "a", "--access", "all"},
	} {
		h.requireFailure("usage", arguments...)
	}
	// Without a command, people get help and programs an error.
	h.run("--json").requireKind("usage")
	if help := h.succeed(); !strings.Contains(help, "KNOTEN_DATABASE") {
		t.Errorf("got %s", help)
	}
	// After --, or as the value of a flag, --json is only a text.
	for _, arguments := range [][]string{{"read", "--", "--json"}, {"read", "x", "--agent", "--json"}} {
		if got := h.run(arguments...); got.output != "" || got.code != exitUserError {
			t.Errorf("%s: got %s", got.command, got.output)
		}
	}
	h.run("nothing", "--json=true").requireKind("usage")
}

func TestMessagesHelp(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	buried := h.create("Buried")
	h.succeed("delete", "Buried")
	hidden := h.create("Secret", "--hidden")
	h.succeed("delete", "Secret")
	for _, test := range []struct {
		kind, part string
		arguments  []string
	}{
		{"usage", "`knoten unhide`", []string{"show", "Tree"}},
		{"usage", "`knoten read`", []string{"show", "Tree", "--from", "R"}},
		{"usage", "no command", []string{"help", "nosuch"}},
		{"usage", "no command", []string{"help", "history", "nosuch"}},
		{"unavailable", "knoten check", []string{"help", "verify"}},
		{"usage", "--limit must be a whole number, not \"x\"", []string{"list", "--limit", "x"}},
		{"usage", "`knoten create -- ", []string{"create", "--yes"}},
		{"usage", "`knoten read -- ", []string{"read", "- a list"}},
		{"not_found", buried, []string{"read", "Buried"}},
		{"not_found", hidden, []string{"read", "Secret"}},
	} {
		if message := h.requireFailure(test.kind, test.arguments...).text("message"); !strings.Contains(message, test.part) {
			t.Errorf("%q: %q does not contain %q", test.arguments, message, test.part)
		}
	}
	h.requireFailure("not_found", "read", "Buried").require("in_trash.0.id", buried)
	if got := h.run("list", "--json=maybe"); got.code != exitUserError || !strings.Contains(got.errors, "--json must be true or false") {
		t.Errorf("exit code %d, %s", got.code, got.errors)
	}
	agent := h.with(agentVariable + "=helper")
	agent.requireFailure("not_found", "read", "Buried").require("in_trash.0.id", buried)
	if got := agent.run("read", "Secret", "--json"); strings.Contains(got.output, "trash") {
		t.Errorf("an agent learns of a hidden note: %s", got.output)
	}
	for _, arguments := range [][]string{{"help"}, {"help", "history", "show"}, {"help", "read"}, {"read", "--help"}} {
		if text := h.succeed(arguments...); !strings.Contains(text, "Usage:") {
			t.Errorf("%q: got %s", arguments, text)
		}
	}
	h.succeed("create", "--body", "dash", "--", "--yes")
	h.succeed("read", "--", "--yes")
}

func TestLeftOutCommands(t *testing.T) {
	h := newHome(t)
	for name, reason := range leftOut {
		if message := h.requireFailure("unavailable", name, "argument", "--flag").text("message"); !strings.Contains(message, reason) {
			t.Errorf("%s: got %q", name, message)
		}
	}
}

func TestKeys(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	key := strings.TrimSpace(h.readFile(h.path("notes.key")))
	secret := h.with(keyFileVariable+"="+h.path("missing.key"), store.KeyVariable+"="+key)
	secret.json("list").require("total", "1")
	fails := func(h *home, arguments ...string) {
		t.Helper()
		if got := h.requireFailure("key", arguments...); strings.Contains(got.text("message"), key[:16]) {
			t.Errorf("a part of the key is shown: %v", got.value)
		}
	}
	otherKey := h.path("other.key")
	if err := store.WriteKeyFile(otherKey, store.GenerateKey()); err != nil {
		t.Fatal(err)
	}
	fails(h, "list", "--key-file", otherKey)
	fails(h, "list", "--key-file", h.path("missing.key"))
	fails(h, "list", "--key-file", h.folder)
	fails(h, "list", "--key-file", h.write("malformed.key", key[:60]+"zzzz"))
	fails(h.with(store.KeyVariable+"="+key[:63]), "list")
	fails(h.with(store.KeyVariable+"="+strings.Repeat("0", 64)), "list")
	if runtime.GOOS != "windows" {
		exposed := h.write("exposed.key", key)
		if err := os.Chmod(exposed, 0o644); err != nil {
			t.Fatal(err)
		}
		fails(h, "list", "--key-file", exposed)
	}
	// Someone gives the key where its place is wanted.
	for _, given := range []string{key, key[:63], key[1:], key + "0", key[:20] + "O" + key[21:]} {
		for _, found := range []document{h.requireFailure("usage", "list", "--key-file", given), h.with(keyFileVariable+"="+given).requireFailure("usage", "list"),
			h.requireFailure("usage", "list", "--key", given), h.requireFailure("usage", "list", given), h.requireFailure("not_found", "read", given),
			h.requireFailure("not_found", "history", "show", given), h.requireFailure("no_database", "list", "--database", given),
			h.with(databaseVariable+"="+given).requireFailure("no_database", "list"), h.requireFailure("usage", given)} {
			if message := found.text("message"); strings.Contains(strings.ToLower(message), strings.ToLower(given[1:20])) {
				t.Errorf("something like the key is shown: %s", message)
			}
		}
	}

	// A database without encryption needs no key, even a wrong one, and says so.
	plain := h.with(databaseVariable+"="+h.path("plain.db"), keyFileVariable+"="+h.path("missing.key"), store.KeyVariable+"=malformed")
	plain.json("init", "--plain").require("key_file", "<nil>")
	plain.create("Open")
	plain.json("status").require("encrypted", "false")
	plain.succeed("backup", "plain-copy.db")
	plain.succeed("backup", "restore", "plain-copy.db", "--yes")
}

func TestAMissingDatabaseBesideThePythonVersion(t *testing.T) {
	const hint = "knoten import"
	for _, place := range []string{"index.sqlite", ".env"} {
		h := newHome(t)
		python := h.with("KNOTEN_CACHE_DIR="+h.path("work"), "KNOTEN_CONFIG_DIR="+h.path("work"))
		if message := python.requireFailure("no_database", "list").text("message"); strings.Contains(message, hint) {
			t.Errorf("nothing of the Python version is there: %s", message)
		}
		h.write("work/"+place, "")
		if message := python.requireFailure("no_database", "list").text("message"); !strings.Contains(message, "knoten init") || !strings.Contains(message, hint) {
			t.Errorf("%s: %s", place, message)
		}
		if message := python.requireFailure("no_database", "list", "--database", "other.db").text("message"); strings.Contains(message, hint) {
			t.Errorf("another database was meant: %s", message)
		}
	}

	h := newHome(t)
	settings := "config/knoten"
	switch runtime.GOOS {
	case "windows":
		settings = "data/knoten" // The local folder, not the one of the key.
	case "darwin":
		settings = "home/Library/Application Support/knoten"
	}
	if err := os.MkdirAll(h.path(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	h.write(settings+"/.env", "")
	if message := h.requireFailure("no_database", "list").text("message"); !strings.Contains(message, hint) {
		t.Errorf("the settings are at their usual place: %s", message)
	}
	// A file in the current folder says nothing, also if the usual place is not known.
	h = newHome(t)
	h.write("work/.env", "")
	homeless := h.with("HOME=", "USERPROFILE=", "APPDATA=", "LOCALAPPDATA=", "XDG_CONFIG_HOME=", "XDG_DATA_HOME=", "XDG_CACHE_HOME=")
	if message := homeless.requireFailure("no_database", "list").text("message"); strings.Contains(message, hint) {
		t.Errorf("nothing of the Python version is known: %s", message)
	}
}

func TestInit(t *testing.T) {
	h := newHome(t)
	defaults := h.with(databaseVariable+"=", keyFileVariable+"=")
	defaults.requireFailure("no_database", "list")
	found := defaults.json("init")
	found.require("key_created", "true")
	if runtime.GOOS == "linux" {
		found.require("database", h.path("data/knoten/knoten.db"))
		found.require("key_file", h.path("config/knoten/knoten.key"))
	}
	if info, err := os.Stat(filepath.Dir(found.text("database"))); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("the folder of the database: %v, %v", info, err)
	}
	key := defaults.readFile(found.text("key_file"))
	defaults.create("Tree")
	defaults.requireFailure("exists", "init")
	if defaults.readFile(found.text("key_file")) != key {
		t.Error("the key was replaced")
	}
	// The second database uses the key that is there.
	defaults.json("init", "--database", h.path("second.db")).require("key_created", "false")
	defaults.json("status", "--database", h.path("second.db")).require("notes", "0")
	// A key in the environment is used and never written to a file.
	third := h.with(databaseVariable+"="+h.path("third.db"), keyFileVariable+"="+h.path("third.key"), store.KeyVariable+"="+strings.TrimSpace(key))
	third.json("init").require("key_file", "<nil>")
	third.create("Tree")
	if _, err := os.Stat(h.path("third.key")); !os.IsNotExist(err) {
		t.Errorf("a key file was written: %v", err)
	}
	// Nothing is created when it fails.
	h.with(store.KeyVariable+"=malformed", databaseVariable+"="+h.path("new/notes.db")).requireFailure("key", "init")
	if _, err := os.Stat(h.path("new")); !os.IsNotExist(err) {
		t.Errorf("a folder was created: %v", err)
	}
	// A flag comes before the variable.
	h.json("status", "--database", h.path("second.db"), "--key-file", found.text("key_file")).require("database", h.path("second.db"))
}
