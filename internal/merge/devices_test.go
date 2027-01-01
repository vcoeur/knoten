package merge

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// history plays the exchange between devices and a server for one note. The real one is not in this package.
type history struct {
	versions []Note
	parents  [][]int
	copies   []Note // The separate notes after a conflict.
	server   int
	devices  []int
}

func (h *history) add(note Note, parents ...int) int {
	h.versions = append(h.versions, note)
	h.parents = append(h.parents, parents)
	return len(h.versions) - 1
}

func (h *history) ancestors(version int) map[int]bool {
	found := map[int]bool{version: true}
	for _, parent := range h.parents[version] {
		for ancestor := range h.ancestors(parent) {
			found[ancestor] = true
		}
	}
	return found
}

// sync brings a device and the server to the same version, and tells whether anything changed.
func (h *history) sync(t *testing.T, device int) bool {
	theirs, mine := h.server, h.devices[device]
	inTheirs, inMine := h.ancestors(theirs), h.ancestors(mine)
	switch {
	case theirs == mine:
		return false
	case inTheirs[mine]:
		h.devices[device] = theirs
	case inMine[theirs]:
		h.server = mine
	default:
		common := 0
		for version := range inTheirs {
			if inMine[version] {
				common = max(common, version)
			}
		}
		result := Notes(&h.versions[common], h.versions[theirs], h.versions[mine])
		if (h.versions[theirs].Hidden || h.versions[mine].Hidden) && !result.Note.Hidden {
			t.Error("a hidden note became visible")
		}
		if result.Conflict {
			h.copies = append(h.copies, h.versions[mine])
		}
		merged := h.add(result.Note, theirs, mine)
		h.server, h.devices[device] = merged, merged
	}
	return true
}

// settleInEveryOrder syncs until nothing waits. From here on nobody writes, and whoever syncs first, all come to the same note and stay there.
func (h history) settleInEveryOrder(t *testing.T, check func(order []int, ending history)) {
	for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		ending := h
		ending.versions, ending.parents = slices.Clone(h.versions), slices.Clone(h.parents)
		ending.copies, ending.devices = slices.Clone(h.copies), slices.Clone(h.devices)
		for range 2 { // The first two devices still lack what the later ones merged.
			for _, device := range order {
				ending.sync(t, device)
			}
		}
		for _, device := range order {
			if ending.sync(t, device) {
				t.Errorf("order %v: device %d is not at rest", order, device)
			}
		}
		check(order, ending)
	}
}

// One device gives new names, and the others delete or hide the note. Whenever they sync, a deleted note stays in the trash and gets the
// last names.
func TestNewNamesBesideADeletion(t *testing.T) {
	deleted, all := 0, 0
	repeat(t, 1500, func(t *testing.T, random *rand.Rand) {
		h := history{devices: make([]int, 3)}
		h.add(Note{Title: "T", Kind: "note", Properties: properties(`{"type":"t","p":"x","q":"x"}`)})
		name, isDeleted := "p", false
		for step := range 2 + random.IntN(8) {
			device := random.IntN(3)
			note := h.versions[h.devices[device]].clone()
			switch choice := random.IntN(5); {
			case choice == 0:
				h.sync(t, device)
				continue
			case device == 0 && choice < 3:
				note.Properties["type"] = json.RawMessage(fmt.Sprintf(`"t%d"`, step))
			case device == 0:
				value := note.Properties[name]
				delete(note.Properties, name)
				name = fmt.Sprint("p", step)
				note.Properties[name] = value
			case choice < 3:
				note.Deleted, isDeleted = true, true
			default:
				note.Hidden = true
			}
			h.devices[device] = h.add(note, h.devices[device])
		}
		want := h.versions[h.devices[0]].Properties
		h.settleInEveryOrder(t, func(order []int, ending history) {
			if all++; isDeleted {
				deleted++
			}
			got := ending.versions[ending.server]
			if got.Deleted != isDeleted || !maps.EqualFunc(got.Properties, want, isSameValue) || len(ending.copies) > 0 {
				t.Errorf("order %v: got %+v after %d conflicts, want the properties %s, in the trash: %v", order, got, len(ending.copies), want, isDeleted)
			}
		})
	})
	if deleted == 0 || deleted == all {
		t.Errorf("%d of %d are in the trash, so this test says little", deleted, all)
	}
}

func TestThreeDevicesComeToTheSameNote(t *testing.T) {
	withConflicts, all := 0, 0
	repeat(t, 1500, func(t *testing.T, random *rand.Rand) {
		number := 0
		line := func() string { number++; return fmt.Sprintf("line %d\n", number) }
		start := Note{Title: "T", Kind: "note", Properties: properties(`{"list":["0"]}`)}
		for range 8 {
			start.Body += line()
		}
		h := history{server: 0, devices: make([]int, 3)}
		h.add(start)
		removed := map[string]bool{}
		change := func(device int) {
			note := h.versions[h.devices[device]].clone()
			before := contents(note.Body)
			note.Body = edit(random, note.Body, line)
			for _, line := range before {
				if !slices.Contains(contents(note.Body), line) {
					removed[line] = true
				}
			}
			switch random.IntN(5) {
			case 0:
				number++
				note.Aliases = append(note.Aliases, note.Title)
				note.Title = fmt.Sprint("title ", number)
			case 1:
				note.Hidden = true
			case 2:
				note.Deleted = !note.Deleted
			}
			h.devices[device] = h.add(note, h.devices[device])
		}

		for range 1 + random.IntN(8) {
			if device := random.IntN(3); random.IntN(3) == 0 {
				h.sync(t, device)
			} else {
				change(device)
			}
		}

		h.settleInEveryOrder(t, func(order []int, ending history) {
			all++
			if len(ending.copies) > 0 {
				withConflicts++
			}
			kept := ending.versions[ending.server].Body
			for _, separate := range ending.copies {
				kept += "\n" + separate.Body
			}
			for wanted := 1; wanted <= number; wanted++ {
				line := fmt.Sprint("line ", wanted)
				wasWritten := slices.ContainsFunc(ending.versions, func(n Note) bool { return slices.Contains(contents(n.Body), line) })
				if wasWritten && !removed[line] && !slices.Contains(contents(kept), line) {
					t.Errorf("order %v: %q is lost", order, line)
				}
			}
			isText := func(line string) bool { return line != "" } // Empty lines are put between additions.
			if lines := only(contents(ending.versions[ending.server].Body), isText); len(lines) != len(count(lines)) {
				t.Errorf("order %v: a line is there twice in %q", order, strings.Join(lines, "|"))
			}
		})
	})
	if withConflicts == 0 || withConflicts > all*9/10 {
		t.Errorf("%d of %d have a conflict, so this test says little", withConflicts, all)
	}
}
