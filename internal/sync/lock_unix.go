//go:build !windows

package sync

import (
	"errors"
	"os"
	"syscall"
)

// lockFile creates a file if needed, and takes a lock that the system releases when the file is closed or the program ends.
func lockFile(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrRoundRunning
		}
		return nil, err
	}
	return file, nil
}
