package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ErrDestinationExists means that a new database or backup would replace an existing file.
var ErrDestinationExists = errors.New("the destination already exists")

// sideFileSuffixes name the files that SQLite keeps beside a database.
var sideFileSuffixes = []string{"-wal", "-shm", "-journal"}

const (
	draftFolderPrefix = ".knoten-unfinished-"
	draftName         = "unfinished.db"
	draftLockName     = "lock"
)

// createLink is replaced in tests, to act as a file system without links.
var createLink = os.Link

// draft is a database being built in a private folder beside its destination.
// It gets its final name only once it is complete, so an interrupted run never leaves a file that looks finished.
// Its lock ends with the process, which tells a draft in use from one that a killed process left behind.
type draft struct {
	folder      string
	path        string
	destination string
	lock        io.Closer
}

// newDraft also removes the drafts that killed processes left in the same place.
func newDraft(destination string) (*draft, error) {
	parent := filepath.Dir(destination)
	removeAbandonedDrafts(parent)
	folder, err := os.MkdirTemp(parent, draftFolderPrefix+"*")
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(folder, draftLockName)
	if err := createPrivateFile(lockPath); err != nil {
		return nil, errors.Join(err, os.RemoveAll(folder))
	}
	lock, err := lockFile(lockPath)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(folder))
	}
	return &draft{folder, filepath.Join(folder, draftName), destination, lock}, nil
}

// removeAbandonedDrafts ignores errors: a draft that cannot be removed only wastes space.
func removeAbandonedDrafts(parent string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, entry := range entries {
		folder := filepath.Join(parent, entry.Name())
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), draftFolderPrefix) || !holdsOnlyADraft(folder) {
			continue
		}
		// A living process locks its draft before it creates the database seen above.
		if lock, err := lockFile(filepath.Join(folder, draftLockName)); err == nil {
			removeDraft(folder, lock)
		}
	}
}

// holdsOnlyADraft is false for a folder without a database: its process may be about to lock it.
func holdsOnlyADraft(folder string) bool {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return false
	}
	hasDatabase := false
	for _, entry := range entries {
		switch entry.Name() {
		case draftName:
			hasDatabase = true
		case draftLockName, draftName + "-wal", draftName + "-shm", draftName + "-journal":
		default:
			return false
		}
	}
	return hasDatabase
}

// removeDraft deletes the database last, because holdsOnlyADraft recognises a draft by it,
// and releases the lock before deleting its file, because Windows cannot delete an open file.
func removeDraft(folder string, lock io.Closer) {
	for _, suffix := range append(sideFileSuffixes[:len(sideFileSuffixes):len(sideFileSuffixes)], "") {
		os.Remove(filepath.Join(folder, draftName+suffix))
	}
	lock.Close()
	os.Remove(filepath.Join(folder, draftLockName))
	os.Remove(folder)
}

// checkDestinationFree also refuses leftover side files: SQLite would apply an old WAL to the new database.
func checkDestinationFree(destination string) error {
	for _, suffix := range append([]string{""}, sideFileSuffixes...) {
		exists, err := fileExists(destination + suffix)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%s: %w", destination+suffix, ErrDestinationExists)
		}
	}
	return nil
}

// checkComplete refuses a closed draft whose WAL is still there. SQLite reports no error when it cannot move the WAL into the file.
func (d *draft) checkComplete() error {
	for _, suffix := range sideFileSuffixes {
		if _, err := os.Lstat(d.path + suffix); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the new database could not be completed (SQLite left its %s file). The disk is probably full: "+
				"make room and try again", suffix)
		}
	}
	return nil
}

// publish gives the closed draft its final name. After that it never deletes the file, even if it returns
// an error: another program may already have opened it.
func (d *draft) publish() error {
	if err := d.checkComplete(); err != nil {
		return err
	}
	if err := syncPath(d.path); err != nil {
		return err
	}
	if err := checkDestinationFree(d.destination); err != nil {
		return err
	}
	// A link, unlike a rename, fails if another program has just created the destination.
	err := createLink(d.path, d.destination)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", d.destination, ErrDestinationExists)
	}
	if linksAreUnsupported(err) {
		err = os.Rename(d.path, d.destination)
	}
	if err != nil {
		return err
	}
	d.discard() // At once: until then the file has two names, and deleting one would free no space.
	if err := syncFolder(filepath.Dir(d.destination)); err != nil {
		return fmt.Errorf("%s is complete, but a power cut could still remove it: %w", d.destination, err)
	}
	return nil
}

// linksAreUnsupported recognises the errors of file systems without links, such as exFAT.
func linksAreUnsupported(err error) bool {
	const notPermittedOrInvalidFunction = syscall.Errno(1) // What Linux (EPERM) and Windows return for exFAT.
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, notPermittedOrInvalidFunction)
}

func (d *draft) discard() {
	removeDraft(d.folder, d.lock)
}
