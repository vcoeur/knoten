package store

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3"
)

// pythonRow is a row as the Python version reads it.
type pythonRow struct {
	ID, Path     string
	FileName     string
	Frontmatter  string `json:"frontmatter_json"`
	TextHash     string `json:"body_sha256"`
	Permissions  string
	Restricted   int
	Synced       int
	Rejected     string `json:"push_rejected_at"`
	Pending      int    `json:"pending_remote_delete"`
	Created      string `json:"created_at"`
	Updated      string `json:"updated_at"`
	Deleted      string `json:"deleted_at"`
	StoredName   string `json:"storage_key"`
	OriginalName string `json:"original_name"`
	MediaType    string `json:"content_type"`
}

type pythonFixture struct {
	Database, Log             string
	Notes, Trash, Attachments []pythonRow
}

func (r pythonRow) note() PythonNote {
	note := PythonNote{ID: r.ID, Path: r.Path, FileName: r.FileName, Frontmatter: r.Frontmatter, TextHash: r.TextHash, Permissions: r.Permissions,
		Created: pythonDate(r.Created), Updated: pythonDate(r.Updated)}
	if r.Deleted != "" {
		note.IsDeleted, note.Deleted, note.IsUnsent = true, pythonDate(r.Deleted), r.Pending == 1
		return note
	}
	note.IsPlaceholder, note.IsUnsent, note.IsRejected = r.Restricted == 1, r.Synced == 0, r.Rejected != ""
	return note
}

// loadPythonIndex writes an index that the Python version made, with its write-ahead log, in a new folder.
func loadPythonIndex(t *testing.T) (fixture pythonFixture, path string) {
	t.Helper()
	text, err := os.ReadFile("testdata/python-index.json")
	if err == nil {
		err = json.Unmarshal(text, &fixture)
	}
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "index.sqlite")
	for target, packed := range map[string]string{path: fixture.Database, path + "-wal": fixture.Log} {
		compressed, err := base64.StdEncoding.DecodeString(packed)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err := errors.Join(err, os.WriteFile(target, content, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return fixture, path
}

func TestReadPythonIndex(t *testing.T) {
	fixture, path := loadPythonIndex(t)
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	t.Setenv("TMP", temporary)
	folder := filepath.Dir(path)
	before := folderContent(t, folder)
	if runtime.GOOS != "windows" { // Even SQLite could not write there.
		if err := errors.Join(os.Chmod(path, 0o400), os.Chmod(path+"-wal", 0o400), os.Chmod(folder, 0o500)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(folder, 0o700) })
	}
	index, err := ReadPythonIndex(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	requireSameContent(t, before, folderContent(t, folder))
	if left := folderContent(t, temporary); len(left) > 0 {
		t.Errorf("the copy was left behind: %d files", len(left))
	}

	var want PythonIndex
	for _, row := range slices.Concat(fixture.Notes, fixture.Trash) {
		want.Notes = append(want.Notes, row.note())
	}
	for _, row := range fixture.Attachments {
		want.Attachments = append(want.Attachments, PythonAttachment{row.StoredName, row.OriginalName, row.MediaType})
	}
	slices.SortFunc(want.Notes, func(a, b PythonNote) int { return strings.Compare(a.Path, b.Path) })
	if !slices.Equal(index.Notes, want.Notes) || !slices.Equal(index.Attachments, want.Attachments) {
		t.Errorf("got\n%+v\nwant\n%+v", index, want)
	}
	inLog := 0
	for _, note := range index.Notes {
		if note.Created.IsZero() || note.Updated.IsZero() || note.IsDeleted == note.Deleted.IsZero() || note.IsDeleted != strings.HasPrefix(note.Path, ".trash/") {
			t.Errorf("got %+v", note)
		}
		if strings.Contains(note.Path, "in the log") {
			inLog++
		}
	}
	if len(index.Notes) != 11 || len(index.Attachments) != 1 || inLog != 2 {
		t.Errorf("%d notes, %d attachments, %d from the log", len(index.Notes), len(index.Attachments), inLog)
	}
	// The same, without trusting the names of the columns.
	const properties = `{"year": "2026", "empty": "", "height": 1.5, "alive": "true"}`
	for name, want := range map[string]PythonNote{
		"! Tree":              {Frontmatter: properties, Permissions: "ALL", IsUnsent: true},
		"- Été":               {Frontmatter: properties, Permissions: "ALL", IsDeleted: true},
		"! Either/or":         {Frontmatter: "{}", Permissions: "ALL", IsUnsent: true},
		"! Sent":              {Frontmatter: "{}", Permissions: "ALL"},
		"! Refused":           {Frontmatter: "{}", Permissions: "ALL", IsUnsent: true, IsRejected: true},
		"! Deletion not sent": {Frontmatter: "{}", Permissions: "ALL", IsUnsent: true, IsDeleted: true},
		"! Secret":            {Frontmatter: "{}", Permissions: "LIST", IsPlaceholder: true},
	} {
		position := slices.IndexFunc(index.Notes, func(note PythonNote) bool { return note.FileName == name })
		if position < 0 {
			t.Errorf("%s is missing", name)
			continue
		}
		got := index.Notes[position]
		if name == "! Either/or" && got.TextHash != fmt.Sprintf("%x", sha256.Sum256([]byte("A slash.\n"))) || (got.TextHash == "") != got.IsPlaceholder {
			t.Errorf("%s has the hash %q", name, got.TextHash)
		}
		want.TextHash = got.TextHash
		want.ID, want.Path, want.FileName = got.ID, got.Path, name
		want.Created, want.Updated, want.Deleted = got.Created, got.Updated, got.Deleted
		if got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
}

// Older versions have other columns.
func TestReadOldPythonIndex(t *testing.T) {
	_, path := loadPythonIndex(t)
	changeIndex(t, path, `UPDATE sync_meta SET value = '7' WHERE key = 'schema_version';
		ALTER TABLE notes RENAME COLUMN permissions TO mcp_permissions;
		ALTER TABLE trashed_notes RENAME COLUMN permissions TO mcp_permissions;
		ALTER TABLE notes DROP COLUMN synced;
		ALTER TABLE notes DROP COLUMN push_rejected_at;
		ALTER TABLE notes DROP COLUMN push_reject_reason;
		ALTER TABLE trashed_notes DROP COLUMN pending_remote_delete`)
	index, err := ReadPythonIndex(t.Context(), path)
	if err != nil || len(index.Notes) != 11 {
		t.Fatalf("%d notes, %v", len(index.Notes), err)
	}
	for _, note := range index.Notes {
		if note.Permissions == "" || note.IsUnsent || note.IsRejected || note.IsPlaceholder != (note.Permissions == "LIST") {
			t.Errorf("got %+v", note)
		}
	}
}

// changeIndex runs SQL on an index as another program would.
func changeIndex(t *testing.T, path, statements string) {
	t.Helper()
	connection, err := sqlite3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(connection.Exec(statements), connection.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestReadPythonIndexRefuses(t *testing.T) {
	knoten := filepath.Join(t.TempDir(), "notes.db")
	closeStore(t, createStore(t, knoten, Key{}))
	for name, test := range map[string]struct {
		change string // SQL.
		want   error
	}{
		"an old version":    {`UPDATE sync_meta SET value = '6' WHERE key = 'schema_version'`, ErrPythonIndexVersion},
		"a later version":   {`UPDATE sync_meta SET value = '14' WHERE key = 'schema_version'`, ErrPythonIndexVersion},
		"no version":        {`DELETE FROM sync_meta`, ErrNotPythonIndex},
		"a missing table":   {`DROP TABLE trashed_notes`, ErrNotPythonIndex},
		"a missing column":  {`ALTER TABLE attachments DROP COLUMN content_type`, ErrNotPythonIndex},
		"rows without end":  {`DROP TABLE notes; CREATE VIEW notes AS WITH RECURSIVE r(n) AS (VALUES (1) UNION ALL SELECT n + 1 FROM r) SELECT n AS id, n AS path, n AS created_at, n AS updated_at, n AS filename, n AS frontmatter_json, n AS body_sha256, n AS permissions, 0 AS restricted, 1 AS synced FROM r`, ErrNotPythonIndex},
		"a row without end": {`DROP TABLE attachments; CREATE VIEW attachments AS SELECT zeroblob(500000000) AS storage_key, 1 AS original_name, 1 AS content_type`, ErrNotPythonIndex},
	} {
		t.Run(name, func(t *testing.T) {
			_, path := loadPythonIndex(t)
			changeIndex(t, path, test.change)
			before := folderContent(t, filepath.Dir(path))
			index, err := ReadPythonIndex(t.Context(), path)
			if !errors.Is(err, test.want) || len(index.Notes) > 0 {
				t.Errorf("got %v, want %v", err, test.want)
			}
			requireSameContent(t, before, folderContent(t, filepath.Dir(path)))
		})
	}
	other := filepath.Join(t.TempDir(), "other")
	for name, content := range map[string]string{"empty": "", "text": strings.Repeat("text ", 5000), "header only": "SQLite format 3\x00" + strings.Repeat("\xff", 9000)} {
		if err := os.WriteFile(other, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPythonIndex(t.Context(), other); !errors.Is(err, ErrNotPythonIndex) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for path, want := range map[string]error{knoten: ErrNotPythonIndex, t.TempDir(): ErrNotPythonIndex, other + "-missing": ErrMissing} {
		if _, err := ReadPythonIndex(t.Context(), path); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", path, err, want)
		}
	}
	_, path := loadPythonIndex(t)
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, err := ReadPythonIndex(stopped, path); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: got %v", err)
	}
	if err := os.WriteFile(path+"-journal", []byte("a journal"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPythonIndex(t.Context(), path); !errors.Is(err, ErrNotPythonIndex) {
		t.Errorf("with a journal: got %v", err)
	}
}

// Damage anywhere may give an error or wrong text, but never a crash or an endless read.
func TestReadDamagedPythonIndex(t *testing.T) {
	_, path := loadPythonIndex(t)
	changeIndex(t, path, `PRAGMA wal_checkpoint(TRUNCATE)`)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for start := 100; start < len(good); start += len(good) / 40 {
		content := slices.Clone(good)
		for position := start; position < min(start+400, len(content)); position += 7 {
			content[position] ^= 0xff
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPythonIndex(t.Context(), path); err != nil && !errors.Is(err, ErrNotPythonIndex) && !errors.Is(err, ErrPythonIndexVersion) {
			t.Errorf("damage at %d: got %v", start, err)
		}
	}
}

func TestAnotherProgramHoldsTheLock(t *testing.T) {
	t.Parallel() // It waits for as long as knoten does.
	path, key := filepath.Join(t.TempDir(), "notes.db"), GenerateKey()
	holder := createStore(t, path, key)
	waiting, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer waiting.Close()
	transaction, err := holder.database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.Rollback()
	if err := waiting.ReleaseFreeSpace(t.Context()); !errors.Is(err, ErrLocked) {
		t.Errorf("got %v, want %v", err, ErrLocked)
	}
}

func TestCheckKey(t *testing.T) {
	folder := t.TempDir()
	encrypted, plain, key := filepath.Join(folder, "encrypted.db"), filepath.Join(folder, "plain.db"), GenerateKey()
	closeStore(t, createStore(t, encrypted, key))
	closeStore(t, createStore(t, plain, Key{}))
	before := folderContent(t, folder)
	for _, test := range []struct {
		path string
		key  Key
		want error
	}{{encrypted, key, nil}, {encrypted, GenerateKey(), ErrWrongKey}, {encrypted, Key{}, ErrKeyNeeded}, {plain, Key{}, nil}, {plain, key, ErrNotEncrypted}} {
		if err := CheckKey(test.path, test.key); !errors.Is(err, test.want) {
			t.Errorf("%s: got %v, want %v", test.path, err, test.want)
		}
	}
	requireSameContent(t, before, folderContent(t, folder))
}
