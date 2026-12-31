package store

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ncruces/go-sqlite3"
)

func TestRestoreRefusesABackupOpenForWriting(t *testing.T) {
	withAndWithoutWAL(t, func(t *testing.T, withWAL bool) {
		folder, key := t.TempDir(), GenerateKey()
		backup, target := closedBackup(t, folder, key, withWAL), filepath.Join(folder, "new.db")
		refuse := func(name string) {
			t.Helper()
			if _, err := Restore(t.Context(), backup, target, key); !errors.Is(err, ErrInUse) {
				t.Errorf("%s: got %v, want %v", name, err, ErrInUse)
			}
			if exists, err := fileExists(target); err != nil || exists {
				t.Errorf("%s: a database was made (%v)", name, err)
			}
		}
		// It has no lock, and makes no WAL.
		idle, err := sqlite3.OpenFlags(databaseAddress(backup, layerFor(key), url.Values{"mode": {"rw"}}), sqlite3.OPEN_READWRITE|sqlite3.OPEN_URI)
		if err != nil {
			t.Fatal(err)
		}
		refuse("a connection that does nothing")
		if err := idle.Close(); err != nil {
			t.Fatal(err)
		}
		if withWAL {
			writer, err := os.OpenFile(backup+"-wal", os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			refuse("only the WAL is open")
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := Restore(t.Context(), backup, target, key); err != nil {
			t.Fatal(err)
		}
		requireOldState(t, target, key)
	})
}

func TestNobodyCanChangeTheFilesOfABackupDuringTheCopy(t *testing.T) {
	withAndWithoutWAL(t, func(t *testing.T, withWAL bool) {
		folder, key := t.TempDir(), GenerateKey()
		backup, target := closedBackup(t, folder, key, withWAL), filepath.Join(folder, "copy.db")
		files := []string{backup}
		if withWAL {
			files = append(files, backup+"-wal")
		}
		attempts := 0
		ctx := watchedContext{t.Context(), func() {
			attempts++
			for _, file := range files {
				writer, openErr := os.OpenFile(file, os.O_RDWR, 0)
				if openErr == nil {
					writer.Close()
				}
				const sharingViolation = syscall.Errno(32)
				if !errors.Is(openErr, sharingViolation) {
					t.Errorf("open %s for writing: got %v, want %v", filepath.Base(file), openErr, sharingViolation)
				}
				if os.Rename(file, file+".moved") == nil || os.Remove(file) == nil {
					t.Errorf("%s was renamed or removed", filepath.Base(file))
				}
			}
		}}
		if err := copyBackup(ctx, backup, target); err != nil {
			t.Fatal(err)
		}
		if attempts == 0 {
			t.Fatal("nothing was tried during the copy")
		}
		requireOldState(t, target, key)
	})
}

// On the other systems, SQLite's lock is needed, and it cannot be taken on such a file.
func TestRestoreOfAReadOnlyBackupWithAWAL(t *testing.T) {
	folder, key := t.TempDir(), GenerateKey()
	backup, target := closedBackup(t, folder, key, true), filepath.Join(folder, "new.db")
	if err := errors.Join(os.Chmod(backup, 0o400), os.Chmod(backup+"-wal", 0o400)); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), backup, target, key); err != nil {
		t.Fatal(err)
	}
	requireOldState(t, target, key)
}
