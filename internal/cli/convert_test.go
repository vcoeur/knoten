package cli

import (
	"fmt"
	"strings"
	"testing"
)

func TestConvert(t *testing.T) {
	h := newVault(t)
	if got := h.succeed("convert", "--dry-run"); !strings.HasPrefix(got, "Nothing to convert") || strings.Contains(got, "To repair") {
		t.Errorf("without an old note: %s", got)
	}
	h.importOld("Kim Scott", "person")
	h.succeed("hide", "Kim Scott")
	h.importOld("Deleted", "fleeting")
	h.succeed("delete", "Deleted")
	h.importOld("Evergreen", "permanent")
	for number := range shownPerKind + 2 {
		h.importOld(fmt.Sprint("Source ", number), "source")
	}
	before := h.succeed("list", "--limit", "50")

	plan := h.succeed("convert", "--dry-run")
	for _, want := range []string{"Nothing was changed. A conversion would change 3 notes:\n", "       1  person → entity of the type person\n", "       1  fleeting → inbox\n",
		"Hidden, and they stay hidden: 1 of them\n", "In the trash, and they stay there: 1 of them\n", "does not fit the schema: 12 notes\n", "    type: it is required and missing\n",
		"and 2 more. --json lists them\n"} {
		if !strings.Contains(plan, want) {
			t.Errorf("%q is not in\n%s", want, plan)
		}
	}
	h.json("convert", "--dry-run").require("to_repair.data.11.problems.0.reason", "missing")
	if h.succeed("list", "--limit", "50") != before {
		t.Error("a dry run changed something")
	}
	done := h.succeed("convert")
	if want := strings.NewReplacer("Nothing was changed. A conversion would change 3", "Converted 3", "--json lists them", "`knoten problems` lists them").Replace(plan); done != want {
		t.Errorf("got\n%s\nwant\n%s", done, want)
	}
	again := h.json("convert")
	again.require("notes", "0")
	again.require("to_repair.total", "12")
	h.json("read", "Evergreen").require("properties.old-kind", "permanent")
	h.succeed("check")
}

// A type that the owner has removed is named before the conversion, when it can still be added again.
func TestConvertWithoutAType(t *testing.T) {
	h := newVault(t)
	h.importOld("Leadership", "topic")
	h.removeType("topic")
	if got := h.succeed("convert", "--dry-run"); !strings.Contains(got, "The schema has no type topic any more") || !strings.Contains(got, "topic → inbox") {
		t.Errorf("got %s", got)
	}
	h.json("convert").require("missing_types.0", "topic")
}
