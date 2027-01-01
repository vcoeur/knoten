package merge

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

func properties(text string) map[string]json.RawMessage {
	var read map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &read); err != nil {
		panic(err)
	}
	return read
}

// isSame compares every field, also one that Note gets later. It is not the comparison that Notes uses.
func isSame(note, other Note) bool {
	for _, n := range []*Note{&note, &other} {
		if len(n.Aliases) == 0 {
			n.Aliases = nil
		}
		if len(n.Properties) == 0 {
			n.Properties = nil
		}
	}
	return reflect.DeepEqual(note, other)
}

func base() Note {
	return Note{Title: "Trip", Kind: "note", Body: "a\n\nb\n", Aliases: []string{"Journey", "Rome"},
		Properties: properties(`{"price":1.50,"tags":["x","y"],"year":2026}`)}
}

func TestNotes(t *testing.T) {
	type edit = func(*Note)
	title := func(title string, aliases ...string) edit {
		return func(n *Note) { n.Title, n.Aliases = title, aliases }
	}
	aliases := func(aliases ...string) edit { return func(n *Note) { n.Aliases = aliases } }
	body := func(body string) edit { return func(n *Note) { n.Body = body } }
	set := func(text string) edit { return func(n *Note) { n.Properties = properties(text) } }
	kind := func(kind string) edit { return func(n *Note) { n.Kind = kind } }
	hide := func(n *Note) { n.Hidden = true }
	show := func(n *Note) { n.Hidden = false }
	trash := func(n *Note) { n.Deleted = true }
	restore := func(n *Note) { n.Deleted = false }
	all := func(edits ...edit) edit {
		return func(n *Note) {
			for _, edit := range edits {
				edit(n)
			}
		}
	}
	nothing := all()

	for _, c := range []struct {
		name                         string
		common, theirs, mine, merged edit
		isConflict                   bool // Then merged says what theirs becomes.
	}{
		{"title and text", nothing, title("Travel", "Journey", "Rome", "Trip"), body("a\n\nB\n"),
			all(title("Travel", "Journey", "Rome", "Trip"), body("a\n\nB\n")), false},
		{"both titles", nothing, title("Travel", "Journey", "Rome", "Trip"), title("Tour", "Journey", "Rome", "Trip"),
			title("Travel", "Journey", "Rome", "Trip", "Tour"), false},
		{"the same title", nothing, title("Travel", "Journey", "Rome", "Trip"), title("Travel", "Journey", "Rome", "Trip", "Tour"),
			title("Travel", "Journey", "Rome", "Trip", "Tour"), false},
		{"my title comes before my other aliases", nothing, title("Travel", "Journey", "Rome", "Trip"), title("Tour", "Journey", "Rome", "Trip", "New"),
			title("Travel", "Journey", "Rome", "Trip", "Tour", "New"), false},
		{"my title was an alias that they removed", nothing, title("Travel", "Journey", "Trip"), title("Rome", "Journey", "Trip"),
			title("Travel", "Journey", "Trip", "Rome"), false},
		{"their title is an alias that I added", nothing, title("Travel", "Journey", "Rome"), aliases("Journey", "Rome", "Travel"),
			title("Travel", "Journey", "Rome"), false},
		{"aliases added and removed", nothing, aliases("Rome", "Italy"), aliases("Journey", "Tour"), aliases("Italy", "Tour"), false},
		{"the same alias", nothing, aliases("Journey", "Rome", "Italy"), aliases("Journey", "Rome", "Italy", "Tour"),
			aliases("Journey", "Rome", "Italy", "Tour"), false},
		{"another order of my aliases", nothing, body("A\n\nb\n"), aliases("Rome", "Journey"), all(body("A\n\nb\n"), aliases("Rome", "Journey")), false},
		{"both kinds", nothing, kind("journal"), kind("topic"), kind("journal"), false},
		{"my kind", nothing, body("A\n\nb\n"), kind("topic"), all(body("A\n\nb\n"), kind("topic")), false},

		{"different properties", nothing, set(`{"price":1.50,"tags":["x","y"],"year":2027}`), set(`{"price":1.50,"stars":4.0,"tags":["x","y"],"year":2026}`),
			set(`{"price":1.50,"stars":4.0,"tags":["x","y"],"year":2027}`), false},
		{"the same change of a property", nothing, set(`{"price":2.0,"tags":["x","y"],"year":2026}`), set(`{"price":2.0,"tags":["x","y"]}`),
			set(`{"price":2.0,"tags":["x","y"]}`), false},
		{"another change of the same property", nothing, set(`{"price":2,"tags":["x","y"],"year":2026}`), set(`{"price":3,"tags":["x","y"],"year":2026}`),
			set(`{"price":2,"tags":["x","y"],"year":2026}`), true},
		{"the same number written in another way", nothing, set(`{"price":2,"tags":["x","y"],"year":2026}`), set(`{"price":2.0,"tags":["x","y"],"year":2026}`),
			set(`{"price":2,"tags":["x","y"],"year":2026}`), true},
		{"a property removed and changed", nothing, set(`{"tags":["x","y"],"year":2026}`), set(`{"price":3,"tags":["x","y"],"year":2026}`),
			set(`{"tags":["x","y"],"year":2026}`), true},
		{"a property that is new on both sides", nothing, set(`{"price":1.50,"stars":4,"tags":["x","y"],"year":2026}`), set(`{"price":1.50,"stars":5,"tags":["x","y"],"year":2026}`),
			set(`{"price":1.50,"stars":4,"tags":["x","y"],"year":2026}`), true},
		{"values added to a list and removed", nothing, set(`{"tags":["y","1.50","[,]\""]}`), set(`{"tags":["x","z","1.50"]}`),
			set(`{"tags":["1.50","[,]\"","z"]}`), false},
		{"coordinates", set(`{"at":[48.8,2.3]}`), set(`{"at":[48.8,2.9]}`), set(`{"at":[48.9,2.3]}`), set(`{"at":[48.8,2.9]}`), true},
		{"a list of objects", set(`{"of":[{"n":"salt","g":1}]}`), set(`{"of":[{"n":"salt","g":2}]}`), set(`{"of":[{"n":"salt","g":3}]}`),
			set(`{"of":[{"n":"salt","g":2}]}`), true},
		{"a list that was only texts before", set(`{"of":["x"]}`), set(`{"of":["x","y"]}`), set(`{"of":["x",1]}`), set(`{"of":["x","y"]}`), true},
		{"numbers changed on one side", set(`{"at":[48.8,2.3]}`), set(`{"at":[48.8,2.3],"a":1}`), set(`{"at":[48.9,2.3]}`), set(`{"at":[48.9,2.3],"a":1}`), false},
		{"one of two equal values removed on both sides", set(`{"tags":["x","x"]}`), set(`{"tags":["x","a"]}`), set(`{"tags":["x","b"]}`), set(`{"tags":["x","a","b"]}`), false},
		{"a text that becomes a list on both sides", set(`{"tags":"x"}`), set(`{"tags":["x","a"]}`), set(`{"tags":["x","b"]}`), set(`{"tags":["x","a"]}`), true},
		{"a list that is new on both sides", nothing, set(`{"who":["Ana"]}`), set(`{"who":["Ana","Bo"]}`), set(`{"who":["Ana","Bo"]}`), false},
		{"a list that becomes empty", nothing, set(`{"tags":["x"]}`), set(`{"tags":["y"]}`), set(`{"tags":[]}`), false},
		{"a value twice in a list", nothing, set(`{"tags":["x","y","x"]}`), set(`{"tags":["x","y","z"]}`), set(`{"tags":["x","y","x","z"]}`), false},
		{"a list and a text", nothing, set(`{"tags":"x"}`), set(`{"tags":["x","y","z"]}`), set(`{"tags":"x"}`), true},
		{"a list removed and changed", nothing, set(`{}`), set(`{"tags":["x","y","z"]}`), set(`{}`), true},

		{"hidden there, changed here", nothing, hide, body("A\n\nb\n"), all(hide, body("A\n\nb\n")), false},
		{"hidden here, changed there", nothing, body("A\n\nb\n"), hide, all(hide, body("A\n\nb\n")), false},
		{"hidden here, and a conflict", nothing, body("A1\n\nb\n"), all(hide, body("A2\n\nb\n")), all(hide, body("A1\n\nb\n")), true},
		{"shown there, changed here", hide, show, body("A\n\nb\n"), all(hide, body("A\n\nb\n")), false},
		{"shown there, and nothing here", hide, show, hide, show, false},

		{"trash there, text here", nothing, trash, body("A\n\nb\n"), body("A\n\nb\n"), false},
		{"trash here, text there", nothing, body("A\n\nb\n"), trash, body("A\n\nb\n"), false},
		{"trash there, an alias here", nothing, trash, aliases("Rome"), aliases("Rome"), false},
		{"trash there, hidden here", nothing, trash, hide, all(trash, hide), false},
		{"trash there, another type here", set(`{"type":"a","x":1}`), trash, set(`{"type":"b","x":1}`), all(trash, set(`{"type":"b","x":1}`)), false},
		{"trash here, another type there", set(`{"type":"a","x":1}`), set(`{"type":"b","x":1}`), trash, all(trash, set(`{"type":"b","x":1}`)), false},
		{"trash there, new names here", set(`{"type":"a","x":1,"y":2}`), trash, set(`{"type":"b","y":1,"z":2}`), all(trash, set(`{"type":"b","y":1,"z":2}`)), false},
		{"trash there, a new name and text here", set(`{"x":1}`), trash, all(set(`{"y":1}`), body("A\n\nb\n")), all(set(`{"y":1}`), body("A\n\nb\n")), false},
		{"trash there, a name with another value here", set(`{"x":1}`), trash, set(`{"y":1.0}`), set(`{"y":1.0}`), false},
		{"trash there, a value twice here", set(`{"x":1}`), trash, set(`{"x":1,"y":1}`), set(`{"x":1,"y":1}`), false},
		{"trash there, a first type here", set(`{"x":1}`), trash, set(`{"type":"a","x":1}`), set(`{"type":"a","x":1}`), false},
		{"trash there, no type any more here", set(`{"type":"a","x":1}`), trash, set(`{"x":1}`), set(`{"x":1}`), false},
		{"trash here, hidden there", nothing, hide, trash, all(trash, hide), false},
		{"trash on both sides", nothing, all(trash, body("A\n\nb\n")), trash, all(trash, body("A\n\nb\n")), false},
		{"restored there, hidden here", trash, restore, all(trash, hide), all(restore, hide), false},
		{"trash there after an edit, other text here", nothing, all(trash, body("A1\n\nb\n")), body("A2\n\nb\n"), all(trash, body("A1\n\nb\n")), true},

		{"text in conflict, the rest is not merged", nothing, body("A1\n\nb\n"), all(body("A2\n\nb\n"), kind("topic"), aliases("Rome")), body("A1\n\nb\n"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			common, theirs, mine, want := base(), base(), base(), base()
			c.common(&common)
			for note, edit := range map[*Note]edit{&theirs: c.theirs, &mine: c.mine, &want: c.merged} {
				c.common(note)
				edit(note)
			}
			got := Notes(&common, theirs, mine)
			if got.Conflict != c.isConflict || !isSame(got.Note, want) {
				t.Errorf("got  %+v\nwant %+v, conflict %v", got, want, c.isConflict)
			}
		})
	}
}

func TestNotesWithoutCommonVersion(t *testing.T) {
	for _, c := range []struct {
		name                        string
		edit                        func(*Note) // Of mine.
		conflict, isHidden, inTrash bool
	}{
		{"equal", func(*Note) {}, false, false, true},
		{"line ends", func(n *Note) { n.Body = "a\r\n\r\nb\r\n" }, false, false, true},
		{"hidden", func(n *Note) { n.Hidden = true }, false, true, true},
		{"not in the trash", func(n *Note) { n.Deleted = false }, false, false, false},
		{"text", func(n *Note) { n.Body = "c" }, true, false, true},
		{"text, hidden", func(n *Note) { n.Body, n.Hidden = "c", true }, true, true, true},
		{"title", func(n *Note) { n.Title = "Tour" }, true, false, true},
		{"kind", func(n *Note) { n.Kind = "topic" }, true, false, true},
		{"aliases", func(n *Note) { n.Aliases = nil }, true, false, true},
		{"properties", func(n *Note) { delete(n.Properties, "year") }, true, false, true},
	} {
		theirs, mine, want := base(), base(), base()
		theirs.Deleted, mine.Deleted = true, true
		c.edit(&mine)
		want.Hidden, want.Deleted = c.isHidden, c.inTrash
		if got := Notes(nil, theirs, mine); got.Conflict != c.conflict || !isSame(got.Note, want) {
			t.Errorf("%s: got %+v", c.name, got)
		}
	}
}

func randomNote(random *rand.Rand, from Note) Note {
	some := func() string { return fmt.Sprint(random.IntN(6)) }
	n := from.clone()
	for range random.IntN(4) {
		switch random.IntN(8) {
		case 0:
			n.Title = some()
		case 1:
			n.Kind = some()
		case 2:
			n.Aliases = append(n.Aliases, some())
		case 3:
			if len(n.Aliases) > 0 {
				n.Aliases = slices.Delete(n.Aliases, 0, 1)
			}
		case 4:
			if n.Properties == nil {
				n.Properties = map[string]json.RawMessage{}
			}
			n.Properties[some()] = json.RawMessage(oneOf(random, []string{"1", "1.0", "[1]", "[1,2]", "[2,3,3]", "[]", "null", `["a"]`, `["a","b"]`, `["b","c","c"]`}))
		case 5:
			delete(n.Properties, some())
		case 6:
			n.Hidden = !n.Hidden
		case 7:
			n.Deleted = !n.Deleted
		}
	}
	n.Body = edit(random, n.Body, func() string { return oneOf(random, commonLines) })
	return n
}

func TestRandomNotes(t *testing.T) {
	conflicts, all := 0, 0
	repeat(t, 4000, func(t *testing.T, random *rand.Rand) {
		common := randomNote(random, Note{Title: "T", Body: "a\n\nb\nc\n"})
		theirs, mine := randomNote(random, common), randomNote(random, common)
		copies := []Note{common.clone(), theirs.clone(), mine.clone()}
		result := Notes(&common, theirs, mine)
		all++
		for range 3 { // Go visits the keys of a map in another order each time.
			if again := Notes(&common, theirs, mine); !reflect.DeepEqual(again, result) {
				t.Errorf("%+v, then %+v", result, again)
			}
		}
		twice := theirs.clone() // The merge also cleans the aliases.
		twice.Aliases = slices.DeleteFunc(twice.Aliases, func(alias string) bool { return alias == twice.Title })
		for _, c := range []struct{ theirs, mine, want Note }{{common, mine, mine}, {theirs, common, theirs}, {theirs, theirs, twice}} {
			if isSame(c.theirs, common) && isSame(c.mine, common) {
				continue
			}
			if got := Notes(&common, c.theirs, c.mine); got.Conflict || !isSame(got.Note, c.want) {
				t.Errorf("with only one change: got %+v, want %+v", got, c.want)
			}
		}
		for _, own := range []Note{result.Note, Notes(&common, common, mine).Note, Notes(&common, theirs, common).Note} {
			clear(own.Properties)
			clear(own.Aliases)
		}
		if !reflect.DeepEqual(copies, []Note{common.clone(), theirs.clone(), mine.clone()}) {
			t.Error("the versions were changed")
		}
		if isSame(theirs, common) || isSame(mine, common) {
			return
		}
		merged := Notes(&common, theirs, mine).Note
		if merged.Hidden != (theirs.Hidden || mine.Hidden) {
			t.Errorf("hidden: %v", merged.Hidden)
		}
		if result.Conflict {
			conflicts++
			merged.Hidden = theirs.Hidden
			if !isSame(merged, theirs) {
				t.Errorf("after a conflict, theirs became %+v", merged)
			}
			return
		}
		if slices.Contains(merged.Aliases, merged.Title) {
			t.Errorf("the title is an alias too: %+v", merged)
		}
		if mine.Title != common.Title && mine.Title != merged.Title && !slices.Contains(merged.Aliases, mine.Title) {
			t.Errorf("my title is lost: %+v", merged)
		}
	})
	if conflicts < all/10 || conflicts > all*9/10 {
		t.Errorf("%d of %d are conflicts, so this test says little", conflicts, all)
	}
}
