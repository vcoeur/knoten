package notes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// If this fails, a change to this package or to a library finds other links, tags or words in the same text. Raise
// derivedRules, so that existing databases are updated, and then change the expected value.
func TestDerivedDataIsAsInItsVersion(t *testing.T) {
	const wantRules, want = 1, "715167319d836f73eb2c8acd301d62763eba8f753c6fed0d5712d99cf3388ef0"
	var found strings.Builder
	for _, body := range append(ordinaryPieces, strings.Join(ordinaryPieces, ""), strings.Join(ordinaryPieces, " "),
		"Œuvre ẞ ΟΔΟΣ İ ǅ \u212b e\u0301 한국 हिन्दी ½ ᵃ #Œuvre #ΟΔΟΣ #İ [[Straße]] [[ΟΔΟΣ]] [[\u212b]] [[İ]]", strings.Repeat("> ", 60)+"#deep",
		"[["+strings.Repeat("l", MaxNameSize)+"]] [["+strings.Repeat("l", MaxNameSize+1)+"]]") {
		reading := readContent(Content{Body: body})
		fmt.Fprintf(&found, "%q %q %q %q\n", reading.links, reading.linkKeys, reading.tags, reading.foldedBody)
	}
	digest := sha256.Sum256([]byte(found.String()))
	if got := hex.EncodeToString(digest[:]); got != want || derivedRules != wantRules {
		t.Errorf("rules %d give %s", derivedRules, got)
	}
}

// useShortSteps makes every step as short as it can be: one note.
func useShortSteps(t *testing.T) {
	usual := deriveStep
	deriveStep = 0
	t.Cleanup(func() { deriveStep = usual })
}

// outdatedNotebook has 60 notes whose derived data another version computed in another way.
func outdatedNotebook(t *testing.T) (path string, key store.Key) {
	path, key = filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
	notebook := openNotebook(t, path, key, store.Create)
	for number := range 60 {
		note := createNote(t, notebook, fmt.Sprint("Note ", number), fmt.Sprintf("[[Note %d]] #tag word%d", number+1, number))
		edit(t, notebook, note.ID, Change{Title: pointer(fmt.Sprint("Renamed ", number))})
	}
	for _, statement := range []string{
		`UPDATE derived_versions SET version = 'other'`, `UPDATE notes SET title_key = title_key || 'x'`, `UPDATE note_links SET target_key = 'x'`,
		`UPDATE note_aliases SET alias_key = 'x'`, `UPDATE note_tags SET tag = 'x'`, `UPDATE search_owner SET body = 'x'`,
	} {
		executeSQL(t, notebook, statement)
	}
	return path, key
}

func openAgain(t *testing.T, path string, key store.Key) *store.Store {
	t.Helper()
	database, err := store.Open(t.Context(), path, key)
	must(t, database, err)
	t.Cleanup(func() { database.Close() })
	return database
}

func TestOutdatedDerivedDataIsUpdatedAtOpening(t *testing.T) {
	useShortSteps(t)
	path, key := outdatedNotebook(t)

	// An opening that is stopped in the middle leaves work for the next one.
	ctx, cancel := context.WithCancel(t.Context())
	database := openAgain(t, path, key)
	go func() {
		for remaining := 60; remaining > 40; {
			database.Read(t.Context(), func(transaction *sql.Tx) error {
				return transaction.QueryRow(`SELECT count(*) FROM derived_versions WHERE version = 'other'`).Scan(&remaining)
			})
		}
		cancel()
	}()
	_, err := New(ctx, database)
	requireError(t, "a cancelled opening", err, context.Canceled)

	// Two programs open it at once, and a third one keeps saving.
	busy := &Notebook{store: openAgain(t, path, key), now: time.Now, derivedVersion: derivedVersion}
	var openings sync.WaitGroup
	for range 2 {
		database := openAgain(t, path, key)
		openings.Go(func() {
			if _, err := New(t.Context(), database); err != nil {
				t.Error(err)
			}
		})
	}
	for number := range 20 {
		createNote(t, busy, fmt.Sprint("Meanwhile ", number), "")
	}
	openings.Wait()
	requireHealthy(t, busy)
	if len(search(t, busy, Owner(), "word7")) != 1 {
		t.Error("search is not up to date")
	}
}

// A damaged note must not keep the owner from opening the others.
func TestADamagedNoteDoesNotStopTheUpdate(t *testing.T) {
	path, key := outdatedNotebook(t)
	notebook := &Notebook{store: openAgain(t, path, key), now: time.Now, derivedVersion: derivedVersion}
	executeSQL(t, notebook, `UPDATE notes SET aliases = '[' WHERE number = 5`)
	notebook, err := New(t.Context(), notebook.store)
	must(t, notebook, err)
	accused := map[string]bool{}
	problems, err := notebook.Check(t.Context(), Owner())
	for _, problem := range must(t, problems, err) {
		accused[problem.NoteID] = true
	}
	if len(accused) != 1 {
		t.Errorf("one note is damaged, but %d are reported", len(accused))
	}
	requireError(t, "repairing damaged content", notebook.Repair(t.Context(), Owner()), store.ErrDamaged)
	if len(search(t, notebook, Owner(), "word7")) != 1 {
		t.Error("the repair stopped at the damaged note")
	}
}

// A program that has other rules can be running at the same time. What it saves is computed again later.
func TestAnotherVersionThatIsStillRunning(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), store.GenerateKey()
	notebook := openNotebook(t, path, key, store.Create)
	createNote(t, notebook, "First", "")
	other, err := openVersion(t.Context(), openAgain(t, path, key), "other")
	must(t, other, err)
	requireHealthy(t, other)
	createNote(t, notebook, "Second", "")
	problems, err := other.Check(t.Context(), Owner())
	if must(t, problems, err); len(problems) != 1 || !problems[0].Repairable {
		t.Errorf("got %+v", problems)
	}
	again, err := openVersion(t.Context(), openAgain(t, path, key), "other")
	requireHealthy(t, must(t, again, err))
}

// A device with an agent token does not get the revisions made while a note was hidden.
func TestWithheldParentsAreNotDamage(t *testing.T) {
	for name, example := range map[string]struct {
		withheld []int // Positions in a history of 5.
		cut      []int // What came after a withheld one, and is marked.
		problem  string
	}{
		"nothing withheld":      {nil, nil, ""},
		"no start":              {[]int{0, 1}, []int{2}, ""},
		"a gap":                 {[]int{2}, []int{3}, ""},
		"two gaps":              {[]int{1, 3}, []int{2, 4}, ""},
		"a gap that is damage":  {[]int{2}, nil, "is missing: it is the parent"},
		"the end lost":          {[]int{4}, nil, "is missing: it is the latest"},
		"a later one, no gap":   {nil, []int{1}, ""},
		"the end lost, one gap": {[]int{1, 4}, []int{2}, "is missing: it is the latest"},
	} {
		t.Run(name, func(t *testing.T) {
			notebook := newNotebook(t)
			note := createNote(t, notebook, "Note", "0")
			ids := []string{note.RevisionID}
			for number := 1; number < 5; number++ {
				ids = append(ids, edit(t, notebook, note.ID, Change{Body: pointer(fmt.Sprint(number))}).RevisionID)
			}
			dropReferences(t, notebook)
			for _, position := range example.cut {
				var found revision
				err := notebook.read(t.Context(), Owner(), func(s *session) (err error) {
					found, err = s.loadRevision(ids[position])
					return err
				})
				must(t, found, err)
				found.parentID, found.parentWithheld, found.author = "", true, authorWithheld
				executeSQL(t, notebook, `UPDATE revisions SET parent_id = NULL, parent_withheld = 1, author = ?, hash = ? WHERE id = ?`,
					found.author, found.hash(), found.id)
			}
			for _, position := range example.withheld {
				executeSQL(t, notebook, `DELETE FROM revisions WHERE id = ?`, ids[position])
			}
			problems, err := notebook.Check(t.Context(), Owner())
			isFound := example.problem == ""
			for _, problem := range must(t, problems, err) {
				if example.problem == "" {
					t.Errorf("%+v", problem)
				}
				isFound = isFound || strings.Contains(problem.Detail, example.problem)
			}
			if !isFound {
				t.Errorf("not found, only %+v", problems)
			}
		})
	}
}

// A save only computes the current text. A program that saves a note before its turn in a rebuild must not make the rebuild
// skip what only a rebuild computes, such as the dates of aliases.
func TestASaveDuringARebuild(t *testing.T) {
	notebook := newNotebook(t)
	note := createNote(t, notebook, "Note", "")
	edit(t, notebook, note.ID, Change{Title: pointer("New"), Body: pointer("none")})
	for name, statement := range map[string]string{
		"a repair":            `DELETE FROM derived_versions`,
		"an update":           `UPDATE derived_versions SET version = 'older'`,
		"nothing, up to date": `UPDATE derived_versions SET version = version`,
	} {
		executeSQL(t, notebook, `UPDATE note_aliases SET since = 5`)
		executeSQL(t, notebook, statement)
		edit(t, notebook, note.ID, Change{Body: pointer(name)})
		failures, err := notebook.deriveOutdated(t.Context())
		if must(t, failures, err); len(failures) > 0 {
			t.Error(failures)
		}
		problems, err := notebook.Check(t.Context(), Owner())
		if isUpToDate := name == "nothing, up to date"; (len(must(t, problems, err)) > 0) != isUpToDate {
			t.Errorf("%s: %+v", name, problems)
		}
	}
}
