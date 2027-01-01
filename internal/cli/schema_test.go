package cli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func TestFilters(t *testing.T) {
	h := newVault(t)
	h.create("Kim Scott", "--kind", "entity", "--set-property", "type=person", "--alias", "K. Scott")
	h.create("Radical Candor", "--kind", "source", "--set-property", "type=book", "--set-property-json", `authors=["[[Kim Scott]]"]`, "--set-property", "date=2017-03-14", "--set-property", "place=a=b, c")
	h.create("Another", "--kind", "source", "--set-property", "type=book", "--set-property", "authors=[[Kim Scott]]", "--set-property", "date=2019", "--body", "candor")
	for _, test := range []struct {
		flags string // Separated by |, because a value can have spaces.
		want  string
	}{
		{"--type|book", "Another, Radical Candor"}, {"--type|BOOK|--kind|source", "Another, Radical Candor"}, {"--type|book|--kind|entity", ""}, {"--type|nothing", ""},
		{"--property|authors=Kim Scott|--property|date=2017", "Radical Candor"}, {"--property|authors=k. scott", "Another, Radical Candor"}, {"--property|date=2017-03", "Radical Candor"},
		{"--property|place=a=b, c", "Radical Candor"}, {"--property|date=2017|--property|date=2019", ""}, {"--property|date=' OR 1=1 --", ""}, {"--property|\xff=\xff", ""},
	} {
		flags := strings.Split(test.flags, "|")
		for command, arguments := range map[string][]string{"list": {"list"}, "search": {"search", "candor"}} {
			found := h.json(append(arguments, flags...)...)
			titles := []string{}
			for _, item := range found.get("data").([]any) {
				titles = append(titles, item.(map[string]any)["title"].(string))
			}
			if command == "search" && strings.Contains(test.want, ",") { // The order is another one.
				if len(titles) != 2 {
					t.Errorf("%s %q found %q", command, flags, titles)
				}
			} else if got := strings.Join(titles, ", "); got != test.want {
				t.Errorf("%s %q found %q, want %q", command, flags, got, test.want)
			}
		}
	}
}

func TestAProblemControlsNoTerminal(t *testing.T) {
	h := newVault(t)
	h.createMisfit("Oak", "--set-property", "url=\x1b[2J")
	h.json("problems").require("data.0.problems.0.value", "\x1b[2J")
	if got := h.succeed("problems"); strings.Contains(got, "\x1b") || !strings.Contains(got, "Oak\n    url, ") {
		t.Errorf("got %q", got)
	}
}

func TestManyAndLongProblems(t *testing.T) {
	h := newVault(t)
	h.createMisfit("Oak", "--set-property-json", `url=["`+strings.Repeat("é", 300)+`"`+strings.Repeat(`,"oak"`, 24)+`]`)
	shown := strings.Repeat("é", 50) + "…"
	h.json("problems").require("data.0.problems.0.value", shown)
	h.json("problems").require("data.0.more_problems", "5")
	if text := h.succeed("problems"); strings.Count(text, "    url, ") != 20 || !strings.Contains(text, "    and 5 more\n") || !strings.Contains(text, `url, "`+shown+`": `) {
		t.Errorf("got %s", text)
	}
}

func TestASchemaWithoutNumbers(t *testing.T) {
	schema := notes.Schema{Types: map[string]notes.TypeRule{"idea": {Kind: notes.KindNote}}}
	text := schemaText(exchange.NewSchema(schema, "", nil))
	if !strings.Contains(text, "note  (not counted)\n") || !strings.Contains(text, "  idea  (not counted)\n") || !strings.Contains(text, "\nThe notes are not counted, because that takes too long\n") {
		t.Errorf("got %s", text)
	}
	if text = schemaText(exchange.NewSchema(schema, "", &notes.NoteCounts{})); strings.Contains(text, "not counted") {
		t.Errorf("got %s", text)
	}
}

// Nobody can write notes without the schema, so the command answers even if it has to give up counting.
func TestTheSchemaCommandGivesUpCounting(t *testing.T) {
	h := newVault(t)
	h.create("Tree")
	opened := h.openStore()
	err := opened.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.Exec(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 100)
			INSERT INTO notes (id, revision_id, hidden, created_at, updated_at, title, title_key, kind, aliases, properties, body)
			SELECT 'n' || x, (SELECT revision_id FROM notes LIMIT 1), 0, 1, 1, 't' || x, 't' || x, 'note', '[]',
				'{"many":[' || replace(hex(zeroblob(400000)), '00', '0,') || '0],"type":"idea"}', '' FROM c;
			INSERT OR REPLACE INTO derived_versions SELECT number, (SELECT version FROM derived_versions LIMIT 1) FROM notes`)
		return err
	})
	if err := errors.Join(err, opened.Close()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{agentVariable, accessVariable} {
		t.Setenv(name, "") // So that it is set again after the test.
		os.Unsetenv(name)
	}
	t.Setenv("HOME", h.path("home"))
	ctx, cancel := context.WithTimeoutCause(t.Context(), 400*time.Millisecond, notes.ErrTooSlow)
	defer cancel()
	var output, errorOutput bytes.Buffer
	code := newProgram(strings.NewReader(""), &output, &errorOutput).run(ctx, []string{"schema", "--json", "--database", h.path("notes.db"), "--key-file", h.path("notes.key")})
	schema := answer{t, "knoten schema", output.String(), errorOutput.String(), code}.document()
	schema.require("kinds.2.kind", "note")
	schema.require("kinds.2.notes", "<nil>")
	schema.require("kinds.2.types.1.notes", "<nil>")
	if code != 0 || errorOutput.Len() > 0 {
		t.Errorf("exit code %d, %s", code, errorOutput.String())
	}
}

func TestProblemsPageByPage(t *testing.T) {
	h := newVault(t)
	for _, title := range []string{"First", "Second", "Third"} {
		h.createMisfit(title)
	}
	page := h.json("problems", "--limit", "1", "--offset", "1")
	page.require("total", "3")
	page.require("data.0.title", "Second")
	if text := h.succeed("problems", "--limit", "1", "--offset", "1"); !strings.Contains(text, "1 of 3, from number 2") {
		t.Errorf("got %s", text)
	}
}
