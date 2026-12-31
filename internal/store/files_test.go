package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Tests of the operations on whole files: publishing a draft, removing abandoned ones, backup, restore
// and the release of free space.

func replaceCreateLink(t *testing.T, replacement func(from, to string) error) {
	original := createLink
	createLink = replacement
	t.Cleanup(func() { createLink = original })
}

func TestPublishNeverReplacesAFileWhenALinkFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	replaceCreateLink(t, func(_, to string) error {
		return errors.Join(os.WriteFile(to, []byte("precious"), 0o600), syscall.EIO)
	})
	if _, err := Create(t.Context(), path, GenerateKey()); err == nil {
		t.Error("the failure was not reported")
	}
	if content, err := os.ReadFile(path); err != nil || string(content) != "precious" {
		t.Errorf("a file created meanwhile was replaced (%v)", err)
	}
}

func TestPublishWithoutLinks(t *testing.T) {
	for _, reason := range []error{syscall.Errno(1), errors.ErrUnsupported} {
		replaceCreateLink(t, func(from, to string) error { return &os.LinkError{Op: "link", Old: from, New: to, Err: reason} })
		folder := t.TempDir()
		path := filepath.Join(folder, "notes.db")
		created, err := Create(t.Context(), path, GenerateKey())
		if err != nil {
			t.Fatalf("%v: %v", reason, err)
		}
		closeStore(t, created)
		if files := folderContent(t, folder); len(files) != 1 {
			t.Errorf("%v: %d files", reason, len(files))
		}
	}
}

func TestPublishedDatabaseSurvivesAFailedFolderSync(t *testing.T) {
	path := filepath.Join(unsyncableFolder(t), "notes.db")
	if _, err := Create(t.Context(), path, Key{}); err == nil {
		t.Error("the failed sync was not reported")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the published database was deleted: %v", err)
	}
}

func TestPublishLeavesOneName(t *testing.T) {
	created, err := newDraft(filepath.Join(t.TempDir(), "notes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer created.discard()
	if err := errors.Join(createEmptyDatabase(created.path, Key{}), created.publish()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(created.folder); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the draft is still there after publishing (%v)", err)
	}
}

// SQLite leaves its WAL beside a database that could not grow. Without that WAL, the database would be incomplete.
func TestPublishRefusesADraftWithALog(t *testing.T) {
	for _, suffix := range sideFileSuffixes {
		folder := t.TempDir()
		created, err := newDraft(filepath.Join(folder, "notes.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(createEmptyDatabase(created.path, Key{}), createPrivateFile(created.path+suffix)); err != nil {
			t.Fatal(err)
		}
		if err := created.publish(); err == nil {
			t.Errorf("a draft with a %s file was published", suffix)
		}
		created.discard()
		if files := folderContent(t, folder); len(files) != 0 {
			t.Errorf("%s: %d files are left", suffix, len(files))
		}
	}
}

// draftFolders returns the draft folders that hold a database.
func draftFolders(t *testing.T, parent string) (folders []string) {
	t.Helper()
	databases, err := filepath.Glob(filepath.Join(parent, draftFolderPrefix+"*", draftName))
	if err != nil {
		t.Fatal(err)
	}
	for _, database := range databases {
		folders = append(folders, filepath.Dir(database))
	}
	return folders
}

func TestOnlyAbandonedDraftsAreRemoved(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes.db")
	source := createStore(t, path, key)
	fillDatabase(t, source, 1000)

	var abandoned []string
	for range 20 {
		victim := startWorker(t, "back up", path, key.hex())
		waitUntil(victim, func() bool { return victim.started() > 0 && len(draftFolders(t, folder)) > 0 })
		victim.kill()
		if abandoned = draftFolders(t, folder); len(abandoned) > 0 {
			break
		}
	}
	if len(abandoned) == 0 {
		t.Fatal("no kill left a draft")
	}

	inUse, err := newDraft(filepath.Join(folder, "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer inUse.discard()
	if err := createEmptyDatabase(inUse.path, key); err != nil {
		t.Fatal(err)
	}
	starting := filepath.Join(folder, draftFolderPrefix+"starting") // Its process is about to lock it.
	if err := errors.Join(os.Mkdir(starting, 0o700), createPrivateFile(filepath.Join(starting, draftLockName))); err != nil {
		t.Fatal(err)
	}
	notOurs := filepath.Join(folder, draftFolderPrefix+"mine")
	if err := os.Mkdir(notOurs, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{draftName, draftLockName, "letter.txt"} {
		if err := os.WriteFile(filepath.Join(notOurs, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := source.Backup(t.Context(), filepath.Join(folder, "backup.db")); err != nil {
		t.Fatal(err)
	}
	for _, left := range abandoned {
		if _, err := os.Lstat(left); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("an abandoned draft is still there (%v)", err)
		}
	}
	for _, kept := range []string{inUse.path, filepath.Join(starting, draftLockName), filepath.Join(notOurs, draftName), filepath.Join(notOurs, "letter.txt")} {
		if _, err := os.Lstat(kept); err != nil {
			t.Error(err)
		}
	}

	neighbour := startWorker(t, "back up", path, key.hex())
	neighbour.waitForConfirmed(1)
	for number := range 5 {
		if err := source.Backup(t.Context(), filepath.Join(folder, fmt.Sprintf("again-%d.db", number))); err != nil {
			t.Fatal(err)
		}
	}
	neighbour.kill() // Fails the test if another process's cleaning made a backup fail.
}

// fillDatabase adds a table of about 2 KB per row, whose content fillerRows can verify.
func fillDatabase(t *testing.T, target *Store, rows int) {
	t.Helper()
	execute(t, target, `CREATE TABLE IF NOT EXISTS filler (id INTEGER PRIMARY KEY, content BLOB)`)
	err := target.Write(t.Context(), func(transaction *sql.Tx) error {
		for id := range rows {
			if _, err := transaction.ExecContext(t.Context(), `INSERT INTO filler VALUES (?, ?)`,
				id, expectedContent("filler", id, 0)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fillerRows verifies the content of every remaining row and returns their number.
func fillerRows(ctx context.Context, transaction *sql.Tx) (int, error) {
	rows, err := readVerified(ctx, transaction, `SELECT 'filler', id, 0, content FROM filler`)
	return len(rows), err
}

func requireFillerRows(t *testing.T, source *Store, want int) {
	t.Helper()
	err := source.Read(t.Context(), func(transaction *sql.Tx) error {
		count, err := fillerRows(t.Context(), transaction)
		if err == nil && count != want {
			err = fmt.Errorf("%d rows, want %d", count, want)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// expiringContext is cancelled after its state was checked a number of times.
type expiringContext struct {
	context.Context
	checksLeft *atomic.Int64
}

func (c expiringContext) Err() error {
	if c.checksLeft.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

func TestCancelledBackupStopsCopying(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	source := createStore(t, filepath.Join(folder, "notes.db"), key)
	fillDatabase(t, source, 4000)
	target := filepath.Join(folder, "copy.db")
	if err := createEmptyDatabase(target, key); err != nil {
		t.Fatal(err)
	}
	ctx := expiringContext{t.Context(), new(atomic.Int64)}
	ctx.checksLeft.Store(5)
	if err := source.copyInto(ctx, target); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, want %v", err, context.Canceled)
	}
	execute(t, source, `DELETE FROM filler`) // Fails if the read transaction of the copy is still open.
}

func TestIncompleteCopyIsNoticed(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	source := createStore(t, filepath.Join(folder, "notes.db"), key)
	closeStore(t, source)
	connection, err := openUntouched(source.path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	original, err := identifyContent(connection)
	if err != nil {
		t.Fatal(err)
	}
	if err := compareCopy(original, source.path, key); err != nil {
		t.Errorf("a complete copy was refused: %v", err)
	}
	empty := filepath.Join(folder, "empty.db")
	if err := createEmptyDatabase(empty, key); err != nil {
		t.Fatal(err)
	}
	if err := compareCopy(original, empty, key); err == nil {
		t.Error("an empty copy was accepted")
	}
	longer := original
	longer.pageCount++
	if err := compareCopy(longer, source.path, key); err == nil {
		t.Error("a copy without its last page was accepted")
	}
}

func TestReleaseFreeSpaceShrinksTheFile(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		path := filepath.Join(t.TempDir(), "notes.db")
		opened := createStore(t, path, key)
		const rows = 4000
		fillDatabase(t, opened, rows)
		execute(t, opened, `DELETE FROM filler WHERE id % 4 != 0`)
		closeStore(t, opened)
		before := fileSize(t, path)

		opened, err := Open(t.Context(), path, key)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		reader, err := Open(t.Context(), path, key)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		err = reader.Read(t.Context(), func(transaction *sql.Tx) error {
			for range 2 { // The second time from a snapshot older than the release.
				if count, err := fillerRows(t.Context(), transaction); err != nil || count != rows/4 {
					return fmt.Errorf("%d rows: %w", count, err)
				}
				if err := opened.ReleaseFreeSpace(t.Context()); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := opened.ReleaseFreeSpace(t.Context()); err != nil { // Without a reader, the file shrinks at once.
			t.Fatal(err)
		}
		if after := fileSize(t, path); after > before/2 {
			t.Errorf("the file has %d bytes, and had %d before", after, before)
		}
		requireFillerRows(t, reader, rows/4)
		if err := opened.Check(t.Context()); err != nil {
			t.Error(err)
		}
		closeStore(t, reader)
		closeStore(t, opened)
		requireChecksumOnEveryPage(t, path, key)
	})
}

// crashedDatabase leaves a database whose last confirmed operations are only in its WAL, and an older backup of it.
func crashedDatabase(t *testing.T, folder string, key Key) (path, backup string, confirmed map[string]int) {
	t.Helper()
	path, backup = filepath.Join(folder, "notes.db"), filepath.Join(folder, "backup.db")
	created := createGateStore(t, path, key)
	for operation := 1; operation <= operationsBeforeCrash; operation++ {
		if err := writeOperation(t.Context(), created, "parent", operation); err != nil {
			t.Fatal(err)
		}
		if operation == operationsInBackup {
			if err := created.Backup(t.Context(), backup); err != nil {
				t.Fatal(err)
			}
		}
	}
	closeStore(t, created)
	writer := startWorker(t, "write", path, key.text(), "crashed", "0")
	writer.waitForConfirmed(20)
	writer.kill()
	return path, backup, map[string]int{"parent": operationsBeforeCrash, "crashed": writer.confirmed()}
}

const (
	operationsInBackup    = 40
	operationsBeforeCrash = 100
)

// requireDatabase opens a database, checks it in full and returns what each writer saved.
func requireDatabase(t *testing.T, path string, key Key, confirmed map[string]int) map[string]int {
	t.Helper()
	opened, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	return requireOperations(t, opened, confirmed)
}

func TestRestoreOverACrashedDatabase(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		folder, err := filepath.EvalSymlinks(t.TempDir()) // Restore returns the real path. On macOS, the one of the test is a link.
		if err != nil {
			t.Fatal(err)
		}
		path, backup, confirmed := crashedDatabase(t, folder, key)
		backupContent, err := os.ReadFile(backup)
		if err != nil {
			t.Fatal(err)
		}

		replaced, err := Restore(t.Context(), backup, path, key)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(replaced, path+".replaced-20") {
			t.Errorf("unexpected name %q", replaced)
		}
		after := folderContent(t, folder)
		if string(after[backup]) != string(backupContent) {
			t.Error("the backup was changed")
		}
		want := []string{backup, path, replaced, replaced + "-wal"}
		for _, name := range want {
			if after[name] == nil {
				t.Errorf("%s is missing", name)
			}
		}
		if len(after) != len(want) {
			t.Errorf("%d files, want %d", len(after), len(want))
		}
		if saved := requireDatabase(t, path, key, map[string]int{"parent": operationsInBackup}); saved["crashed"] != 0 {
			t.Error("the restored database holds later changes")
		}

		// Undoing the restore brings back the changes that only the WAL held.
		if _, err := Restore(t.Context(), replaced, path, key); err != nil {
			t.Fatal(err)
		}
		requireDatabase(t, path, key, confirmed)
		requireDatabase(t, replaced, key, confirmed)
	})
}

func TestRestoreToANewPlace(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes.db")
	source := createStore(t, path, key)
	execute(t, source, `INSERT INTO metadata VALUES ('a', 'b')`)
	backup, target := filepath.Join(folder, "backup.db"), filepath.Join(folder, "new.db")
	if err := source.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(backup, 0o400); err != nil { // A backup may be on a disk that cannot be written.
		t.Fatal(err)
	}
	names := map[string]bool{}
	for range 3 { // In the same second, so the names of the replaced databases collide.
		replaced, err := Restore(t.Context(), backup, target, key)
		if err != nil {
			t.Fatal(err)
		}
		names[replaced] = true
	}
	if len(names) != 3 || !names[""] {
		t.Errorf("unexpected names: %v", names)
	}
	for name := range names {
		if name == "" {
			name = target
		}
		restored, err := Open(t.Context(), name, key)
		if err != nil {
			t.Fatal(err)
		}
		var count int
		err = restored.database.QueryRowContext(t.Context(), `SELECT count(*) FROM metadata`).Scan(&count)
		if err != nil || count != 1 {
			t.Errorf("%s holds %d rows (%v)", name, count, err)
		}
		closeStore(t, restored)
	}
}

// A restore killed at the wrong moment leaves an old WAL and no database.
func TestRestoreKeepsAWALWithoutItsDatabase(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	backup, target := filepath.Join(folder, "backup.db"), filepath.Join(folder, "notes.db")
	closeStore(t, createStore(t, backup, key))
	if err := os.WriteFile(target+"-wal", []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if replaced, err := Restore(t.Context(), backup, target, key); err != nil || replaced != "" {
		t.Fatalf("got %q, %v", replaced, err)
	}
	kept, err := filepath.Glob(target + ".replaced-*-wal")
	if err != nil || len(kept) != 1 {
		t.Fatalf("the WAL was not kept: %v, %v", kept, err)
	}
	if content, err := os.ReadFile(kept[0]); err != nil || string(content) != "precious" {
		t.Errorf("the WAL was changed (%v)", err)
	}
	requireChecksumOnEveryPage(t, target, key)
}

func TestRestoreRefusesWithoutChangingAnything(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path, backup, _ := crashedDatabase(t, folder, key)
	damaged := filepath.Join(folder, "damaged.db")
	content, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	content[len(content)/2] ^= 1
	if err := os.WriteFile(damaged, content, 0o600); err != nil {
		t.Fatal(err)
	}
	refuse := func(name, backup string, key Key, want error) {
		t.Helper()
		before := folderContent(t, folder)
		if _, err := Restore(t.Context(), backup, path, key); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", name, err, want)
		}
		requireSameContent(t, before, folderContent(t, folder))
	}
	refuse("wrong key", backup, GenerateKey(), ErrWrongKey)
	refuse("no key", backup, Key{}, ErrKeyNeeded)
	refuse("damaged backup", damaged, key, ErrDamaged)
	refuse("no backup", filepath.Join(folder, "absent.db"), key, ErrMissing)

	server := startWorker(t, "write", path, key.hex(), "server", "0")
	server.waitForConfirmed(1)
	if _, err := Restore(t.Context(), backup, path, key); !errors.Is(err, ErrInUse) {
		t.Errorf("another process has the database open: got %v, want %v", err, ErrInUse)
	}
	server.waitForConfirmed(server.confirmed() + 5)
	server.kill()

	opened, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	refuse("this process has the database open, and does nothing", backup, key, ErrInUse)
	refuse("the backup is open too", path, key, ErrInUse)
	requireOperations(t, opened, map[string]int{"server": server.confirmed()})
}

// watchedContext runs a function each time a copy is about to read.
type watchedContext struct {
	context.Context
	beforeRead func()
}

func (c watchedContext) Err() error {
	c.beforeRead()
	return c.Context.Err()
}

// While Restore copies the old WAL, a change by another program would be missing from the copy.
func TestRestoreIsAloneWhileItCopiesTheOldWAL(t *testing.T) {
	for _, blocksRename := range []bool{false, true} {
		if runtime.GOOS == "windows" && !blocksRename {
			continue // The rename would fail.
		}
		original := lockBlocksRename
		lockBlocksRename = blocksRename
		t.Cleanup(func() { lockBlocksRename = original })
		folder, key := t.TempDir(), GenerateKey()
		path, backup, confirmed := crashedDatabase(t, folder, key)
		attempts := 0
		ctx := watchedContext{t.Context(), func() {
			if copies, _ := filepath.Glob(path + replacedMark + "*-wal"); len(copies) == 0 || attempts > 0 {
				return
			}
			attempts++
			waiting, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			if other, err := Open(waiting, path, key); err == nil {
				t.Errorf("rename blocked by a lock %t: another program could open the database", blocksRename)
				other.Close()
			}
		}}
		replaced, err := Restore(ctx, backup, path, key)
		if err != nil {
			t.Fatal(err)
		}
		if attempts != 1 {
			t.Fatal("nothing was tried during the copy")
		}
		requireDatabase(t, replaced, key, confirmed)
	}
}

func TestRestoreSyncsTheRemovalOfTheOldWAL(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path, backup, _ := crashedDatabase(t, folder, key)
	walAtLastSync := true
	original := syncFolder
	syncFolder = func(folder string) error {
		walAtLastSync, _ = fileExists(path + "-wal")
		return original(folder)
	}
	defer func() { syncFolder = original }()
	replaceCreateLink(t, func(from, to string) error {
		if walAtLastSync {
			t.Error("the new database got its name before the removal of the old WAL was synced")
		}
		return os.Link(from, to)
	})
	if _, err := Restore(t.Context(), backup, path, key); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedRestoreIsExplained(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes[1].db")
	previous := path + replacedMark + "2026-01-02-030405"
	for _, name := range []string{path + replacedMark + "2025-01-02-030405", previous, previous + "-wal"} {
		if err := createPrivateFile(name); err != nil {
			t.Fatal(err)
		}
	}
	before := folderContent(t, folder)
	for name, operation := range map[string]func(context.Context, string, Key) (*Store, error){"Open": Open, "Create": Create} {
		_, err := operation(t.Context(), path, key)
		if !errors.Is(err, ErrRestoreInterrupted) || !strings.Contains(err.Error(), previous+".") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	requireSameContent(t, before, folderContent(t, folder))
	if _, err := Open(t.Context(), filepath.Join(folder, "notes"), key); !errors.Is(err, ErrMissing) {
		t.Errorf("another name: got %v, want %v", err, ErrMissing)
	}
	if err := errors.Join(os.Remove(previous), os.Remove(path+replacedMark+"2025-01-02-030405")); err != nil {
		t.Fatal(err)
	}
	closeStore(t, createStore(t, path, key)) // A WAL alone holds no database to point to.
}

func TestRestoreRefusesABackupInUse(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	backup, target := filepath.Join(folder, "backup.db"), filepath.Join(folder, "new.db")
	source := createStore(t, backup, key)
	if _, err := Restore(t.Context(), backup, target, key); !errors.Is(err, ErrInUse) {
		t.Errorf("an open backup: got %v, want %v", err, ErrInUse)
	}
	closeStore(t, source)

	if runtime.GOOS == "windows" {
		return // The time does not matter there: nobody can write to the backup during the copy.
	}
	ctx := watchedContext{t.Context(), func() {
		if err := os.Chtimes(backup, time.Time{}, time.Now().Add(time.Hour)); err != nil {
			t.Error(err)
		}
	}}
	if _, err := Restore(ctx, backup, target, key); !errors.Is(err, ErrInUse) {
		t.Errorf("a backup changed during the copy: got %v, want %v", err, ErrInUse)
	}
}

// closedBackup makes a closed database whose metadata have the state "old", with a WAL that holds it, as after a crash, or without.
func closedBackup(t *testing.T, folder string, key Key, withWAL bool) (backup string) {
	t.Helper()
	path, backup := filepath.Join(folder, "notes.db"), filepath.Join(folder, "backup.db")
	closeStore(t, createStore(t, path, key))
	source, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	execute(t, source, `INSERT INTO metadata VALUES ('state', 'old')`)
	if !withWAL {
		closeStore(t, source)
	}
	copyDatabase(t, path, backup)
	if withWAL {
		closeStore(t, source)
	}
	if exists, err := fileExists(backup + "-wal"); err != nil || exists != withWAL {
		t.Fatalf("the backup has a WAL: %t (%v), want %t", exists, err, withWAL)
	}
	return backup
}

func requireOldState(t *testing.T, path string, key Key) {
	t.Helper()
	opened, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	var state string
	err = opened.database.QueryRowContext(t.Context(), `SELECT value FROM metadata WHERE name = 'state'`).Scan(&state)
	if err != nil || state != "old" {
		t.Errorf("the copy has the state %q (%v)", state, err)
	}
	if err := opened.Check(t.Context()); err != nil {
		t.Error(err)
	}
}

func withAndWithoutWAL(t *testing.T, test func(t *testing.T, withWAL bool)) {
	t.Run("with a WAL", func(t *testing.T) { test(t, true) })
	t.Run("without a WAL", func(t *testing.T) { test(t, false) })
}

// A copy with one part from before a change and one from after it could pass every check.
func TestRestoreNeverMixesTwoStatesOfABackup(t *testing.T) {
	withAndWithoutWAL(t, func(t *testing.T, withWAL bool) {
		folder, key := t.TempDir(), GenerateKey()
		backup, target := closedBackup(t, folder, key, withWAL), filepath.Join(folder, "copy.db")
		attempts := 0
		var other *Store
		ctx := watchedContext{t.Context(), func() {
			attempts++
			if other != nil {
				return
			}
			waiting, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			opened, err := Open(waiting, backup, key)
			if err != nil {
				return
			}
			other = opened
			execute(t, other, `UPDATE metadata SET value = 'new' WHERE name = 'state'`)
			if _, err := other.database.ExecContext(t.Context(), `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
				t.Error(err)
			}
		}}
		err := copyBackup(ctx, backup, target)
		if attempts == 0 {
			t.Fatal("nothing was tried during the copy")
		}
		if other != nil {
			closeStore(t, other)
		}
		if withWAL || runtime.GOOS == "windows" {
			if other != nil || err != nil {
				t.Fatalf("another program could open the backup: %t. The copy: %v", other != nil, err)
			}
			requireOldState(t, target, key)
			return
		}
		// Without a WAL, the other systems only notice the change.
		if other == nil || !errors.Is(err, ErrInUse) {
			t.Errorf("another program could open the backup: %t. The copy: got %v, want %v", other != nil, err, ErrInUse)
		}
	})
}

// For example a virus scanner, or a second restore of the same backup.
func TestRestoreWhileAnotherProgramReadsTheBackup(t *testing.T) {
	withAndWithoutWAL(t, func(t *testing.T, withWAL bool) {
		folder, key := t.TempDir(), GenerateKey()
		backup, target := closedBackup(t, folder, key, withWAL), filepath.Join(folder, "new.db")
		first, err := os.Open(backup)
		if err != nil {
			t.Fatal(err)
		}
		defer first.Close()
		ctx := watchedContext{t.Context(), func() {
			another, err := os.Open(backup)
			if err != nil {
				t.Error(err)
				return
			}
			another.Close()
		}}
		if _, err := Restore(ctx, backup, target, key); err != nil {
			t.Fatal(err)
		}
		requireOldState(t, target, key)
	})
}

func TestMissingPermissionIsNotReportedAsInUse(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs permissions that apply to this user")
	}
	folder, key := t.TempDir(), GenerateKey()
	backup, readOnly := filepath.Join(folder, "backup.db"), filepath.Join(folder, "read-only.db")
	closeStore(t, createStore(t, backup, key))
	if err := errors.Join(copyFile(t.Context(), backup, readOnly), os.Chmod(readOnly, 0o400)); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), backup, readOnly, key); err == nil || errors.Is(err, ErrInUse) {
		t.Errorf("a read-only destination: got %v", err)
	}
	if runtime.GOOS == "windows" {
		return // There, such a backup can be restored, which has a test of its own.
	}
	if err := createPrivateFile(readOnly + "-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), readOnly, filepath.Join(folder, "new.db"), key); err == nil || errors.Is(err, ErrInUse) {
		t.Errorf("a read-only backup with a WAL: got %v", err)
	}
}

// A connection can open the file just before Restore replaces it. It must not then use the old file
// with the WAL of the new one.
func TestConnectionRefusesAFileReplacedWhileItWaited(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		folder := t.TempDir()
		path, other := filepath.Join(folder, "notes.db"), filepath.Join(folder, "other.db")
		closeStore(t, createStore(t, path, key))
		closeStore(t, createStore(t, other, key))
		address := databaseAddress(path, layerFor(key), url.Values{"mode": {"rw"}})
		waiting, err := sqlite3.OpenFlags(address, sqlite3.OPEN_READWRITE|sqlite3.OPEN_URI)
		if err != nil {
			t.Fatal(err)
		}
		defer waiting.Close()
		err = os.Rename(path, path+".old")
		if runtime.GOOS == "windows" {
			if err == nil {
				t.Error("Windows has renamed an open file, so configure must notice it there too")
			}
			return
		}
		if err := errors.Join(err, os.Rename(other, path)); err != nil {
			t.Fatal(err)
		}
		before := folderContent(t, folder)
		if err := configure(waiting, key); !errors.Is(err, sqlite3.CANTOPEN) {
			t.Errorf("a file that is no longer at its path: got %v, want %v", err, sqlite3.CANTOPEN)
		}
		requireSameContent(t, before, folderContent(t, folder))
	})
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
