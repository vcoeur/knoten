package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ErrInUse means that a program, perhaps this one, still has the database open.
var ErrInUse = errors.New("the database is in use: close every program that uses it")

// ErrRestoreInterrupted means that a Restore was stopped between its two renames. There is no database at the
// path, and the error names the previous one.
var ErrRestoreInterrupted = errors.New("a restore was interrupted, so there is no database at this path")

// lockBlocksRename tells that the system cannot rename a file while it is open. Tests replace it.
var lockBlocksRename = runtime.GOOS == "windows"

// lockBlocksReading tells that the system lets nobody read the locked bytes of a file, not even the program that locked them
// if it opens the file again. SQLite locks some after the first GiB. Tests replace it.
var lockBlocksReading = runtime.GOOS == "windows"

// Restore puts a copy of a backup at destination. The key is that of the backup, which is only read.
// The replaced database keeps its own key.
//
// The copy is checked in full first. Only then is the database at destination, if there is one, renamed, together
// with the changes that its WAL holds. Restore returns that new name, or "" if there was no database.
// A WAL without its database is kept too, under a name of the same form.
// It returns ErrInUse if a program has the database open.
//
// Between the two renames there is no file at destination. A run killed at that moment leaves the previous
// database complete under its new name, and Restore can simply be run again.
func Restore(ctx context.Context, backup, destination string, key Key) (replaced string, err error) {
	if backup, err = realPath(backup); err != nil {
		return "", fmt.Errorf("restore the database: %w", err)
	}
	if destination, err = realPath(destination); err != nil {
		return "", fmt.Errorf("restore the database: %w", err)
	}
	draft, err := newDraft(destination)
	if err != nil {
		return "", fmt.Errorf("restore the database: %w", err)
	}
	defer draft.discard()
	if err := copyBackup(ctx, backup, draft.path); err != nil {
		return "", fmt.Errorf("copy %s: %w", backup, err)
	}
	if err := verifyCopy(ctx, draft.path, key); err != nil {
		return "", fmt.Errorf("verify %s: %w", backup, err)
	}
	// publish checks this too, but by then the current database has lost its name.
	if err := draft.checkComplete(); err != nil {
		return "", fmt.Errorf("the current database was not touched: %w", err)
	}
	replaced, err = setAside(ctx, destination)
	if err == nil {
		err = draft.publish()
	}
	if err != nil && replaced != "" {
		err = fmt.Errorf("%w (the previous database is now %s)", err, replaced)
	}
	if err != nil {
		return replaced, fmt.Errorf("replace the database: %w", err)
	}
	return replaced, nil
}

// realPath follows links, as SQLite does: the WAL is beside the real file.
func realPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return path, nil
	}
	return real, err
}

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
		if lockBlocksReading {
			lock.Close() // The second lock and the comparison below still show a change.
		}
	}
	if err := copyFile(ctx, backup, target); err != nil {
		return err
	}
	if hasWAL && lockBlocksReading {
		again, err := lockFile(backup) // The time of a change is only right once the program that made it has closed the file.
		if err != nil {
			return err
		}
		again.Close()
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

// setAside renames the database and its WAL. It returns the new name of the database, even with an error, once
// the database has it. The WAL is copied before the rename, so that at every moment one of the two names has the
// complete database.
func setAside(ctx context.Context, path string) (renamed string, err error) {
	err = checkDestinationFree(path)
	if err == nil {
		return "", nil
	}
	if !errors.Is(err, ErrDestinationExists) {
		return "", err
	}
	exists, err := fileExists(path) // An interrupted Restore can leave the WAL alone.
	if err != nil {
		return "", err
	}
	var lock io.Closer
	if exists {
		if lock, err = lockFile(path); err != nil {
			return "", err
		}
		defer lock.Close()
	}
	aside, err := freeDatedName(path)
	if err != nil {
		return "", err
	}
	for _, suffix := range []string{"-wal", "-journal"} { // SQLite can rebuild "-shm".
		err := copyFile(ctx, path+suffix, aside+suffix)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	folder := filepath.Dir(path)
	if err := syncFolder(folder); err != nil {
		return "", err
	}
	if exists {
		if lockBlocksRename {
			lock.Close() // As late as possible: a change made after the copy above would be lost.
		}
		if err := os.Rename(path, aside); err != nil {
			return "", err
		}
		renamed = aside
		if err := syncFolder(folder); err != nil {
			return renamed, err
		}
	}
	for _, suffix := range sideFileSuffixes {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return renamed, err
		}
	}
	// Otherwise a power cut could bring the old WAL back beside the new database.
	return renamed, syncFolder(folder)
}

// checkInterruptedRestore returns ErrRestoreInterrupted if there is no database at path but Restore left one beside it.
// It ignores a folder that cannot be listed: this only improves an error message.
func checkInterruptedRestore(path string) error {
	if exists, err := fileExists(path); exists || err != nil {
		return err
	}
	entries, _ := os.ReadDir(filepath.Dir(path)) // Sorted by name, so by date.
	previous := ""
	for _, entry := range entries {
		isSideFile := slices.ContainsFunc(sideFileSuffixes, func(suffix string) bool {
			return strings.HasSuffix(entry.Name(), suffix)
		})
		if strings.HasPrefix(entry.Name(), filepath.Base(path)+replacedMark) && !isSideFile {
			previous = filepath.Join(filepath.Dir(path), entry.Name())
		}
	}
	if previous == "" {
		return nil
	}
	return fmt.Errorf("%w: the previous database is %s. Restore it or a backup, or move it away to start again",
		ErrRestoreInterrupted, previous)
}

// replacedMark is what Restore adds to the name of a database that it replaces, before the date.
const replacedMark = ".replaced-"

func freeDatedName(path string) (string, error) {
	dated := path + replacedMark + time.Now().Format("2006-01-02-150405")
	name := dated
	for number := 2; ; number++ {
		err := checkDestinationFree(name)
		if !errors.Is(err, ErrDestinationExists) {
			return name, err
		}
		name = fmt.Sprintf("%s-%d", dated, number)
	}
}
