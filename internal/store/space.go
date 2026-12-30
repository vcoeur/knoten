package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
)

// ReleaseFreeSpace gives the space of deleted content back to the disk. Without it, the database keeps that space
// for later content. It works in short transactions, so other programs can read and write meanwhile, and it can
// be stopped at any moment and continued later.
//
// The file shrinks when SQLite moves the changes out of the WAL. While another program is reading, that can be
// later than the return of this function.
func (s *Store) ReleaseFreeSpace(ctx context.Context) error {
	const pagesPerStep = 256
	unusedBefore := -1
	for {
		var unused int
		err := s.Write(ctx, func(transaction *sql.Tx) error {
			if _, err := transaction.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pagesPerStep)); err != nil {
				return err
			}
			return transaction.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&unused)
		})
		if err != nil {
			return fmt.Errorf("release free space: %w", err)
		}
		// Without progress, another program is deleting faster than this one releases: leave the rest for later.
		if unused == 0 || unusedBefore >= 0 && unused >= unusedBefore {
			break
		}
		unusedBefore = unused
	}
	// A passive checkpoint never waits for other programs.
	if _, err := s.database.ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`); err != nil {
		return fmt.Errorf("release free space: %w", err)
	}
	return nil
}

// FreeSpace returns how many bytes this program can still write to the disk that has the database.
func (s *Store) FreeSpace() (uint64, error) {
	free, err := freeSpaceAt(filepath.Dir(s.path))
	if err != nil {
		return 0, fmt.Errorf("find out how much space is free: %w", err)
	}
	return free, nil
}
