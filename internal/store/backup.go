package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/vfs"
)

// Backup writes a complete copy of the database, with the same key, while other processes keep working.
// The copy is reopened and checked in full before it gets its name. Backup returns ErrDestinationExists
// rather than replace a file.
func (s *Store) Backup(ctx context.Context, destination string) error {
	destination, err := filepath.Abs(destination)
	if err != nil {
		return fmt.Errorf("back up the database: %w", err)
	}
	if err := checkDestinationFree(destination); err != nil {
		return fmt.Errorf("back up the database: %w", err)
	}
	draft, err := newDraft(destination)
	if err != nil {
		return fmt.Errorf("back up the database: %w", err)
	}
	defer draft.discard()
	// The library writes wrong checksums when it copies into a file that does not have them yet.
	if err := createEmptyDatabase(draft.path, s.key); err != nil {
		return fmt.Errorf("prepare the backup: %w", err)
	}
	if err := s.copyInto(ctx, draft.path); err != nil {
		return fmt.Errorf("copy the database: %w", err)
	}
	if err := verifyCopy(ctx, draft.path, s.key); err != nil {
		return fmt.Errorf("verify the backup: %w", err)
	}
	if err := draft.publish(); err != nil {
		return fmt.Errorf("finish the backup: %w", err)
	}
	return nil
}

// copyInto fills an empty database and proves that the copy is complete.
func (s *Store) copyInto(ctx context.Context, path string) error {
	layer := plainLayer
	if !s.key.IsZero() {
		layer = "knoten-backup-" + rand.Text()
		vfs.Register(layer, unlockedLayer{vfs.Find(encryptedLayer).(vfs.VFSFilename), s.key})
		defer vfs.Unregister(layer)
	}
	address := databaseAddress(path, layer, url.Values{"mode": {"rw"}})

	connection, err := s.database.Conn(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	return connection.Raw(func(driverConnection any) error {
		source := driverConnection.(driver.Conn).Raw()
		// One read transaction for the whole copy: other programs' changes neither restart it nor
		// make the source differ from the copy when the two are compared.
		if err := source.Exec(`BEGIN`); err != nil {
			return err
		}
		return errors.Join(copyAndCompare(ctx, source, path, address, s.key), source.Exec(`ROLLBACK`))
	})
}

func copyAndCompare(ctx context.Context, source *sqlite3.Conn, path, address string, key Key) error {
	original, err := identifyContent(source)
	if err != nil {
		return err
	}
	backup, err := source.BackupInit("main", address)
	if err != nil {
		return err
	}
	if err := errors.Join(copyPages(ctx, backup), backup.Close()); err != nil {
		return err
	}
	return compareCopy(original, path, key)
}

// contentIdentity tells an incomplete copy from a complete one.
type contentIdentity struct {
	fileIdentity
	pageCount int
}

func identifyContent(connection *sqlite3.Conn) (identity contentIdentity, err error) {
	if identity.applicationID, err = queryInt(connection, `PRAGMA application_id`); err != nil {
		return contentIdentity{}, err
	}
	if identity.schemaVersion, err = queryInt(connection, `PRAGMA user_version`); err != nil {
		return contentIdentity{}, err
	}
	identity.pageCount, err = queryInt(connection, `PRAGMA page_count`)
	return identity, err
}

// compareCopy must see the copy before anything opens it normally, because that would add a missing schema.
func compareCopy(original contentIdentity, path string, key Key) error {
	connection, err := openUntouched(path, key)
	if err != nil {
		return err
	}
	defer connection.Close()
	copied, err := identifyContent(connection)
	if err != nil {
		return err
	}
	if copied != original {
		return fmt.Errorf("the copy is incomplete: it has %d pages of %d, and schema %d instead of %d",
			copied.pageCount, original.pageCount, copied.schemaVersion, original.schemaVersion)
	}
	return nil
}

// copyPages copies in steps so that a cancelled context stops it.
func copyPages(ctx context.Context, backup *sqlite3.Backup) error {
	const pagesPerStep = 256
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if done, err := backup.Step(pagesPerStep); done || err != nil {
			return err
		}
	}
}

func verifyCopy(ctx context.Context, path string, key Key) error {
	backup, err := Open(ctx, path, key)
	if err != nil {
		return err
	}
	return errors.Join(backup.Check(ctx), backup.Close())
}
