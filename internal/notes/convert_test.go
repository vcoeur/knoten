package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func convert(t *testing.T, notebook *Notebook) Conversion {
	t.Helper()
	done, err := notebook.Convert(t.Context(), Owner())
	return must(t, done, err)
}

// oldNotes has each kind of version 1 with what it becomes. The properties are only written again where they change.
var oldNotes = []struct{ title, kind, properties, body, newKind, newProperties string }{
	{"Kim Scott", "person", `{}`, "", KindEntity, `{"type":"person"}`},
	{"Leadership", "topic", `{"color":"red"}`, "", KindEntity, `{"color":"red","type":"topic"}`},
	{"Colleague", "person", `{"type":"colleague","old-type":1.50}`, "", KindEntity, `{"type":"person","old-type":1.50,"old-type-2":"colleague"}`},
	{"Acme", "person", `{"type":"organization"}`, "", KindEntity, `{"type":"organization"}`},
	{"Listed", "topic", `{"type":["a",5e10384]}`, "", KindEntity, `{"type":"topic","old-type":["a",5e10384]}`},
	{"2026-12-30", "journal", `{}`, "#inbox too", KindNote, `{"type":"journal","date":"2026-12-30"}`},
	{"2026-12-31 Party", "journal", `{"date":"yesterday","type":""}`, "", KindNote, `{"type":"journal","date":"2026-12-31","old-date":"yesterday"}`},
	{"2026-12-29 Written later", "journal", `{"date":"2026-12"}`, "", KindNote, `{"type":"journal","date":"2026-12"}`},
	{"2026-13-45", "journal", `{}`, "", KindNote, `{"type":"journal"}`},
	{"One day", "journal", `{"date":2026}`, "", KindNote, `{"type":"journal","date":2026}`},
	{"2026-12-301", "journal", `{}`, "", KindNote, `{"type":"journal"}`},
	{"Plain", KindNote, `{}`, "[[Kim Scott]]", KindNote, `{"type":"draft"}`},
	{"Empty type", KindNote, `{"type":[" "]}`, "", KindNote, `{"type":"draft"}`},
	{"To sort", KindNote, `{}`, "Look at this #Inbox", KindInbox, `{}`},
	{"Recipe", KindNote, `{"type":"recipe"}`, "", KindNote, `{"type":"recipe"}`},
	{"Sorted", KindNote, `{"type":"idea"}`, "It was in the #inbox", KindNote, `{"type":"idea"}`},
	{"2026-12-30 1200 inbox milk", "fleeting", `{"url":"x"}`, "#inbox\n\nmilk", KindInbox, `{"url":"x"}`},
	{"Evergreen", "permanent", `{"old-kind":"seed"}`, "", KindInbox, `{"old-kind":"seed","old-kind-2":"permanent"}`},
	{"Club", "organization", `{"type":"x"}`, "", KindInbox, `{"old-kind":"organization","type":"x"}`},
	{"Radical Candor", KindSource, `{"authors":"[[Kim Scott]]"}`, "#inbox", KindSource, `{"authors":"[[Kim Scott]]"}`},
	{"A book", KindSource, `{"type":"book","authors":"[[Kim Scott]]"}`, "", KindSource, `{"type":"book","authors":"[[Kim Scott]]"}`},
	{"By a topic", KindSource, `{"type":"book","authors":"[[Leadership]]"}`, "", KindSource, `{"type":"book","authors":"[[Leadership]]"}`},
	{"It says", KindLiterature, `{"source":"[[Radical Candor]]"}`, "", KindLiterature, `{"source":"[[Radical Candor]]"}`},
	{"It said", KindLiterature, `{}`, "", KindLiterature, `{}`},
	{"Odd", KindEntity, `{}`, "", KindEntity, `{}`},
}

func importOldNotes(t *testing.T, notebook *Notebook) (notes []Note) {
	t.Helper()
	for number, old := range oldNotes {
		notes = append(notes, importOld(t, notebook, number+1, Content{Title: old.title, Kind: old.kind, Body: old.body, Properties: propertiesOf(t, old.properties)}))
	}
	return notes
}

var toRepairAfterwards = []string{"2026-12-301: date missing", "2026-13-45: date missing", "By a topic: authors wrong_type [[Leadership]]", "It said: source missing",
	"Odd: type missing", "One day: date not_a_date 2026", "Radical Candor: type missing", "Recipe: type unknown_type recipe"}

func TestConversionOfEachKind(t *testing.T) {
	notebook := newNotebook(t)
	before := importOldNotes(t, notebook)
	content := contentOf(t, notebook)
	plan, err := notebook.PlanConversion(t.Context(), Owner())
	must(t, plan, err)
	if contentOf(t, notebook) != content {
		t.Error("the plan changed something")
	}
	done := convert(t, notebook)
	if !reflect.DeepEqual(done, plan) {
		t.Errorf("the plan was %+v\nand the conversion did %+v", plan, done)
	}
	if got := textsOfMisfits(done.ToRepair.Items); !slices.Equal(got, toRepairAfterwards) || done.ToRepair.Total != len(got) {
		t.Errorf("to repair: %q of %d", got, done.ToRepair.Total)
	}
	changed := 0
	for position, want := range oldNotes {
		note, err := notebook.Get(t.Context(), Owner(), before[position].ID)
		must(t, note, err)
		if note.Kind != want.newKind || note.Properties != propertiesOf(t, want.newProperties) {
			t.Errorf("%s is %s with %s, want %s with %s", want.title, note.Kind, note.Properties, want.newKind, want.newProperties)
		}
		if note.Title != want.title || note.Body != want.body || !note.Updated.Equal(before[position].Updated) {
			t.Errorf("more than the kind and the properties changed: %+v", note)
		}
		history := historyOf(t, notebook, Owner(), note.ID)
		if isChanged := want.kind != want.newKind || want.properties != want.newProperties; isChanged {
			changed++
			if len(history) != 2 || history[0].ParentID != before[position].RevisionID || history[0].Author != authorOwner {
				t.Errorf("the history of %s is %+v", want.title, history)
			}
		} else if len(history) != 1 {
			t.Errorf("%s has %d revisions", want.title, len(history))
		}
	}
	if done.Notes != changed || done.OldValues != 3 || done.Hidden+done.InTrash != 0 || len(done.MissingTypes)+len(done.Refused) != 0 {
		t.Errorf("%d notes changed, and the report is %+v", changed, done)
	}
	if want := (ConvertedNotes{"journal", KindNote, "journal", 6}); !slices.Contains(done.Changes, want) {
		t.Errorf("%+v is not in %+v", want, done.Changes)
	}
	requireHealthy(t, notebook)

	content = contentOf(t, notebook)
	if again := convert(t, notebook); again.Notes != 0 || len(again.Changes) != 0 || again.ToRepair.Total != len(toRepairAfterwards) || contentOf(t, notebook) != content {
		t.Errorf("the second time: %+v", again)
	}
}

func TestConversionOfHiddenAndDeletedNotes(t *testing.T) {
	notebook := newNotebook(t)
	hidden := edit(t, notebook, importOld(t, notebook, 1, Content{Title: "Secret", Kind: "person", Body: "secret"}).ID, Change{Hidden: pointer(true)})
	trashed := deleteNote(t, notebook, importOld(t, notebook, 2, Content{Title: "Gone", Kind: "permanent"}).ID)
	agent := Agent("robot", WriteAccess)
	twin := createAs(t, notebook, agent, Content{Title: "Secret", Kind: KindEntity, Properties: aTopic}, false)
	deleted := importOld(t, notebook, 3, Content{Title: "Same", Kind: "topic"})
	deleteNote(t, notebook, deleted.ID)
	importOld(t, notebook, 4, Content{Title: "Same", Kind: "topic"})
	for _, viewer := range []Viewer{agent, Agent("robot", ReadAccess)} {
		_, err := notebook.Convert(t.Context(), viewer)
		requireError(t, "an agent converts", err, ErrForbidden)
		_, err = notebook.PlanConversion(t.Context(), viewer)
		requireError(t, "an agent asks", err, ErrForbidden)
	}

	done := convert(t, notebook)
	if done.Notes != 4 || done.Hidden != 1 || done.InTrash != 2 || done.ToRepair.Total != 0 {
		t.Errorf("got %+v", done)
	}
	for _, old := range []Note{hidden, trashed} {
		note, err := notebook.Get(t.Context(), Owner(), old.ID)
		if must(t, note, err); note.Hidden != old.Hidden || !note.Deleted.Equal(old.Deleted) || !note.Updated.Equal(old.Updated) || note.Kind == old.Kind {
			t.Errorf("got %+v", note)
		}
	}
	_, err := notebook.Get(t.Context(), agent, hidden.ID)
	requireError(t, "an agent reads the hidden note", err, ErrNotFound)
	if got := search(t, notebook, agent, "secret"); !slices.Equal(got, []string{twin.Title}) {
		t.Errorf("an agent finds %q", got)
	}
	trashed, err = notebook.Get(t.Context(), Owner(), trashed.ID)
	must(t, trashed, err)
	restored, err := notebook.Restore(t.Context(), Owner(), trashed.ID, trashed.RevisionID, "")
	if must(t, restored, err); restored.Kind != KindInbox || restored.Properties != propertiesOf(t, `{"old-kind":"permanent"}`) {
		t.Errorf("restored: %+v", restored)
	}
	requireHealthy(t, notebook)
}

// The owner can change the schema before the conversion.
func TestConversionWithAnotherSchema(t *testing.T) {
	notebook := newNotebook(t)
	for number, kind := range []string{"person", "topic", "journal", KindNote} {
		importOld(t, notebook, number+1, Content{Title: kind, Kind: kind})
	}
	importOld(t, notebook, 9, Content{Title: "Dated", Kind: KindNote, Properties: propertiesOf(t, `{"date":"2026"}`)})
	for _, name := range [][2]string{{"person", "human"}, {"draft", "scrap"}, {"human", "human being"}} {
		_, err := renameType(t, notebook, name[0], name[1])
		must(t, 0, err)
	}
	changeSchema(t, notebook, func(s *Schema) {
		delete(s.Types, "topic")
		s.Types["journal"] = TypeRule{Kind: KindEntity}
		s.Types["scrap"] = TypeRule{Kind: KindNote, Requires: []string{"date", "url"}}
		s.Today = ""
	})
	done := convert(t, notebook)
	if want := []string{"journal", "topic"}; !slices.Equal(done.MissingTypes, want) || done.Notes != 5 {
		t.Errorf("got %+v", done)
	}
	for title, want := range map[string][2]string{"person": {KindEntity, `{"type":"human being"}`}, "topic": {KindInbox, `{"old-kind":"topic"}`},
		"journal": {KindInbox, `{"old-kind":"journal"}`}, KindNote: {KindNote, `{"type":"scrap"}`}, "Dated": {KindNote, `{"type":"scrap","date":"2026"}`}} {
		if note := noteTitled(t, notebook, title); note.Kind != want[0] || note.Properties != propertiesOf(t, want[1]) {
			t.Errorf("%s is %s with %s", title, note.Kind, note.Properties)
		}
	}
	if got := textsOfMisfits(done.ToRepair.Items); !slices.Equal(got, []string{"Dated: url missing", "note: date missing, url missing"}) {
		t.Errorf("to repair: %q", got)
	}
	if again := convert(t, notebook); again.Notes != 0 {
		t.Errorf("the second time: %+v", again)
	}
	// A name that came back after a rename is used as it is.
	changeSchema(t, notebook, func(s *Schema) { s.Types["person"] = TypeRule{Kind: KindEntity} })
	importOld(t, notebook, 10, Content{Title: "Lee", Kind: "person"})
	convert(t, notebook)
	if note := noteTitled(t, notebook, "Lee"); note.Properties != propertiesOf(t, `{"type":"person"}`) {
		t.Errorf("Lee has %s", note.Properties)
	}
	requireHealthy(t, notebook)
}

// A conflict note of the schema has definitions, not values. In version 1, a note of the owner could have this kind.
func TestConversionLeavesConflictsOfTheSchema(t *testing.T) {
	w := newSyncWorld(t, 2)
	for position, device := range w.devices {
		changeSchema(t, device.Notebook, func(s *Schema) { s.Types["book"] = TypeRule{Kind: KindSource, MeantFor: fmt.Sprint(position)} })
	}
	w.settle()
	device := w.devices[0].Notebook
	separate := requireOneConflict(t, w.devices[0], SchemaID)
	err := device.write(t.Context(), Owner(), owner, func(s *session) error {
		_, err := s.save(revision{noteID: newNoteID(s.now), created: s.now, noteCreated: s.now, author: authorOwner, state: state{Content: Content{Title: "Plan of a database", Kind: kindSchema}}}, nil)
		return err
	})
	must(t, 0, err)
	done := convert(t, device)
	if !slices.Equal(done.Changes, []ConvertedNotes{{kindSchema, KindInbox, "", 1}}) {
		t.Errorf("got %+v", done)
	}
	if note := requireOneConflict(t, w.devices[0], SchemaID); note.RevisionID != separate.RevisionID {
		t.Error("the conflict note changed")
	}
}

// One note that is full must not stop the others.
func TestConversionOfANoteAtALimit(t *testing.T) {
	notebook := newNotebook(t)
	title := "Full"
	full := propertiesOf(t, `{"text":"`+strings.Repeat("x", MaxDetailsSize-len(title)-len(`{"text":""}`))+`"}`)
	importOld(t, notebook, 1, Content{Title: title, Kind: "permanent", Properties: full})
	importOld(t, notebook, 2, Content{Title: "Kim", Kind: "person"})
	importOld(t, notebook, 3, Content{Title: "Plain", Kind: KindNote})
	for range 2 {
		done := convert(t, notebook)
		if len(done.Refused) != 1 || done.Refused[0].Title != title || !strings.Contains(done.Refused[0].Reason, "the most is") {
			t.Errorf("got %+v", done.Refused)
		}
		if got := textsOfMisfits(done.ToRepair.Items); !slices.Equal(got, []string{"Full: kind unknown_kind permanent"}) {
			t.Errorf("to repair: %q", got)
		}
	}
	if note := noteTitled(t, notebook, "Plain"); note.Properties != propertiesOf(t, `{"type":"draft"}`) {
		t.Errorf("got %s", note.Properties)
	}
	requireHealthy(t, notebook)
}

func TestConversionCanBeStoppedAnywhere(t *testing.T) {
	setForTest(t, &convertStep, 0)
	whole, notebook := newNotebook(t), newNotebook(t)
	importOldNotes(t, whole)
	importOldNotes(t, notebook)
	want := convert(t, whole)
	converted, stops := 0, 0
	for statements := 1; ; statements += 7 {
		limited, cancel := context.WithCancel(t.Context())
		done, err := notebook.Convert(&stoppingContext{limited, cancel, statements}, Owner())
		cancel()
		converted += done.Notes
		if err == nil {
			break
		}
		stops++
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		requireHealthy(t, notebook)
		if left, err := notebook.PlanConversion(t.Context(), Owner()); must(t, left, err).Notes+converted < want.Notes {
			t.Fatalf("after %d statements, %d notes are converted and %d are left", statements, converted, left.Notes)
		}
	}
	if stops < 10 {
		t.Errorf("only %d stops", stops)
	}
	for _, old := range oldNotes {
		one, other := noteTitled(t, whole, old.title), noteTitled(t, notebook, old.title)
		if one.Kind != other.Kind || one.Properties != other.Properties || len(historyOf(t, whole, Owner(), one.ID)) != len(historyOf(t, notebook, Owner(), other.ID)) {
			t.Errorf("%s is %+v after the stops, and %+v without", old.title, other, one)
		}
	}
}

func TestConversionOnTwoDevices(t *testing.T) {
	w := newSyncWorld(t, 2)
	first, second := w.devices[0], w.devices[1]
	importOldNotes(t, first.Notebook)
	gone := importOld(t, first.Notebook, 100, Content{Title: "Gone", Kind: "person"})
	w.settle()
	must(t, 0, w.round(second))

	// The second device has not heard of the first conversion, and somebody works there.
	convert(t, first.Notebook)
	w.passTime()
	edit(t, second.Notebook, noteTitled(t, second.Notebook, "Plain").ID, Change{Body: pointer("more")})
	deleteNote(t, second.Notebook, gone.ID)
	convert(t, second.Notebook)
	w.settle()
	for _, place := range w.places() {
		conflicts, err := place.OpenConflicts(t.Context(), Owner(), "", Page{})
		if must(t, conflicts, err).Total != 0 {
			t.Errorf("%s has %d conflicts", place.name, conflicts.Total)
		}
		for _, old := range oldNotes {
			note := noteTitled(t, place.Notebook, old.title)
			if note.Kind != old.newKind || note.Properties != propertiesOf(t, old.newProperties) {
				t.Errorf("%s has %s as %s with %s", place.name, old.title, note.Kind, note.Properties)
			}
		}
		if note := noteTitled(t, place.Notebook, "Plain"); note.Body != "more" {
			t.Errorf("%s has lost the edit: %q", place.name, note.Body)
		}
		if got := misfitsOf(t, place.Notebook, Owner()); !slices.Equal(got, toRepairAfterwards) {
			t.Errorf("%s has to repair %q", place.name, got)
		}
		if again := convert(t, place.Notebook); again.Notes != 0 {
			t.Errorf("%s converts again: %+v", place.name, again)
		}
		// A conversion counts as work on the note, so a deletion that it has not heard of is undone.
		if note := getNote(t, place, gone.ID); note.InTrash() || note.Kind != KindEntity {
			t.Errorf("%s has %+v", place.name, note)
		}
	}
}

// The time of the conversion has no limit here, as in TestSpeedOfTheSchema. What matters is how long others wait meanwhile.
func TestSpeedOfTheConversion(t *testing.T) {
	const most = 3 * time.Second
	count := 500
	if isFullGate() {
		count = 5000
	}
	notebook := newNotebook(t)
	fillWithOldNotes(t, notebook, count)
	started := time.Now()
	plan, err := notebook.PlanConversion(t.Context(), Owner())
	t.Logf("plan        %v", time.Since(started).Round(time.Millisecond))
	if must(t, plan, err).Notes != count {
		t.Errorf("%d notes are planned", plan.Notes)
	}
	waits := make(chan time.Duration)
	working, stop := context.WithCancel(t.Context())
	go func() {
		defer close(waits)
		for working.Err() == nil {
			asked := time.Now()
			if _, err := notebook.Capture(t.Context(), Owner(), "thought", "A quick thought"); err != nil {
				t.Errorf("a save beside the conversion: %v", err)
			}
			waits <- time.Since(asked)
			time.Sleep(5 * time.Millisecond)
		}
	}()
	finished := make(chan time.Duration)
	go func() {
		defer stop()
		started := time.Now()
		if done, err := notebook.Convert(t.Context(), Owner()); err != nil || done.Notes != count {
			t.Errorf("%d notes converted, %v", done.Notes, err)
		}
		finished <- time.Since(started)
	}()
	var longest, whole time.Duration
	saves := 0
	for waits != nil || finished != nil {
		select {
		case wait, isOpen := <-waits:
			if !isOpen {
				waits = nil
				continue
			}
			saves++
			longest = max(longest, wait)
		case whole = <-finished:
			finished = nil
		}
	}
	t.Logf("conversion  %v for %d notes, beside %d other saves, which took %v at most", whole.Round(time.Millisecond), count, saves, longest.Round(time.Millisecond))
	if longest > most {
		t.Errorf("somebody waited %v for a save, want at most %v", longest, most)
	}
	requireHealthy(t, notebook)
}

// fillWithOldNotes adds notes of the kinds of version 1 with texts of a usual length.
func fillWithOldNotes(t *testing.T, notebook *Notebook, count int) {
	t.Helper()
	random := rand.New(rand.NewPCG(1, 2))
	kinds := []string{"person", "topic", "journal", KindNote, KindNote, KindNote, "fleeting", "permanent"}
	err := notebook.store.Write(t.Context(), func(transaction *sql.Tx) error { // One transaction, to build it quickly.
		s := notebook.session(t.Context(), transaction, Owner(), nil)
		for number := range count {
			body := syntheticWords(random, 50+random.IntN(500)) + fmt.Sprintf("[[Note %d]] #tag%d", random.IntN(count), random.IntN(40))
			content, err := Content{Title: fmt.Sprint("Note ", number), Kind: kinds[number%len(kinds)], Body: body}.clean()
			if err != nil {
				return err
			}
			if _, err := s.create(revision{noteID: newNoteID(s.now), created: s.now, noteCreated: s.now, author: authorOwner, state: state{Content: content}}); err != nil {
				return err
			}
		}
		return nil
	})
	must(t, 0, err)
}
