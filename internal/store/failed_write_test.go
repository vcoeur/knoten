//go:build linux

package store

import (
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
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

func TestFailedWritesLoseNothingConfirmed(t *testing.T) {
	const unlimited = ^uint64(0)
	signal.Ignore(syscall.SIGXFSZ)
	defer signal.Reset(syscall.SIGXFSZ)
	defer limitFileSize(t, unlimited)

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
