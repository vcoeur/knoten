package store

// The part of the data-safety gate that kills a process while it works on whole files: create, backup, migration,
// restore and the release of free space.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/vfs"
	"github.com/ncruces/go-sqlite3/vfs/adiantum"
)

func createUntilKilled(ctx context.Context, path string, key Key) error {
	for number := 1; ; number++ {
		if _, err := fmt.Println("begin", "create", number); err != nil {
			return err
		}
		created, err := Create(ctx, fmt.Sprintf("%s.made-%d", path, number), key)
		if err != nil {
			return err
		}
		if err := created.Close(); err != nil {
			return err
		}
		fmt.Println("confirmed", "create", number)
	}
}

func backUpUntilKilled(ctx context.Context, source *Store) error {
	for number := 1; ; number++ {
		if _, err := fmt.Println("begin", "backup", number); err != nil {
			return err
		}
		if err := source.Backup(ctx, fmt.Sprintf("%s.made-%d-%d", source.path, os.Getpid(), number)); err != nil {
			return err
		}
		fmt.Println("confirmed", "backup", number)
	}
}

// reportAndWait does one operation, then keeps the process alive so that a late kill still finds it.
func reportAndWait(operation func() error) error {
	fmt.Println("begin", "operation", 1)
	if err := operation(); err != nil {
		return err
	}
	fmt.Println("confirmed", "operation", 1)
	io.Copy(io.Discard, os.Stdin)
	return errors.New("the process was never killed")
}

// restoreSlowly reports the moment when no database has the final name and pauses there, so that kills can land in it.
func restoreSlowly(ctx context.Context, path, backup string, key Key) error {
	createLink = func(from, to string) error {
		fmt.Println("begin", "swap", 1)
		time.Sleep(100 * time.Millisecond)
		return os.Link(from, to)
	}
	return reportAndWait(func() error {
		_, err := Restore(ctx, backup, path, key)
		return err
	})
}

// waitForStarted waits until a worker has reported the start of a number of steps.
func waitForStarted(running *worker, count int) {
	running.t.Helper()
	waitUntil(running, func() bool { return running.started() >= count })
}

// waitUntil fails the test if the worker ends before the condition holds.
func waitUntil(running *worker, condition func() bool) {
	running.t.Helper()
	for !condition() {
		select {
		case <-running.done:
			running.t.Fatalf("the worker stopped early: %s", running.result)
		case <-time.After(time.Millisecond):
		}
	}
}

// killAtSomeMoment cycles through a kill at the start, one after a confirmed step, and one at a random time.
// The first two make sure that both cases happen on a computer of any speed.
func killAtSomeMoment(victim *worker, round int, longest time.Duration) {
	victim.t.Helper()
	waitForStarted(victim, 1)
	switch round % 3 {
	case 1:
		victim.waitForConfirmed(1)
	case 2:
		time.Sleep(rand.N(longest))
	}
	victim.kill()
}

func copyDatabase(t *testing.T, from, to string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal"} {
		if err := copyFile(t.Context(), from+suffix, to+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
}

// Test 4. A kill during create, backup or migration leaves complete files or none, and what it leaves is cleaned.
func TestGateKillsDuringCreateBackupAndMigration(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes.db")
	source := createGateStore(t, path, key)
	const operations = 200
	for operation := 1; operation <= operations; operation++ {
		if err := writeOperation(t.Context(), source, "parent", operation); err != nil {
			t.Fatal(err)
		}
	}
	closeStore(t, source)

	finished, abandoned := 0, 0
	rounds := gateRounds(4, 25)
	for round := range rounds {
		for _, role := range []string{"create", "back up"} {
			killAtSomeMoment(startWorker(t, role, path, key.hex()), round, 400*time.Millisecond)
			abandoned += len(draftFolders(t, folder))
			for _, name := range databasesNamed(t, path+".made-*") {
				finished++
				opened, err := Open(t.Context(), name, key)
				if err != nil {
					t.Fatal(err)
				}
				if role == "back up" {
					requireOperations(t, opened, map[string]int{"parent": operations})
				} else if err := opened.Check(t.Context()); err != nil {
					t.Error(err)
				}
				closeStore(t, opened)
				if err := os.Remove(name); err != nil {
					t.Fatal(err)
				}
			}
			next, err := newDraft(path)
			if err != nil {
				t.Fatal(err)
			}
			next.discard()
			if left := draftFolders(t, folder); len(left) != 0 {
				t.Errorf("%d abandoned drafts were not removed", len(left))
			}
		}
	}

	before, after := 0, 0
	for round := range rounds {
		target := filepath.Join(t.TempDir(), "notes.db")
		copyDatabase(t, path, target)
		killAtSomeMoment(startWorker(t, "migrate", target, key.hex()), round, 600*time.Millisecond)
		if wasMigrated(t, target, key, operations) {
			after++
		} else {
			before++
		}
	}
	t.Logf("%d kills during create and backup: %d finished files all good, %d drafts left and removed", 2*rounds, finished, abandoned)
	t.Logf("%d kills around a migration: %d not migrated, %d migrated, 0 in between", rounds, before, after)
	if gateRounds(0, 1) == 1 && (finished == 0 || abandoned == 0 || before == 0 || after == 0) {
		t.Error("the kills did not cover every case")
	}
}

// slowLayer reports each write to a database file and pauses, so that a kill can land after any of them.
type slowLayer struct{ systemLayer }

func (l slowLayer) OpenFilename(name *vfs.Filename, flags vfs.OpenFlag) (vfs.File, vfs.OpenFlag, error) {
	file, openedFlags, err := l.systemLayer.OpenFilename(name, flags)
	if opened, ok := file.(systemFile); ok && flags&vfs.OPEN_MAIN_DB != 0 {
		return slowFile{opened}, openedFlags, err
	}
	return file, openedFlags, err
}

type slowFile struct{ systemFile }

func (f slowFile) WriteAt(content []byte, offset int64) (int, error) {
	written, err := f.systemFile.WriteAt(content, offset)
	fmt.Println("begin", "page", offset/pageSize)
	time.Sleep(5 * time.Millisecond)
	return written, err
}

// migrateSlowly opens and closes a database. The migration is short enough for SQLite to move the WAL only at the end.
func migrateSlowly(ctx context.Context, path string, key Key) error {
	slow := slowLayer{systemLayer{vfs.Find("").(vfs.VFSFilename)}}
	vfs.Register(plainLayer, slow)
	vfs.Register(encryptedLayer, adiantum.Wrap(slow, nil))
	return reportAndWait(func() error {
		opened, err := Open(ctx, path, key)
		if err != nil {
			return err
		}
		return opened.Close()
	})
}

// A kill between two pages, while the WAL of a migration is moved into the file, leaves a database that opens.
func TestGateKillsWhileTheWALIsMoved(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		path := filepath.Join(t.TempDir(), "notes.db")
		old := createBeforeSync(t, path, key)
		if _, err := old.database.ExecContext(t.Context(), gateSchema); err != nil {
			t.Fatal(err)
		}
		const operations = 20
		for operation := 1; operation <= operations; operation++ {
			if err := writeOperation(t.Context(), old, "parent", operation); err != nil {
				t.Fatal(err)
			}
		}
		closeStore(t, old)

		inside := 0
		for pages := 1; ; pages += gateRounds(4, 1) {
			target := filepath.Join(t.TempDir(), "notes.db")
			copyDatabase(t, path, target)
			victim := startWorker(t, "migrate slowly", target, key.text())
			waitUntil(victim, func() bool { return victim.started() >= 1+pages || victim.confirmed() > 0 })
			finished := victim.confirmed() > 0
			victim.kill()
			requireDatabase(t, target, key, map[string]int{"parent": operations})
			if finished {
				break
			}
			inside++
		}
		t.Logf("%d kills while the WAL was moved", inside)
		if inside < 5 {
			t.Error("too few kills landed while the WAL was moved")
		}
	})
}

func interruptedMigrations() []string {
	return append(append([]string{}, migrations...),
		`CREATE TABLE added (id INTEGER, content BLOB)`,
		`WITH RECURSIVE counter(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM counter WHERE n < 4000)
			INSERT INTO added SELECT n, randomblob(1500) FROM counter`,
		`CREATE TABLE added_last (id INTEGER)`)
}

// wasMigrated fails the test if the database is anything between not migrated and migrated.
func wasMigrated(t *testing.T, path string, key Key, operations int) bool {
	t.Helper()
	released, interrupted := migrations, interruptedMigrations()
	opened, err := Open(t.Context(), path, key)
	if errors.Is(err, ErrNewerVersion) {
		migrations = interrupted
		defer func() { migrations = released }()
		opened, err = Open(t.Context(), path, key)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	database := opened.database
	requireOperations(t, opened, map[string]int{"parent": operations})
	version, err := schemaVersion(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	var tables, rows int
	err = database.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_schema WHERE name LIKE 'added%'`).Scan(&tables)
	if err == nil && tables > 0 {
		err = database.QueryRowContext(t.Context(), `SELECT count(*) FROM added`).Scan(&rows)
	}
	if err != nil {
		t.Fatal(err)
	}
	migrated := version == len(interrupted) && tables == 2 && rows == 4000
	if !migrated && (version != len(released) || tables != 0) {
		t.Errorf("half migrated: version %d, %d tables, %d rows", version, tables, rows)
	}
	return migrated
}

// Test 5. A kill during a restore leaves the previous database complete, under its own or its new name, and the
// restore can be repeated.
func TestGateKillsDuringRestore(t *testing.T) {
	key := GenerateKey()
	path, backup, confirmed := crashedDatabase(t, t.TempDir(), key)
	before, between, after := 0, 0, 0
	rounds := gateRounds(5, 40)
	for round := range rounds {
		folder := t.TempDir()
		target := filepath.Join(folder, "notes.db")
		copyDatabase(t, path, target)
		victim := startWorker(t, "restore", target, key.hex(), backup)
		if round%4 == 3 {
			waitForStarted(victim, 2) // The swap.
			victim.kill()
		} else {
			killAtSomeMoment(victim, round, 250*time.Millisecond)
		}

		renamed := replacedDatabases(t, target)
		exists, err := fileExists(target)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case exists && len(renamed) == 0:
			before++
			continueWith := filepath.Join(t.TempDir(), "notes.db") // Opening the original would settle its WAL.
			copyDatabase(t, target, continueWith)
			requireDatabase(t, continueWith, key, confirmed)
		case !exists && len(renamed) == 1:
			between++
			if _, err := Open(t.Context(), target, key); !errors.Is(err, ErrRestoreInterrupted) {
				t.Errorf("no database at the path: got %v, want %v", err, ErrRestoreInterrupted)
			}
		case exists && len(renamed) == 1:
			after++
			requireDatabase(t, target, key, map[string]int{"parent": operationsInBackup})
		default:
			t.Fatalf("database present %t, replaced databases %v", exists, renamed)
		}

		if _, err := Restore(t.Context(), backup, target, key); err != nil {
			t.Fatal(err)
		}
		saved := requireDatabase(t, target, key, map[string]int{"parent": operationsInBackup})
		if saved["parent"] != operationsInBackup || saved["crashed"] != 0 {
			t.Errorf("the repeated restore holds %v", saved)
		}
		requireDatabase(t, replacedDatabases(t, target)[0], key, confirmed) // The oldest is the crashed one.
	}
	t.Logf("%d kills around a restore: %d before the swap, %d inside it, %d after it", rounds, before, between, after)
	if gateRounds(0, 1) == 1 && (before == 0 || between == 0 || after == 0) {
		t.Error("the kills did not cover every case")
	}
}

func replacedDatabases(t *testing.T, path string) []string {
	t.Helper()
	return databasesNamed(t, path+".replaced-*")
}

// databasesNamed leaves out the side files, which a killed process can leave beside any database.
func databasesNamed(t *testing.T, pattern string) (databases []string) {
	t.Helper()
	names, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if !strings.HasSuffix(name, "-wal") && !strings.HasSuffix(name, "-shm") {
			databases = append(databases, name)
		}
	}
	return databases
}

// Test 6. A kill while free space is released loses and damages nothing, beside a process that reads and writes.
func TestGateKillsWhileReleasingSpace(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		path := filepath.Join(t.TempDir(), "notes.db")
		opened := createGateStore(t, path, key)
		if err := writeOperation(t.Context(), opened, "parent", 1); err != nil {
			t.Fatal(err)
		}
		server := startWorker(t, "serve", path, key.text())
		server.waitForConfirmed(1)

		const rows = 4000
		unusedPages := func() (count int) {
			t.Helper()
			if err := opened.database.QueryRowContext(t.Context(), `PRAGMA freelist_count`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			return count
		}
		inside := 0
		rounds := gateRounds(3, 20)
		for round := range rounds {
			if round > 0 {
				execute(t, opened, `DELETE FROM filler`)
			}
			fillDatabase(t, opened, rows)
			execute(t, opened, `DELETE FROM filler WHERE id % 4 != ?`, round%4)
			before := unusedPages()
			victim := startWorker(t, "release", path, key.text())
			if round%2 == 0 {
				waitUntil(victim, func() bool { return unusedPages() < before || victim.confirmed() > 0 })
				victim.kill()
			} else {
				killAtSomeMoment(victim, round, 300*time.Millisecond)
			}
			if left := unusedPages(); left > 0 && left < before {
				inside++
			}
			if err := opened.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
			requireFillerRows(t, opened, rows/4)
		}
		summary := server.finish()
		if !strings.HasSuffix(summary, ", 0 errors") {
			t.Fatalf("the process beside it failed: %s", summary)
		}
		if err := opened.ReleaseFreeSpace(t.Context()); err != nil {
			t.Fatal(err)
		}
		if left := unusedPages(); left != 0 {
			t.Errorf("%d unused pages are left", left)
		}
		requireOperations(t, opened, server.confirmedByName())
		requireFillerRows(t, opened, rows/4)
		var pages int64
		if err := opened.database.QueryRowContext(t.Context(), `PRAGMA page_count`).Scan(&pages); err != nil {
			t.Fatal(err)
		}
		closeStore(t, opened)
		if size := fileSize(t, path); size != pages*4096 {
			t.Errorf("the file has %d bytes for %d pages", size, pages)
		}
		requireChecksumOnEveryPage(t, path, key)
		t.Logf("%d kills, %d with the release half done; process beside it: %s", rounds, inside, summary)
		if gateRounds(0, 1) == 1 && inside == 0 {
			t.Error("no kill landed during a release")
		}
	})
}
