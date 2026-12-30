//go:build linux

package store

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// limitFileSize makes the system refuse to extend any file beyond a size, which acts like a full disk.
func limitFileSize(t *testing.T, size uint64) {
	t.Helper()
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	limit.Cur = min(size, limit.Max)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
}

const unlimited = ^uint64(0)

const limitedVariable = "KNOTEN_STORE_TEST_LIMITED"

// inLimitedProcess runs the calling test again in a process of its own, and is true only there. A limit holds for a whole
// process, and would also stop the files that the test program writes for go test, such as its log for the test cache.
func inLimitedProcess(t *testing.T) bool {
	t.Helper()
	if os.Getenv(limitedVariable) != "" {
		signal.Ignore(syscall.SIGXFSZ) // A refused write is then an error instead of the end of the process.
		return true
	}
	arguments := []string{"-test.run=^" + t.Name() + "$", "-test.v"}
	if deadline, exists := t.Deadline(); exists {
		// The child stops first, so that it can show where it hangs.
		arguments = append(arguments, fmt.Sprintf("-test.timeout=%s", time.Until(deadline)*9/10))
	}
	command := exec.Command(os.Args[0], arguments...)
	command.Env = append(os.Environ(), limitedVariable+"=1")
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "--- PASS: "+t.Name()+" ") {
		t.Fatalf("the test did not pass in its own process (%v):\n%s", err, output)
	}
	t.Logf("in its own process:\n%s", output)
	return false
}

func TestFailedWritesLoseNothingConfirmed(t *testing.T) {
	if !inLimitedProcess(t) {
		return
	}

	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes.db")
	opened := createGateStore(t, path, key)
	confirmed, failures := 0, 0
	write := func() {
		if err := writeOperation(t.Context(), opened, "writer", confirmed+1); err != nil {
			failures++
		} else {
			confirmed++
		}
	}
	limitFileSize(t, 2<<20)
	for failures < 30 && confirmed < 3000 {
		write()
	}
	if failures < 30 {
		t.Fatal("no write failed")
	}
	if err := opened.Backup(t.Context(), filepath.Join(folder, "backup.db")); err == nil {
		if saved := requireDatabase(t, filepath.Join(folder, "backup.db"), key, nil); saved["writer"] != confirmed {
			t.Errorf("a backup reported as good holds %d operations of %d", saved["writer"], confirmed)
		}
	}
	limitFileSize(t, unlimited)

	for range 20 {
		write()
	}
	if failures != 30 {
		t.Error("writing did not resume")
	}
	if saved := requireOperations(t, opened, nil); saved["writer"] != confirmed {
		t.Errorf("%d operations are saved, %d were confirmed", saved["writer"], confirmed)
	}
	closeStore(t, opened)
	if saved := requireDatabase(t, path, key, nil); saved["writer"] != confirmed {
		t.Errorf("after closing, %d operations are saved, %d were confirmed", saved["writer"], confirmed)
	}
	t.Logf("%d confirmed operations all found after %d failures", confirmed, failures)
}

// When the WAL fits on the disk but the file cannot grow, SQLite keeps the changes in the WAL and reports nothing, because
// they are saved. The file is then half old and half new. Every later start must still find everything.
func TestDatabaseOpensAfterItsFileCouldNotGrow(t *testing.T) {
	if !inLimitedProcess(t) {
		return
	}
	for _, withMigration := range []bool{true, false} {
		t.Run(fmt.Sprintf("migration %t", withMigration), func(t *testing.T) {
			bothKinds(t, func(t *testing.T, key Key) {
				path := filepath.Join(t.TempDir(), "notes.db")
				create := createStore
				if withMigration {
					create = createBeforeSync
				}
				created := create(t, path, key)
				if _, err := created.database.ExecContext(t.Context(), gateSchema); err != nil {
					t.Fatal(err)
				}
				operations := 0
				write := func(target *Store) {
					t.Helper()
					operations++
					if err := writeOperation(t.Context(), target, "parent", operations); err != nil {
						t.Fatal(err)
					}
				}
				for operations < 100 {
					write(created)
				}
				closeStore(t, created)

				size := fileSize(t, path)
				limitFileSize(t, uint64(size))
				for range 3 {
					opened, err := Open(t.Context(), path, key)
					if err != nil {
						t.Fatal(err)
					}
					write(opened)
					requireOperations(t, opened, map[string]int{"parent": operations})
					closeStore(t, opened)
				}
				if exists, err := fileExists(path + "-wal"); err != nil || !exists || fileSize(t, path) != size {
					t.Fatalf("the file could grow (%v)", err)
				}
				limitFileSize(t, unlimited)

				opened, err := Open(t.Context(), path, key)
				if err != nil {
					t.Fatal(err)
				}
				write(opened)
				requireOperations(t, opened, map[string]int{"parent": operations})
				closeStore(t, opened)
				requireChecksumOnEveryPage(t, path, key)
			})
		})
	}
}

// A restore that the disk has no room for fails before it touches the current database.
func TestRestoreWithoutRoomKeepsTheCurrentDatabase(t *testing.T) {
	if !inLimitedProcess(t) {
		return
	}
	fromOlderVersion := func(t *testing.T, path string, key Key) {
		old := createBeforeSync(t, path, key)
		fillDatabase(t, old, 100)
		closeStore(t, old)
	}
	withoutLog := func(t *testing.T, path string, key Key) {
		created := createStore(t, path, key)
		fillDatabase(t, created, 100)
		closeStore(t, created)
	}
	// Restore also accepts what a crash left, with the newest changes only in the log.
	withLog := func(t *testing.T, path string, key Key) {
		elsewhere := filepath.Join(t.TempDir(), "notes.db")
		closeStore(t, createStore(t, elsewhere, key))
		opened, err := Open(t.Context(), elsewhere, key)
		if err != nil {
			t.Fatal(err)
		}
		fillDatabase(t, opened, 100)
		copyDatabase(t, elsewhere, path)
		closeStore(t, opened)
	}
	for _, attempt := range []struct {
		name         string
		makeBackup   func(*testing.T, string, Key)
		missingBytes int64 // How much less than the largest file of the backup fits.
		want         string
	}{
		{"older schema", fromOlderVersion, 0, "make room and try again"},
		{"present schema with a log", withLog, 0, "make room and try again"},
		{"present schema", withoutLog, 1, "file too large"},
		{"present schema that just fits", withoutLog, 0, ""},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			bothKinds(t, func(t *testing.T, key Key) {
				folder := t.TempDir()
				path, backup := filepath.Join(folder, "notes.db"), filepath.Join(folder, "backup.db")
				current := createGateStore(t, path, key)
				if err := writeOperation(t.Context(), current, "current", 1); err != nil {
					t.Fatal(err)
				}
				closeStore(t, current)
				attempt.makeBackup(t, backup, key)
				before := folderContent(t, folder)

				largest := max(len(before[backup]), len(before[backup+"-wal"]))
				limitFileSize(t, uint64(int64(largest)-attempt.missingBytes))
				replaced, err := Restore(t.Context(), backup, path, key)
				limitFileSize(t, unlimited)
				if attempt.want == "" {
					if err != nil {
						t.Fatal(err)
					}
					requireDatabase(t, replaced, key, map[string]int{"current": 1})
					return
				}
				if err == nil || !strings.Contains(err.Error(), attempt.want) || replaced != "" {
					t.Errorf("got %q, %v, want an error with %q", replaced, err, attempt.want)
				}
				requireSameContent(t, before, folderContent(t, folder))
				if folders := draftFolders(t, folder); len(folders) != 0 {
					t.Errorf("%d unfinished copies are left", len(folders))
				}
				requireDatabase(t, path, key, map[string]int{"current": 1})

				if _, err := Restore(t.Context(), backup, path, key); err != nil {
					t.Errorf("with room again: %v", err)
				}
				requireChecksumOnEveryPage(t, path, key)
			})
		})
	}
}
