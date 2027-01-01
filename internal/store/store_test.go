package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
)

func createStore(t *testing.T, path string, key Key) *Store {
	t.Helper()
	created, err := Create(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { created.Close() })
	return created
}

func closeStore(t *testing.T, opened *Store) {
	t.Helper()
	if err := opened.Close(); err != nil {
		t.Fatal(err)
	}
}

func execute(t *testing.T, target *Store, statement string, arguments ...any) {
	t.Helper()
	err := target.Write(t.Context(), func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(t.Context(), statement, arguments...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// folderContent returns every file below a folder, so that a test can prove that nothing changed.
func folderContent(t *testing.T, folder string) map[string][]byte {
	t.Helper()
	content := map[string][]byte{}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content[path], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func requireSameContent(t *testing.T, before, after map[string][]byte) {
	t.Helper()
	for path := range after {
		if _, existed := before[path]; !existed {
			t.Errorf("%s was created", path)
		}
	}
	for path, content := range before {
		if !bytes.Equal(content, after[path]) {
			t.Errorf("%s was changed or deleted", path)
		}
	}
}

func bothKinds(t *testing.T, test func(t *testing.T, key Key)) {
	t.Run("encrypted", func(t *testing.T) { test(t, GenerateKey()) })
	t.Run("unencrypted", func(t *testing.T) { test(t, Key{}) })
}

func TestEveryConnectionHasTheRequiredSettings(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), key)
		required := map[string]string{
			"journal_mode": "wal", "synchronous": "2", "foreign_keys": "1",
			"busy_timeout": "10000", "checksum_verification": "1", "temp_store": "2",
		}
		for number := range 3 { // Held open together, so the pool must make three.
			connection, err := opened.database.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			for setting, want := range required {
				var got string
				if err := connection.QueryRowContext(t.Context(), `PRAGMA `+setting).Scan(&got); err != nil || got != want {
					t.Errorf("connection %d: %s is %q (%v), want %q", number, setting, got, err, want)
				}
			}
		}
		execute(t, opened, `CREATE VIRTUAL TABLE search USING fts5(body)`)
	})
}

// A connection that finds the first page in the WAL never reads the file header by itself. It must still write
// checksums when it copies other pages from the WAL to the database.
func TestConnectionWritesChecksumsWhenTheFirstPageIsInTheWAL(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), GenerateKey()
	first := createStore(t, path, key)
	execute(t, first, `CREATE TABLE small (content INTEGER)`)
	execute(t, first, `INSERT INTO small VALUES (1)`)

	second, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.database.SetMaxOpenConns(1)
	if _, err := first.database.ExecContext(t.Context(), `PRAGMA wal_checkpoint(FULL)`); err != nil {
		t.Fatal(err)
	}
	execute(t, second, `UPDATE small SET content = 2`) // Changes one page, and not the first.
	if _, err := second.database.ExecContext(t.Context(), `PRAGMA wal_checkpoint(FULL)`); err != nil {
		t.Fatal(err)
	}
	requireChecksumOnEveryPage(t, path, key)
}

func TestOpenReportsWhyItRefuses(t *testing.T) {
	folder := t.TempDir()
	key := GenerateKey()
	in := func(name string) string { return filepath.Join(folder, name) }
	closeStore(t, createStore(t, in("encrypted.db"), key))
	closeStore(t, createStore(t, in("plain.db"), Key{}))

	newer := createStore(t, in("newer.db"), key)
	execute(t, newer, fmt.Sprintf(`PRAGMA user_version=%d`, len(migrations)+1))
	closeStore(t, newer)

	foreign, err := sqlite3.Open(in("foreign.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(foreign.Exec(`CREATE TABLE other (id)`), foreign.Close()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(in("text.txt"), []byte("just text"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := folderContent(t, folder)

	for _, attempt := range []struct {
		name string
		key  Key
		want error
	}{
		{"absent.db", key, ErrMissing},
		{"absent.db", Key{}, ErrMissing},
		{"encrypted.db", Key{}, ErrKeyNeeded},
		{"encrypted.db", GenerateKey(), ErrWrongKey},
		{"plain.db", key, ErrNotEncrypted},
		{"foreign.db", Key{}, ErrNotKnoten},
		{"text.txt", Key{}, ErrNotKnoten},
		{"text.txt", key, ErrNotKnoten},
		{".", Key{}, ErrNotKnoten},
		{"newer.db", key, ErrNewerVersion},
	} {
		opened, err := Open(t.Context(), in(attempt.name), attempt.key)
		if !errors.Is(err, attempt.want) {
			t.Errorf("%s with %v: got %v, want %v", attempt.name, attempt.key, err, attempt.want)
		}
		if err == nil {
			opened.Close()
		}
	}
	requireSameContent(t, before, folderContent(t, folder))
}

// Damage in the first page is noticed before anything is written.
func TestDamagedFirstPageIsNoticed(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		folder := t.TempDir()
		path := filepath.Join(folder, "notes.db")
		closeStore(t, createStore(t, path, key))
		healthy, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, offset := range []int{0, 16, 20, 28, 60, 68, 100, 1000, 2048, pageSize - 1} {
			damaged := bytes.Clone(healthy)
			damaged[offset] ^= 4
			if err := os.WriteFile(path, damaged, 0o600); err != nil {
				t.Fatal(err)
			}
			const checksumMark = 20 // Without it the page is not verified, which only Open notices.
			if err := CheckKey(path, key); err == nil && offset != checksumMark {
				t.Errorf("CheckKey did not notice damage at byte %d", offset)
			}
			opened, err := Open(t.Context(), path, key)
			if err == nil {
				opened.Close()
				t.Errorf("Open did not notice damage at byte %d", offset)
			}
			requireSameContent(t, map[string][]byte{path: damaged}, folderContent(t, folder))
		}
	})
}

func TestDatabaseWithoutChecksumsIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	connection, err := sqlite3.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	err = connection.Exec(fmt.Sprintf(`PRAGMA application_id=%d; CREATE TABLE other (id)`, applicationID))
	if err := errors.Join(err, connection.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), path, Key{}); !errors.Is(err, ErrNotKnoten) {
		t.Errorf("got %v, want %v", err, ErrNotKnoten)
	}
}

func TestPathMayHoldAnyCharacter(t *testing.T) {
	name := "my notes+é%20&key=1#?.db"
	if runtime.GOOS == "windows" {
		name = strings.ReplaceAll(name, "?", "")
	}
	bothKinds(t, func(t *testing.T, key Key) {
		folder := t.TempDir()
		opened := createStore(t, filepath.Join(folder, name), key)
		if err := opened.Backup(t.Context(), filepath.Join(folder, "backup of "+name)); err != nil {
			t.Fatal(err)
		}
		closeStore(t, opened)
		if files := folderContent(t, folder); len(files) != 2 || files[filepath.Join(folder, name)] == nil {
			t.Errorf("unexpected files: %d", len(files))
		}
	})
}

func TestDatabaseAddress(t *testing.T) {
	for path, want := range map[string]string{
		"/home/ada/notes.db":           "file:///home/ada/notes.db?mode=rw&vfs=layer",
		"/my notes+é%20&key=1#?;.db":   "file:///my%20notes+%C3%A9%2520&key=1%23%3F;.db?mode=rw&vfs=layer",
		"C:/Users/Ada Example/n#%?.db": "file:C:/Users/Ada%20Example/n%23%25%3F.db?mode=rw&vfs=layer",
		"c:/notes.db":                  "file:c:/notes.db?mode=rw&vfs=layer",
		"//server/share/notes.db":      "file:////server/share/notes.db?mode=rw&vfs=layer",
		"//?/C:/notes.db":              "file:////%3F/C:/notes.db?mode=rw&vfs=layer",
	} {
		if got := databaseAddress(path, "layer", url.Values{"mode": {"rw"}}); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
}

// A path of Windows starts with a drive letter. Elsewhere, a folder with such a name shows that SQLite gets the path unchanged.
func TestPathThatStartsWithADrive(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		folder := t.TempDir()
		drive, others := folder, []string{`\\?\` + folder, strings.ToLower(folder[:1]) + folder[1:]}
		if runtime.GOOS != "windows" {
			t.Chdir(folder)
			drive, others = "C:", nil
			if err := os.Mkdir(drive, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		// Not with Create, which gives every path its full form.
		if err := createEmptyDatabase(filepath.Join(drive, "notes é#.db"), key); err != nil {
			t.Fatal(err)
		}
		for _, folder := range append(others, drive) {
			if _, err := inspect(filepath.Join(folder, "notes é#.db"), key); err != nil {
				t.Errorf("in %s: %v", folder, err)
			}
			if lock, err := lockFile(filepath.Join(folder, "notes é#.db")); err != nil {
				t.Errorf("in %s: %v", folder, err)
			} else {
				lock.Close()
			}
		}
	})
}

func TestDatabaseFilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits")
	}
	path := filepath.Join(t.TempDir(), "notes.db")
	opened := createStore(t, path, Key{})
	execute(t, opened, `INSERT INTO metadata VALUES ('a', 'b')`)
	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has permissions %v", name, info.Mode().Perm())
		}
	}
}

func TestCreateNeverReplacesAFile(t *testing.T) {
	for _, suffix := range append([]string{""}, sideFileSuffixes...) {
		folder := t.TempDir()
		path := filepath.Join(folder, "notes.db")
		if err := os.WriteFile(path+suffix, []byte("precious"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := folderContent(t, folder)
		if _, err := Create(t.Context(), path, GenerateKey()); !errors.Is(err, ErrDestinationExists) {
			t.Errorf("existing %q: got %v, want %v", suffix, err, ErrDestinationExists)
		}
		requireSameContent(t, before, folderContent(t, folder))
	}
}

func TestWriteSavesAllOrNothing(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), GenerateKey())
	refusal := errors.New("refused")
	err := opened.Write(t.Context(), func(transaction *sql.Tx) error {
		if _, err := transaction.ExecContext(t.Context(), `INSERT INTO metadata VALUES ('a', 'b')`); err != nil {
			return err
		}
		return refusal
	})
	if !errors.Is(err, refusal) {
		t.Errorf("got %v, want %v", err, refusal)
	}
	err = opened.Read(t.Context(), func(transaction *sql.Tx) error {
		var count int
		if err := transaction.QueryRowContext(t.Context(), `SELECT count(*) FROM metadata`).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			t.Errorf("%d rows were saved", count)
		}
		if _, err := transaction.ExecContext(t.Context(), `DELETE FROM metadata`); err == nil {
			t.Error("a read transaction accepted a change")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWriteTakesTheLockAtTheStart(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), GenerateKey()
	first := createStore(t, path, key)
	second, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	err = first.Write(t.Context(), func(*sql.Tx) error {
		waiting, cancel := context.WithTimeout(t.Context(), busyTimeout/50)
		defer cancel()
		return second.Write(waiting, func(*sql.Tx) error {
			t.Error("two write transactions ran together")
			return nil
		})
	})
	if err == nil {
		t.Error("the second write did not wait for the first")
	}
}

func TestMigrationsApplyInOrderAndOnlyOnce(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), GenerateKey())
	changes := append(append([]string{}, migrations...),
		`CREATE TABLE added (id INTEGER)`,
		`INSERT INTO added VALUES (1)`)
	for range 2 {
		if err := migrate(t.Context(), opened.database, changes); err != nil {
			t.Fatal(err)
		}
	}
	var count, version int
	err := opened.database.QueryRowContext(t.Context(), `SELECT count(*) FROM added`).Scan(&count)
	if err != nil || count != 1 {
		t.Errorf("the last change ran %d times (%v)", count, err)
	}

	broken := append(changes, `CREATE TABLE partial (id INTEGER)`, `this is not SQL`)
	if err := migrate(t.Context(), opened.database, broken); err == nil {
		t.Error("a broken change was accepted")
	}
	if version, err = schemaVersion(t.Context(), opened.database); err != nil || version != len(changes) {
		t.Errorf("version is %d (%v), want %d", version, err, len(changes))
	}
	if _, err := opened.database.ExecContext(t.Context(), `SELECT * FROM partial`); err == nil {
		t.Error("a failed migration left a table behind")
	}
}

// createBeforeSync makes a database as the versions without sync did.
func createBeforeSync(t *testing.T, path string, key Key) *Store {
	t.Helper()
	return createWithSchema(t, path, key, 3)
}

// createWithSchema makes a database as the versions with this schema did.
func createWithSchema(t *testing.T, path string, key Key, version int) *Store {
	t.Helper()
	if err := createEmptyDatabase(path, key); err != nil {
		t.Fatal(err)
	}
	database, err := openDatabase(path, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := migrate(t.Context(), database, migrations[:version]); err != nil {
		t.Fatal(err)
	}
	return &Store{database, path, key, make(chan struct{}, 1)}
}

// Only an open database can be checked and repaired, so damage from before must not stop a migration. New damage must.
func TestMigrationAcceptsOnlyOldBrokenReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	old := createBeforeSync(t, path, Key{})
	const breakOne = `INSERT INTO revisions VALUES (NULL, hex(randomblob(8)), 'missing', NULL, NULL, 0, 1, 1, 'owner', 1, x'00', 0, 0, 'T', 'note', '[]', '{}', '')`
	requireRefusal := func(brokenBefore int) {
		t.Helper()
		if err := migrate(t.Context(), old.database, append(migrations[:3:3], breakOne)); err == nil {
			t.Errorf("a migration that breaks a reference was accepted, with %d broken before", brokenBefore)
		}
	}
	requireRefusal(0)
	connection, err := old.database.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, err = connection.ExecContext(t.Context(), `PRAGMA foreign_keys=off; `+breakOne+`; PRAGMA foreign_keys=on`)
	if err := errors.Join(err, connection.Close()); err != nil {
		t.Fatal(err)
	}
	requireRefusal(1)
	closeStore(t, old)

	opened, err := Open(t.Context(), path, Key{})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if err := opened.Check(t.Context()); !errors.Is(err, ErrDamaged) {
		t.Errorf("Check: got %v, want %v", err, ErrDamaged)
	}
}

// Notes from before sync get numbers in the order of their latest changes, and nothing counts as sent. The last one is the schema.
func TestMigrationNumbersTheNotes(t *testing.T) {
	database := createBeforeSync(t, filepath.Join(t.TempDir(), "notes.db"), Key{}).database
	run := func(statement string) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	const content = `0, 0, 'T', 'note', '[]', '{}', 'body'`
	const three = ` FROM (VALUES (1), (2), (3))`
	run(`BEGIN;
		INSERT INTO notes SELECT column1, 'note' || column1, iif(column1 = 1, 'r4', 'r' || column1), 0, 1, 1, NULL, 'T', 't', 'note', '[]', '{}', 'body'` + three + `;
		INSERT INTO revisions SELECT column1, 'r' || column1, 'note' || column1, NULL, NULL, 0, 1, 1, 'owner', column1 % 2, x'00', ` + content + three + `;
		INSERT INTO revisions VALUES (4, 'r4', 'note1', 'r1', NULL, 0, 1, 1, 'owner', 1, x'00', ` + content + `);
		COMMIT`)
	if err := migrate(t.Context(), database, migrations); err != nil {
		t.Fatal(err)
	}
	var order string
	var marks, confirmed, revisions int
	err := errors.Join(
		database.QueryRowContext(t.Context(), `SELECT group_concat(note ORDER BY change_number), count(DISTINCT mark), count(confirmed_id)
			FROM note_sync JOIN changes ON number = change_number`).Scan(&order, &marks, &confirmed),
		database.QueryRowContext(t.Context(), `SELECT count(*) FROM revisions WHERE body = 'body'`).Scan(&revisions))
	if err != nil || order != "2,3,1,4" || marks != 4 || confirmed != 0 || revisions != 4 {
		t.Errorf("order %s, %d marks, %d confirmed, %d revisions (%v)", order, marks, confirmed, revisions, err)
	}
	run(`INSERT INTO changes (mark) VALUES ('next')`)
	var next int
	if err := database.QueryRowContext(t.Context(), `SELECT max(number) FROM changes`).Scan(&next); err != nil || next != 5 {
		t.Errorf("the next number is %d (%v), want 5", next, err)
	}
}

// Each database gets an identity of its own when it is made or migrated, and keeps it when it is opened again or copied.
func TestMigrationGivesAnIdentity(t *testing.T) {
	folder := t.TempDir()
	identityOf := func(opened *Store) (identity string) {
		t.Helper()
		if err := opened.database.QueryRowContext(t.Context(), `SELECT identity FROM access_identity`).Scan(&identity); err != nil || len(identity) != 32 {
			t.Fatalf("got %q, %v", identity, err)
		}
		return identity
	}
	path, copied := filepath.Join(folder, "old.db"), filepath.Join(folder, "copy.db")
	old := createWithSchema(t, path, Key{}, 4)
	execute(t, old, `INSERT INTO access_tokens VALUES ('helper', x'01', 'agent', 'read', 1, NULL, NULL, NULL)`)
	closeStore(t, old)
	open := func(path string) *Store {
		t.Helper()
		opened, err := Open(t.Context(), path, Key{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { opened.Close() })
		return opened
	}
	migrated := open(path)
	identity := identityOf(migrated)
	if again := identityOf(open(path)); again != identity {
		t.Errorf("opened again, it is %s instead of %s", again, identity)
	}
	if err := migrated.Backup(t.Context(), copied); err != nil {
		t.Fatal(err)
	}
	if ofCopy := identityOf(open(copied)); ofCopy != identity {
		t.Errorf("the copy has %s instead of %s", ofCopy, identity)
	}
	if other := identityOf(createStore(t, filepath.Join(folder, "new.db"), Key{})); other == identity {
		t.Error("two databases have the same identity")
	}
	var tokens int
	if err := migrated.database.QueryRowContext(t.Context(), `SELECT count(*) FROM access_tokens WHERE name = 'helper'`).Scan(&tokens); err != nil || tokens != 1 {
		t.Errorf("%d tokens, %v", tokens, err)
	}
}

// Rebuilding a table is the usual way to change one in SQLite. It must not delete the rows that refer to it.
func TestMigrationKeepsRowsThatReferToARebuiltTable(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), GenerateKey())
	opened.database.SetMaxOpenConns(1) // The settings read below are those of the connection that migrated.
	changes := append(append([]string{}, migrations...),
		`CREATE TABLE parent (id INTEGER PRIMARY KEY, title TEXT);
		 CREATE TABLE child (parent INTEGER NOT NULL REFERENCES parent(id) ON DELETE CASCADE, body TEXT);
		 INSERT INTO parent VALUES (1, 'a');
		 INSERT INTO child VALUES (1, 'first'), (1, 'second')`)
	if err := migrate(t.Context(), opened.database, changes); err != nil {
		t.Fatal(err)
	}
	const rebuild = `
		CREATE TABLE new_parent (id INTEGER PRIMARY KEY, title TEXT NOT NULL);
		INSERT INTO new_parent SELECT * FROM parent %s;
		DROP TABLE parent;
		ALTER TABLE new_parent RENAME TO parent`
	requireState := func(wantVersion int) {
		t.Helper()
		var children, foreignKeys int
		err := errors.Join(
			opened.database.QueryRowContext(t.Context(), `SELECT count(*) FROM child`).Scan(&children),
			opened.database.QueryRowContext(t.Context(), `PRAGMA foreign_keys`).Scan(&foreignKeys))
		version, versionErr := schemaVersion(t.Context(), opened.database)
		if err := errors.Join(err, versionErr); err != nil {
			t.Fatal(err)
		}
		if children != 2 || foreignKeys != 1 || version != wantVersion {
			t.Errorf("%d of 2 children, foreign keys %d, version %d, want %d", children, foreignKeys, version, wantVersion)
		}
	}

	changes = append(changes, fmt.Sprintf(rebuild, ""))
	if err := migrate(t.Context(), opened.database, changes); err != nil {
		t.Fatal(err)
	}
	requireState(len(changes))

	losesTheParent := append(changes, fmt.Sprintf(rebuild, "WHERE false"))
	if err := migrate(t.Context(), opened.database, losesTheParent); err == nil {
		t.Error("a migration that breaks references was accepted")
	}
	requireState(len(changes))
}

func TestCancelledMigrationLeavesForeignKeysOn(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), GenerateKey())
	opened.database.SetMaxOpenConns(1)
	changes := append(append([]string{}, migrations...), `CREATE TABLE added (id INTEGER)`,
		`WITH RECURSIVE counter(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM counter)
			INSERT INTO added SELECT n FROM counter`) // Never ends by itself.
	for range 10 {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if err := migrate(ctx, opened.database, changes); err == nil {
			t.Fatal("the migration was not cancelled")
		}
		cancel()
		var foreignKeys int
		if err := opened.database.QueryRowContext(t.Context(), `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
			t.Fatal(err)
		}
		if foreignKeys != 1 {
			t.Fatal("foreign keys are off")
		}
	}
}

func TestOlderProgramStopsWritingAfterAMigration(t *testing.T) {
	path, key := filepath.Join(t.TempDir(), "notes.db"), GenerateKey()
	older := createStore(t, path, key)
	newer, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer newer.Close()
	execute(t, older, `INSERT INTO metadata VALUES ('before', '')`)
	if err := migrate(t.Context(), newer.database, append(append([]string{}, migrations...), `CREATE TABLE added (id)`)); err != nil {
		t.Fatal(err)
	}
	err = older.Write(t.Context(), func(*sql.Tx) error {
		t.Error("the change ran")
		return nil
	})
	if !errors.Is(err, ErrNewerVersion) {
		t.Errorf("got %v, want %v", err, ErrNewerVersion)
	}
}

func TestSQLCannotOpenOrCopyAnotherFile(t *testing.T) {
	folder := t.TempDir()
	opened := createStore(t, filepath.Join(folder, "notes.db"), GenerateKey())
	for _, statement := range []string{`ATTACH ? AS other`, `VACUUM INTO ?`} {
		if _, err := opened.database.ExecContext(t.Context(), statement, filepath.Join(folder, "leak.db")); err == nil {
			t.Errorf("%s was accepted", statement)
		}
	}
	if content, err := os.ReadFile(filepath.Join(folder, "leak.db")); err == nil && len(content) > 0 {
		t.Error("a copy was written")
	}
}

func TestOnlyThisPackageUsesTheDatabaseLibrary(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			isHidden := path != root && strings.HasPrefix(entry.Name(), ".")
			if isHidden || path == filepath.Join(root, "internal", "store") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, source, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imported := range parsed.Imports {
			if strings.Contains(imported.Path.Value, "sqlite") {
				t.Errorf("%s imports %s: only internal/store may use the database library", path, imported.Path.Value)
			}
		}
		if bytes.Contains(source, []byte("sql.Open")) {
			t.Errorf("%s opens a database: only internal/store may do that", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestKeyIsNeverPrinted(t *testing.T) {
	key := GenerateKey()
	var output bytes.Buffer
	fmt.Fprintf(&output, "%v %+v %#v %s %x %q %d", key, key, key, key, key, key, key)
	fmt.Fprintf(&output, "%v %+v", struct{ Key Key }{key}, []Key{key})
	slog.New(slog.NewTextHandler(&output, nil)).Info("text", "key", key)
	slog.New(slog.NewJSONHandler(&output, nil)).Info("json", "key", key)

	path := filepath.Join(t.TempDir(), "notes.db")
	closeStore(t, createStore(t, path, GenerateKey()))
	_, err := Open(t.Context(), path, key)
	fmt.Fprint(&output, err)
	_, err = ParseKey(key.hex() + "0")
	fmt.Fprint(&output, err)

	if printed := strings.ToLower(output.String()); strings.Contains(printed, key.hex()[:8]) ||
		strings.Contains(printed, fmt.Sprintf("%d %d", key.secret[0], key.secret[1])) {
		t.Errorf("the key was printed: %s", printed)
	}
}

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	key := GenerateKey()
	if err := WriteKeyFile(path, key); err != nil {
		t.Fatal(err)
	}
	read, err := ReadKeyFile(path)
	if err != nil || read.hex() != key.hex() {
		t.Errorf("the key read back is different (%v)", err)
	}
	if err := WriteKeyFile(path, GenerateKey()); !errors.Is(err, fs.ErrExist) {
		t.Errorf("replacing a key file: got %v", err)
	}
	if err := WriteKeyFile(path+"-none", Key{}); err == nil {
		t.Error("an absent key was written")
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, permissions := range []os.FileMode{0o640, 0o604, 0o660} {
		if err := os.Chmod(path, permissions); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadKeyFile(path); !errors.Is(err, ErrKeyFileExposed) {
			t.Errorf("permissions %v: got %v, want %v", permissions, err, ErrKeyFileExposed)
		}
	}
}

// A folder that cannot be read cannot be synced either, which shows that the sync is attempted and its error reported.
func unsyncableFolder(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs Unix permissions that apply to this user")
	}
	folder := filepath.Join(t.TempDir(), "unreadable")
	if err := os.Mkdir(folder, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o700) })
	return folder
}

func TestKeyFileIsNotReportedSavedBeforeItsNameIs(t *testing.T) {
	path := filepath.Join(unsyncableFolder(t), "key")
	if err := WriteKeyFile(path, GenerateKey()); err == nil {
		t.Error("the key file was reported saved")
	}
}

func TestMalformedKeys(t *testing.T) {
	good := GenerateKey().hex()
	for _, text := range []string{"abc", good[1:], good + "00", "zz" + good[2:], strings.Repeat(" ", 64)} {
		t.Setenv(KeyVariable, text)
		if _, err := KeyFromEnvironment(); !errors.Is(err, ErrMalformedKey) {
			t.Errorf("%d characters: got %v, want %v", len(text), err, ErrMalformedKey)
		}
	}
	t.Setenv(KeyVariable, "\n"+good+" ")
	if key, err := KeyFromEnvironment(); err != nil || key.hex() != good {
		t.Errorf("a good key was refused: %v", err)
	}
	t.Setenv(KeyVariable, "")
	if key, err := KeyFromEnvironment(); err != nil || !key.IsZero() {
		t.Errorf("an empty variable: got %v, %v", key, err)
	}
}

func TestBackupHoldsTheSameRows(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		folder := t.TempDir()
		source := createStore(t, filepath.Join(folder, "notes.db"), key)
		execute(t, source, `CREATE TABLE filler (content BLOB)`)
		execute(t, source, `WITH RECURSIVE counter(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM counter WHERE n < 3000)
			INSERT INTO filler SELECT randomblob(3000) FROM counter`)
		target := filepath.Join(folder, "backup.db")
		if err := source.Backup(t.Context(), target); err != nil {
			t.Fatal(err)
		}
		requireChecksumOnEveryPage(t, target, key)
		backup, err := Open(t.Context(), target, key)
		if err != nil {
			t.Fatal(err)
		}
		defer backup.Close()
		const summary = `SELECT count(*) || ' ' || sum(length(content)) || ' ' || group_concat(hex(substr(content, 1, 4)), '') FROM filler`
		var want, got string
		err = errors.Join(
			source.database.QueryRowContext(t.Context(), summary).Scan(&want),
			backup.database.QueryRowContext(t.Context(), summary).Scan(&got))
		if err != nil || got != want {
			t.Errorf("the backup differs from its source (%v)", err)
		}
		before := folderContent(t, folder)
		if err := source.Backup(t.Context(), target); !errors.Is(err, ErrDestinationExists) {
			t.Errorf("second backup to the same file: got %v, want %v", err, ErrDestinationExists)
		}
		requireSameContent(t, before, folderContent(t, folder))
	})
}

func TestDamageIsFoundAndNeverBackedUp(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		folder := t.TempDir()
		path := filepath.Join(folder, "notes.db")
		healthy := createStore(t, path, key)
		execute(t, healthy, `CREATE TABLE filler (content BLOB)`)
		execute(t, healthy, `INSERT INTO filler VALUES (randomblob(400000))`)
		if err := healthy.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		closeStore(t, healthy)

		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content[len(content)/2] ^= 1
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		damaged, err := Open(t.Context(), path, key)
		if err != nil {
			t.Fatal(err)
		}
		defer damaged.Close()
		if err := damaged.Check(t.Context()); !errors.Is(err, ErrDamaged) {
			t.Errorf("Check: got %v, want %v", err, ErrDamaged)
		}
		before := folderContent(t, folder)
		if err := damaged.Backup(t.Context(), filepath.Join(folder, "backup.db")); err == nil {
			t.Error("a damaged database was backed up")
		}
		requireSameContent(t, before, folderContent(t, folder))
	})
}

func TestCheckFindsBrokenReferences(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), GenerateKey())
	connection, err := opened.database.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, err = connection.ExecContext(t.Context(), `
		CREATE TABLE parent (id INTEGER PRIMARY KEY);
		CREATE TABLE child (parent INTEGER REFERENCES parent(id));
		PRAGMA foreign_keys=off;
		INSERT INTO child VALUES (1);
		PRAGMA foreign_keys=on`)
	if err := errors.Join(err, connection.Close()); err != nil {
		t.Fatal(err)
	}
	if err := opened.Check(t.Context()); !errors.Is(err, ErrDamaged) {
		t.Errorf("got %v, want %v", err, ErrDamaged)
	}
}

// requireChecksumOnEveryPage reads each page of a closed database straight from the file, unused pages included.
func requireChecksumOnEveryPage(t *testing.T, path string, key Key) {
	t.Helper()
	database, err := openDatabase(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := readEveryPage(t.Context(), database); err != nil {
		t.Error(err)
	}
}
