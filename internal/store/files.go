package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"runtime"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/vfs"
)

// lockFile takes the lock that SQLite takes on a whole database, and fails if any program has the file open
// through SQLite: with ErrInUse, unless the cause is something else. The system releases the lock when the process ends. Closing the result releases it earlier.
func lockFile(path string) (io.Closer, error) {
	// Opening a connection without using it gives access to SQLite's locks and reads nothing but the header.
	connection, err := sqlite3.OpenFlags(
		databaseAddress(path, plainLayer, url.Values{"mode": {"rw"}}),
		sqlite3.OPEN_READWRITE|sqlite3.OPEN_URI)
	if err != nil {
		return nil, err
	}
	file, err := mainFile(connection)
	if err == nil {
		err = file.Lock(vfs.LOCK_SHARED)
	}
	if err == nil {
		err = file.Lock(vfs.LOCK_EXCLUSIVE)
	}
	// The file layer has its own error type, which it does not export: only the text can be compared.
	if err != nil && err.Error() == sqlite3.BUSY.Error() {
		err = fmt.Errorf("%w: %w", ErrInUse, err)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", path, err), connection.Close())
	}
	return connection, nil
}

func fileExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func createPrivateFile(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
}

// copyFile copies a file to a new private file and waits until its content is on the disk.
func copyFile(ctx context.Context, source, target string) error {
	from, err := os.Open(source)
	if err != nil {
		return err
	}
	defer from.Close()
	return copyOpenFile(ctx, from, target)
}

func copyOpenFile(ctx context.Context, from io.Reader, target string) error {
	to, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(to, cancellableReader{ctx, from})
	if err := errors.Join(copyErr, to.Sync(), to.Close()); err != nil {
		return errors.Join(err, os.Remove(target))
	}
	return nil
}

// cancellableReader fails once its context is cancelled, which stops a copy.
type cancellableReader struct {
	ctx    context.Context
	source io.Reader
}

func (r cancellableReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(buffer)
}

// syncPath waits until a file or folder is on the disk.
func syncPath(path string) error {
	flag := os.O_RDWR // Windows only syncs files opened for writing.
	if info, err := os.Stat(path); err != nil {
		return err
	} else if info.IsDir() {
		flag = os.O_RDONLY
	}
	file, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

// syncFolder makes the names in a folder survive a power cut. Windows cannot do this. Tests replace it.
var syncFolder = func(folder string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return syncPath(folder)
}
