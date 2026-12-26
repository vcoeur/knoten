package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

// ErrDamaged means that Check found the database damaged.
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
	err = inTransaction(ctx, database, &sql.TxOptions{ReadOnly: true}, func(transaction *sql.Tx) error {
		return errors.Join(checkStructure(ctx, transaction), checkForeignKeys(ctx, transaction))
	})
	if errors.Is(err, sqlite3.IOERR_DATA) || errors.Is(err, sqlite3.CORRUPT) || errors.Is(err, sqlite3.NOTADB) {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	return err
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
	var broken int
	err := transaction.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&broken)
	if err != nil {
		return fmt.Errorf("check the foreign keys: %w", err)
	}
	if broken > 0 {
		return fmt.Errorf("%w: %d rows refer to a row that does not exist", ErrDamaged, broken)
	}
	return nil
}
