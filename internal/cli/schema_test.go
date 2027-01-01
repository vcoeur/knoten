package cli

import (
	"strings"
	"testing"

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
