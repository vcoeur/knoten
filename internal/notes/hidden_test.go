package notes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// twin is one of two notebooks in which an agent does the same things.
type twin struct {
	*Notebook
	notes []string          // The ids of the agent's notes.
	names map[string]string // Ids are random, so they are compared by the order in which the agent met them.
}

func (w *twin) describe(value any, err error) string {
	encoded, _ := json.Marshal(value)
	return identifier.ReplaceAllStringFunc(fmt.Sprint(string(encoded), " ", err), func(id string) string {
		if _, isKnown := w.names[id]; !isKnown {
			w.names[id] = fmt.Sprint("#", len(w.names))
		}
		return w.names[id]
	})
}

func (w *twin) note(number int) string {
	if len(w.notes) == 0 {
		return "none"
	}
	return w.notes[number%len(w.notes)]
}

var (
	twinTitles = []string{"Plan", "plan", "Été", "Budget", "Secret", "One", "Two"}
	twinWords  = []string{"alpha", "beta", "gamma", "#tag", "#secret", "[[Plan]]", "[[Budget]]", "[[Secret]]", "[[One]]"}
)

const twinFiles = 5

func pick(random *rand.Rand, texts []string) string { return texts[random.IntN(len(texts))] }

func twinFile(number int) (content, hash string) {
	content = fmt.Sprint("file", number%twinFiles)
	sum := sha256.Sum256([]byte(content))
	return content, hex.EncodeToString(sum[:])
}

// An agent does random things in two notebooks. In one of them, the owner works on hidden notes too. Whatever the agent
// gets must be the same in both.
func TestAgentsSeeTheSameWithHiddenNotes(t *testing.T) {
	rounds, steps := 2, 100
	if isFullGate() {
		rounds, steps = 20, 250
	}
	for round := range rounds {
		seed := rand.Uint64()
		t.Run(fmt.Sprint("round ", round), func(t *testing.T) {
			t.Logf("seed %d", seed)
			runTwins(t, rand.New(rand.NewPCG(seed, 0)), steps)
		})
	}
}

func runTwins(t *testing.T, random *rand.Rand, steps int) {
	clock := int64(1_800_000_000_000)
	twins := [2]*twin{}
	for position := range twins {
		twins[position] = &twin{Notebook: newNotebook(t), names: map[string]string{}}
		twins[position].now = func() time.Time { return time.UnixMilli(clock) }
	}
	compare := func(what string, call func(*twin) (any, error)) {
		t.Helper()
		without := twins[0].describe(call(twins[0]))
		if with := twins[1].describe(call(twins[1])); with != without {
			t.Fatalf("%s: with hidden notes:\n%s\nwithout:\n%s", what, with, without)
		}
	}
	agent := Agent("robot", WriteAccess)
	hidden := []string{}
	for step := range steps {
		clock += 1000
		if random.IntN(2) == 0 {
			workOnHiddenNotes(t, random, twins[1].Notebook, &hidden)
		}
		action := random.IntN(13)
		title, body, first, second := pick(random, twinTitles), twinText(random), random.IntN(1000), random.IntN(1000)
		compare(fmt.Sprintf("step %d, action %d", step, action), func(w *twin) (any, error) {
			return w.act(t.Context(), agent, action, title, body, first, second, clock)
		})
		if step%10 == 0 {
			compareEverything(t, agent, first, compare)
		}
	}
	for _, twin := range twins {
		requireHealthy(t, twin.Notebook)
	}
	t.Logf("%d visible notes, %d hidden ones made", len(twins[0].notes), len(hidden))
}

func twinText(random *rand.Rand) (text string) {
	for range 1 + random.IntN(12) {
		text += pick(random, twinWords) + " "
	}
	return text
}

// workOnHiddenNotes may be refused, for example because of a title. That does not matter.
func workOnHiddenNotes(t *testing.T, random *rand.Rand, notebook *Notebook, hidden *[]string) {
	ctx, action := t.Context(), random.IntN(6)
	if action < 2 || len(*hidden) == 0 {
		content, hash := twinFile(random.IntN(twinFiles))
		_, err := notebook.AddAttachment(ctx, Owner(), "hidden.bin", "", strings.NewReader(content))
		must(t, 0, err)
		note, err := notebook.Create(ctx, Owner(), Content{Title: pick(random, twinTitles), Aliases: []string{pick(random, twinTitles)},
			Body: twinText(random) + "attachment:" + hash}, true)
		if err == nil {
			*hidden = append(*hidden, note.ID)
		}
		return
	}
	note, err := notebook.Get(ctx, Owner(), pick(random, *hidden))
	switch {
	case err != nil: // Purged.
	case note.InTrash() && action == 2:
		must(t, 0, notebook.Purge(ctx, Owner(), note.ID, note.RevisionID))
	case note.InTrash():
		notebook.Restore(ctx, Owner(), note.ID, note.RevisionID, pick(random, twinTitles))
	case action == 3:
		notebook.Delete(ctx, Owner(), note.ID, note.RevisionID)
	default:
		notebook.Edit(ctx, Owner(), note.ID, note.RevisionID, Change{Body: pointer(twinText(random)), Title: pointer(pick(random, twinTitles))})
	}
}

func (w *twin) act(ctx context.Context, agent Viewer, action int, title, body string, first, second int, clock int64) (any, error) {
	id := w.note(first)
	current, _ := w.Get(ctx, agent, id)
	content, hash := twinFile(second)
	switch action {
	case 0, 1, 2:
		note, err := w.Create(ctx, agent, Content{Title: title, Body: body}, false)
		if err == nil {
			w.notes = append(w.notes, note.ID)
		}
		return note, err
	case 3:
		return w.Edit(ctx, agent, id, current.RevisionID, Change{Title: &title, Aliases: &[]string{twinTitles[second%len(twinTitles)]}})
	case 4:
		return w.Delete(ctx, agent, id, current.RevisionID)
	case 5:
		return w.Restore(ctx, agent, id, current.RevisionID, []string{"", title}[second%2])
	case 6:
		return w.Append(ctx, agent, id, body)
	case 7, 8:
		return w.AddAttachment(ctx, agent, "mine "+title, "", strings.NewReader(content))
	case 9:
		found, _ := w.Revisions(ctx, agent, id, Page{})
		history := found.Revisions
		if len(history) == 0 {
			return nil, nil
		}
		return w.Revert(ctx, agent, id, current.RevisionID, history[second%len(history)].ID)
	case 10: // A guess: is this file here?
		return w.Append(ctx, agent, id, "attachment:"+hash)
	}
	// The number of files that are removed is only for the owner.
	_, err := w.RemoveUnusedAttachments(ctx, Owner(), time.UnixMilli(clock-5000))
	return nil, err
}

func compareEverything(t *testing.T, agent Viewer, number int, compare func(string, func(*twin) (any, error))) {
	t.Helper()
	ctx := t.Context()
	compare("list", func(w *twin) (any, error) { return w.List(ctx, agent, Filter{}, Page{Offset: 1}) })
	compare("trash", func(w *twin) (any, error) { return w.Trash(ctx, agent, Page{}) })
	compare("equal titles", func(w *twin) (any, error) { return w.EqualTitles(ctx, agent) })
	compare("kinds", func(w *twin) (any, error) { return w.Kinds(ctx, agent, WholeList) })
	compare("tags", func(w *twin) (any, error) { return w.Tags(ctx, agent, WholeList) })
	compare("unresolved links", func(w *twin) (any, error) { return w.UnresolvedLinks(ctx, agent, WholeList) })
	compare("links", func(w *twin) (any, error) { return w.Links(ctx, agent, w.note(number)) })
	compare("backlinks", func(w *twin) (any, error) { return w.Backlinks(ctx, agent, w.note(number), WholeList) })
	compare("history", func(w *twin) (any, error) { return w.Revisions(ctx, agent, w.note(number), Page{Offset: 1, Limit: 3}) })
	for _, query := range []string{"alpha", "beta ga", "sec", "budget"} {
		compare("search", func(w *twin) (any, error) { return w.Search(ctx, agent, query, Filter{}, Page{Limit: 5}) })
	}
	for file := range twinFiles {
		_, hash := twinFile(file)
		compare("attachment", func(w *twin) (any, error) { return w.Attachment(ctx, agent, hash) })
	}
	for _, title := range twinTitles {
		compare("resolve", func(w *twin) (any, error) { return w.Resolve(ctx, agent, title) })
		compare("resolve in the trash", func(w *twin) (any, error) { return w.ResolveTrashed(ctx, agent, title) })
		compare("close titles", func(w *twin) (any, error) { return w.CloseTitles(ctx, agent, title+"s") })
	}
}
