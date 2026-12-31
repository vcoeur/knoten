//go:build !windows

package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

// copyBackup accepts any closed knoten database, even one that a crash or an earlier Restore left with a WAL.
func copyBackup(ctx context.Context, backup, target string) error {
	before, err := os.Stat(backup)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	hasWAL, err := fileExists(backup + "-wal")
	if err != nil {
		return err
	}
	if hasWAL {
		lock, err := lockFile(backup)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := copyFile(ctx, backup+"-wal", target+"-wal"); err != nil {
			return err
		}
	}
	if err := copyFile(ctx, backup, target); err != nil {
		return err
	}
	// Without a WAL there was no lock, because the backup may be on a disk that cannot be written.
	after, err := os.Stat(backup)
	if err != nil {
		return err
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		return ErrInUse
	}
	return nil
}
