package store

import (
	"errors"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/vfs"
	"github.com/ncruces/go-sqlite3/vfs/adiantum"
)

// SQLite reaches files through named layers. The plain layer adapts the library's own to page checksums and to
// Restore. The encrypted layer is the library's encryption on top of the plain layer.
const (
	encryptedLayer = "knoten-encrypted"
	plainLayer     = "knoten-plain"
)

func init() {
	plain := systemLayer{vfs.Find("").(vfs.VFSFilename)}
	vfs.Register(plainLayer, plain)
	vfs.Register(encryptedLayer, adiantum.Wrap(plain, nil))
}

// systemLayer opens the files of the operating system, and databases as a databaseFile.
type systemLayer struct {
	vfs.VFSFilename
}

// OpenFilename opens a file.
func (l systemLayer) OpenFilename(name *vfs.Filename, flags vfs.OpenFlag) (vfs.File, vfs.OpenFlag, error) {
	file, openedFlags, err := l.VFSFilename.OpenFilename(name, flags)
	if err != nil || flags&vfs.OPEN_MAIN_DB == 0 {
		return file, openedFlags, err
	}
	if _, canBeMapped := file.(vfs.FileMemoryMapper); !canBeMapped {
		return file, openedFlags, nil
	}
	visible, ok := file.(systemFile)
	if !ok {
		return nil, openedFlags, errors.Join(errors.New("unexpected kind of database file"), file.Close())
	}
	return databaseFile{visible}, openedFlags, nil
}

// systemFile lists what SQLite may still use of an operating system file.
type systemFile interface {
	vfs.File
	vfs.FileSharedMemory
	vfs.FileLockState
	vfs.FileHasMoved
	vfs.FileSizeHint
	vfs.FilePersistWAL
	vfs.FilePowersafeOverwrite
}

// databaseFile hides the support for memory mapping. With page checksums on, the library offers mapping when it
// opens a file and withdraws it afterwards, then crashes when a checkpoint tries to use it.
type databaseFile struct {
	systemFile
}

// Lock refuses a file that Restore has replaced while this connection waited for the lock.
// The connection would otherwise use the old database together with the WAL of the new one.
func (f databaseFile) Lock(level vfs.LockLevel) error {
	wasUnlocked := f.LockState() == vfs.LOCK_NONE
	if err := f.systemFile.Lock(level); err != nil || !wasUnlocked {
		return err
	}
	moved, err := f.HasMoved()
	if err == nil && moved {
		err = sqlite3.CANTOPEN
	}
	if err != nil {
		f.Unlock(vfs.LOCK_NONE)
	}
	return err
}

// DeviceCharacteristics withdraws batch writes, an F2FS feature whose methods systemFile does not list.
func (f databaseFile) DeviceCharacteristics() vfs.DeviceCharacteristic {
	return f.systemFile.DeviceCharacteristics() &^ vfs.IOCAP_BATCH_ATOMIC
}

// unlockedLayer is the encrypted layer with the key already given.
// The library opens a backup's destination itself, from an address only, so no PRAGMA can carry the key.
type unlockedLayer struct {
	vfs.VFSFilename
	key Key
}

// OpenFilename opens a file and, if it is a database, unlocks it. Side files take the key from their database.
func (l unlockedLayer) OpenFilename(name *vfs.Filename, flags vfs.OpenFlag) (vfs.File, vfs.OpenFlag, error) {
	file, openedFlags, err := l.VFSFilename.OpenFilename(name, flags)
	if err != nil || flags&vfs.OPEN_MAIN_DB == 0 {
		return file, openedFlags, err
	}
	encrypted, ok := file.(vfs.FilePragma)
	if !ok {
		return nil, openedFlags, errors.Join(errors.New("the backup would not be encrypted"), file.Close())
	}
	if _, err := encrypted.Pragma("hexkey", l.key.hex()); err != nil {
		return nil, openedFlags, errors.Join(errors.New("the encryption layer refused the key"), file.Close())
	}
	return file, openedFlags, nil
}
