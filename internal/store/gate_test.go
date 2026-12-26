package store

// The data-safety gate: tests that kill or overlap real processes working on one database. Tests 1 to 3 are here,
// 4 to 6 in interruption_test.go. By default they run a few rounds. KNOTEN_STORE_GATE=full runs the counts that a
// release needs (make go-gate).

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
)

func gateRounds(quick, full int) int {
	if os.Getenv("KNOTEN_STORE_GATE") == "full" {
		return full
	}
	return quick
}

func createGateStore(t *testing.T, path string, key Key) *Store {
	t.Helper()
	created := createStore(t, path, key)
	if _, err := created.database.ExecContext(t.Context(), gateSchema); err != nil {
		t.Fatal(err)
	}
	return created
}

// Test 1. After a kill that leaves confirmed rows only in the WAL, a bad key changes no byte of any file.
func TestGateBadKeysAfterACrash(t *testing.T) {
	refusals, confirmedTotal := 0, 0
	for round := range gateRounds(2, 20) {
		for _, withIndex := range []bool{true, false} {
			t.Run(fmt.Sprintf("round %d, WAL index present %t", round, withIndex), func(t *testing.T) {
				folder, key := t.TempDir(), GenerateKey()
				path := filepath.Join(folder, "notes.db")
				created := createGateStore(t, path, key)
				const rowsInDatabase = 5
				for operation := 1; operation <= rowsInDatabase; operation++ {
					if err := writeOperation(t.Context(), created, "parent", operation); err != nil {
						t.Fatal(err)
					}
				}
				closeStore(t, created) // Moves these rows out of the WAL.

				writer := startWorker(t, "write", path, key.hex(), "crashed", "0")
				confirmed := writer.waitForConfirmed(20)
				writer.kill()
				confirmed = max(confirmed, writer.confirmed())
				confirmedTotal += confirmed
				if operations := operationsWithoutWAL(t, path, key); operations != rowsInDatabase {
					t.Fatalf("the database file alone holds %d operations: the WAL is not the only copy", operations)
				}
				if !withIndex {
					if err := os.Remove(path + "-shm"); err != nil {
						t.Fatal(err)
					}
				}
				before := folderContent(t, folder)
				if len(before[path+"-wal"]) == 0 {
					t.Fatal("the crash left no WAL")
				}

				wrong := GenerateKey().hex()
				lastDigit := "0"
				if strings.HasSuffix(key.hex(), lastDigit) {
					lastDigit = "1"
				}
				almostRight := key.hex()[:63] + lastDigit
				for _, attempt := range []struct{ label, key, want string }{
					{"wrong key", wrong, ErrWrongKey.Error()},
					{"last digit wrong", almostRight, ErrWrongKey.Error()},
					{"missing key, opened as unencrypted", "", ErrKeyNeeded.Error()},
					{"malformed key, too short", key.hex()[:63], ErrMalformedKey.Error()},
					{"malformed key, not hexadecimal", "xy" + key.hex()[2:], ErrMalformedKey.Error()},
				} {
					opener := startWorker(t, "open", path, attempt.key)
					got := opener.finish()
					if got != attempt.want {
						t.Errorf("%s: got %q, want %q", attempt.label, got, attempt.want)
					}
					requireSameContent(t, before, folderContent(t, folder))
					refusals++
				}

				if err := checkBeforeOpening(path, key); err != nil {
					t.Errorf("the read-only check refused the right key: %v", err)
				}
				requireSameContent(t, before, folderContent(t, folder))

				recovered, err := Open(t.Context(), path, key)
				if err != nil {
					t.Fatal(err)
				}
				defer recovered.Close()
				requireOperations(t, recovered, map[string]int{"parent": rowsInDatabase, "crashed": confirmed})
			})
		}
	}
	t.Logf("%d refused attempts, no byte changed; %d confirmed operations all found", refusals, confirmedTotal)
}

// Test 2. Every backup made while another process writes constantly is complete, consistent and undamaged.
func TestGateBackupsDuringWrites(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes.db")
	source := createGateStore(t, path, key)
	for operation := 1; operation <= gateRounds(400, 2600); operation++ {
		if err := writeOperation(t.Context(), source, "parent", operation); err != nil {
			t.Fatal(err)
		}
	}
	writer := startWorker(t, "write", path, key.hex(), "writer", "0")
	writer.waitForConfirmed(1)

	rounds := gateRounds(3, 20)
	var slowest time.Duration
	var size int64
	for round := range rounds {
		target := filepath.Join(folder, fmt.Sprintf("backup-%d.db", round))
		before := writer.confirmed()
		started := time.Now()
		if err := source.Backup(t.Context(), target); err != nil {
			t.Fatalf("backup %d: %v", round, err)
		}
		slowest = max(slowest, time.Since(started))
		after := writer.confirmed()
		if after == before {
			t.Fatalf("backup %d: nothing was written during it", round)
		}
		requireChecksumOnEveryPage(t, target, key)
		backup, err := Open(t.Context(), target, key)
		if err != nil {
			t.Fatalf("backup %d: %v", round, err)
		}
		held := requireOperations(t, backup, map[string]int{"writer": before})
		if held["writer"] > after+1 { // One operation may be saved but not yet reported.
			t.Errorf("backup %d holds operation %d, but only %d were confirmed after it", round, held["writer"], after)
		}
		closeStore(t, backup)
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		size = info.Size()
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
	writer.kill()
	requireOperations(t, source, map[string]int{"writer": writer.confirmed()})
	t.Logf("%d of %d backups good; %d operations written meanwhile; last backup %d MB; slowest %v",
		rounds, rounds, writer.confirmed(), size>>20, slowest.Round(time.Millisecond))
}

// Test 3. A process killed at random moments loses nothing confirmed, for itself or for a process that keeps
// reading and writing, and no reader ever receives a wrong value.
func TestGateKillsBesideARunningProcess(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	path := filepath.Join(folder, "notes.db")
	created := createGateStore(t, path, key)
	if err := writeOperation(t.Context(), created, "parent", 1); err != nil { // Gives the readers something to read.
		t.Fatal(err)
	}
	closeStore(t, created)
	server := startWorker(t, "serve", path, key.hex())
	server.waitForConfirmed(1)

	confirmed := map[string]int{"parent": 1}
	killedOpening, killedDuringWrite := 0, 0
	kills := gateRounds(8, 60)
	for round := range kills {
		name := fmt.Sprintf("killed-%d", round)
		autocheckpoint := "0"
		if round%2 == 1 {
			autocheckpoint = "20" // Copies the WAL to the database often, so that kills also land there.
		}
		victim := startWorker(t, "write", path, key.hex(), name, autocheckpoint)
		switch round % 6 { // Short delays land while the process starts or opens the database.
		case 0:
			time.Sleep(rand.N(5 * time.Millisecond))
		case 3:
			time.Sleep(rand.N(30 * time.Millisecond))
		default:
			victim.waitForConfirmed(1)
			time.Sleep(time.Duration(rand.IntN(200)) * time.Millisecond)
		}
		victim.kill()
		confirmed[name] = victim.confirmed()
		switch started := victim.started(); {
		case started == 0:
			killedOpening++
		case started > victim.confirmed():
			killedDuringWrite++
		}
		if round%5 == 0 {
			intruder := startWorker(t, "open", path, GenerateKey().hex())
			if got := intruder.finish(); got != ErrWrongKey.Error() {
				t.Errorf("a wrong key beside running processes: got %q", got)
			}
		}
	}
	summary := server.finish()
	if !strings.HasSuffix(summary, ", 0 errors") {
		t.Fatalf("the running process failed: %s", summary)
	}
	for name, count := range server.confirmedByName() {
		confirmed[name] = count
	}

	survivor, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer survivor.Close()
	total := 0
	for _, count := range confirmed {
		total += count
	}
	saved := requireOperations(t, survivor, confirmed)
	t.Logf("%d kills: %d before the first write, %d during a write", kills, killedOpening, killedDuringWrite)
	t.Logf("%d confirmed operations all found, %d saved; running process: %s", total, sum(saved), summary)
	if gateRounds(0, 1) == 1 && (killedOpening == 0 || killedDuringWrite == 0) {
		t.Error("the kills did not cover both opening and writing")
	}
}

func sum(counts map[string]int) (total int) {
	for _, count := range counts {
		total += count
	}
	return total
}

// requireOperations checks the whole database and every stored value, then that each writer's confirmed
// operations are there. It returns the number of operations that each writer saved.
func requireOperations(t *testing.T, source *Store, confirmed map[string]int) map[string]int {
	t.Helper()
	if err := source.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved, err := verifyHistory(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	for writer, count := range confirmed {
		if saved[writer] < count {
			t.Errorf("%s confirmed %d operations, but only %d are saved", writer, count, saved[writer])
		}
		if saved[writer] > count+1 && writer != "writer" {
			t.Errorf("%s confirmed %d operations, but %d are saved", writer, count, saved[writer])
		}
	}
	return saved
}

// operationsWithoutWAL counts what the database file holds on its own.
func operationsWithoutWAL(t *testing.T, path string, key Key) int {
	t.Helper()
	copied := filepath.Join(t.TempDir(), "without-wal.db")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied, content, 0o600); err != nil {
		t.Fatal(err)
	}
	alone, err := Open(t.Context(), copied, key)
	if err != nil {
		t.Fatal(err)
	}
	defer alone.Close()
	saved, err := verifyHistory(t.Context(), alone)
	if err != nil {
		t.Fatal(err)
	}
	return sum(saved)
}

func readEveryPage(ctx context.Context, database *sql.DB) error {
	connection, err := database.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	return connection.Raw(func(driverConnection any) error {
		raw := driverConnection.(driver.Conn).Raw()
		file, err := mainFile(raw)
		if err != nil {
			return err
		}
		size, err := file.Size()
		if err != nil {
			return err
		}
		const lockPageOffset = 1 << 30 // SQLite locks this page and never writes it.
		page := make([]byte, 4096)
		for offset := int64(0); offset < size; offset += int64(len(page)) {
			if offset == lockPageOffset {
				continue
			}
			if _, err := file.ReadAt(page, offset); err != nil {
				return fmt.Errorf("page at offset %d of %d: %w", offset, size, err)
			}
		}
		return nil
	})
}
