//go:build !windows

package store

import "syscall"

func freeSpaceAt(folder string) (uint64, error) {
	var found syscall.Statfs_t
	if err := syscall.Statfs(folder, &found); err != nil {
		return 0, err
	}
	return uint64(found.Bavail) * uint64(found.Bsize), nil
}
