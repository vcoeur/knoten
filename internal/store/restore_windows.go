package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// copyBackup accepts any closed knoten database, even one that a crash or an earlier Restore left with a WAL.
// It does not use SQLite's lock, which would keep this program from reading too. The time of a file does not help either:
// it can be late as long as a program has the file open.
func copyBackup(ctx context.Context, backup, target string) error {
	database, err := openUnchanging(backup)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrMissing
	}
	if err != nil {
		return err
	}
	defer database.Close()
	// Only now, because SQLite changes a WAL only while it has the database open for writing.
	wal, err := openUnchanging(backup + "-wal")
	if err == nil {
		defer wal.Close()
		err = copyOpenFile(ctx, wal, target+"-wal")
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return err
	}
	return copyOpenFile(ctx, database, target)
}

// openUnchanging opens a file for reading, so that nobody can write to it, rename it or delete it until it is closed.
// It returns ErrInUse if a program has the file open for writing. SQLite opens a WAL for writing even if it only reads.
func openUnchanging(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	const sharingViolation = syscall.Errno(32)
	if errors.Is(err, sharingViolation) {
		return nil, ErrInUse
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}
