//go:build !windows

package store

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// lockWholeFile creates a file if needed, and takes a lock that the system releases when the program ends.
func lockWholeFile(path string) (io.Closer, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrServed
		}
		return nil, err
	}
	return file, nil
}
