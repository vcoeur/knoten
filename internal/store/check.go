package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrDamaged means that a part of the database that was read, or that Check looked at, is damaged.
var ErrDamaged = errors.New("the database is damaged")

// Check reads the whole database and returns ErrDamaged, with details, if anything is wrong with
// its structure, its foreign keys or its page checksums. Unused pages hold no notes and are not read.
func (s *Store) Check(ctx context.Context) error {
	// New connections have empty caches, so every page is read from the disk and its checksum verified.
	database, err := openDatabase(s.path, s.key)
	if err != nil {
		return fmt.Errorf("check the database: %w", err)
	}
	defer database.Close()
	return inTransaction(ctx, database, &sql.TxOptions{ReadOnly: true}, func(transaction *sql.Tx) error {
		return errors.Join(checkStructure(ctx, transaction), checkForeignKeys(ctx, transaction))
	})
}

func checkStructure(ctx context.Context, transaction *sql.Tx) error {
	rows, err := transaction.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return fmt.Errorf("check the structure: %w", err)
	}
	defer rows.Close()
	var findings []string
	for rows.Next() {
		var finding string
		if err := rows.Scan(&finding); err != nil {
			return fmt.Errorf("check the structure: %w", err)
		}
		findings = append(findings, finding)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check the structure: %w", err)
	}
	if len(findings) == 1 && findings[0] == "ok" {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrDamaged, strings.Join(findings, "; "))
}

func checkForeignKeys(ctx context.Context, transaction *sql.Tx) error {
	broken, err := countBrokenReferences(ctx, transaction)
	if err != nil {
		return err
	}
	if broken > 0 {
		return fmt.Errorf("%w: %d rows refer to a row that does not exist", ErrDamaged, broken)
	}
	return nil
}

func countBrokenReferences(ctx context.Context, transaction *sql.Tx) (count int, err error) {
	if err := transaction.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&count); err != nil {
		return 0, fmt.Errorf("check the foreign keys: %w", err)
	}
	return count, nil
}
