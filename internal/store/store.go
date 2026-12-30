// Package store owns the knoten database file. It is the only code that may create, open or copy it.
//
// The database is one SQLite file, optionally encrypted. While it is open, SQLite keeps recent changes in
// a second file, the write-ahead log (WAL). After a crash the WAL may hold the only copy of confirmed notes,
// so this package checks the key without touching the WAL before it opens anything for writing.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// Errors returned by Open, besides ErrDamaged. They leave every file as it was, with one exception: if the newer version
// number is still in the WAL, finding it moves the content of the WAL into the database. Nothing is lost.
var (
	// ErrMissing means that there is no file at the given path.
	ErrMissing = errors.New("the database does not exist")
	// ErrKeyNeeded means that no key was given and the file is not a readable database.
	ErrKeyNeeded = errors.New("the file is encrypted, or is not a database: a key is needed")
	// ErrWrongKey means that the key does not decrypt the file.
	ErrWrongKey = errors.New("the key does not open the database: the key is wrong or the start of the file is damaged")
	// ErrNotEncrypted means that a key was given for a database that has none.
	ErrNotEncrypted = errors.New("the database is not encrypted, but a key was given")
	// ErrNotKnoten means that the file is something other than a knoten database.
	ErrNotKnoten = errors.New("the file is not a knoten database")
	// ErrLocked means that another program was changing the database for longer than this one waits.
	ErrLocked = errors.New("another program is changing the database: try again in a moment")
	// ErrNewerVersion means that a later version of knoten changed the database.
	ErrNewerVersion = errors.New("the database was written by a newer version of knoten")
)

// Store is an open knoten database. It is safe for concurrent use.
type Store struct {
	database *sql.DB
	path     string
	key      Key
	// writing holds one value while this program writes. SQLite lets one connection write at a time, and the others would each
	// keep a connection busy while they wait.
	writing chan struct{}
}

// Create makes a new database and opens it. The zero Key creates it unencrypted.
// It returns ErrDestinationExists rather than replace a file, and ErrRestoreInterrupted rather than hide notes
// that an interrupted Restore left under another name.
func Create(ctx context.Context, path string, key Key) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	if err := checkInterruptedRestore(path); err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	if err := checkDestinationFree(path); err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	draft, err := newDraft(path)
	if err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	defer draft.discard()
	if err := createEmptyDatabase(draft.path, key); err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	store, err := Open(ctx, draft.path, key)
	if err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	if err := store.Close(); err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	if err := draft.publish(); err != nil {
		return nil, fmt.Errorf("create the database: %w", err)
	}
	return Open(ctx, path, key)
}

// Open opens an existing database and brings its schema up to date.
// The zero Key opens an unencrypted database.
func Open(ctx context.Context, path string, key Key) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("open the database: %w", err)
	}
	if err := checkInterruptedRestore(path); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := checkBeforeOpening(path, key); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	database, err := openDatabase(path, key)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := migrate(ctx, database, migrations); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, errors.Join(err, database.Close()))
	}
	return &Store{database, path, key, make(chan struct{}, 1)}, nil
}

// Close closes the database. Every Read and Write must have returned.
func (s *Store) Close() error {
	return s.database.Close()
}

// Read calls use with a consistent view of the database, in which nothing can be changed.
func (s *Store) Read(ctx context.Context, use func(*sql.Tx) error) error {
	return inTransaction(ctx, s.database, &sql.TxOptions{ReadOnly: true}, use)
}

// Write calls change in a transaction, saved only if change returns nil.
// The write lock is taken before change runs, so what it reads cannot be outdated when it writes.
// Write returns ErrNewerVersion if a newer program has changed the schema since this one opened the database.
func (s *Store) Write(ctx context.Context, change func(*sql.Tx) error) error {
	select {
	case s.writing <- struct{}{}:
		defer func() { <-s.writing }()
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(ownWritesTimeout):
		return ErrLocked
	}
	return inTransaction(ctx, s.database, nil, func(transaction *sql.Tx) error {
		version, err := schemaVersion(ctx, transaction)
		if err != nil {
			return err
		}
		if err := checkVersion(version, len(migrations)); err != nil {
			return err
		}
		return change(transaction)
	})
}

// transactionSource is a pool of connections or one connection.
type transactionSource interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func inTransaction(ctx context.Context, database transactionSource, options *sql.TxOptions, use func(*sql.Tx) error) error {
	err := runTransaction(ctx, database, options, use)
	if errors.Is(err, sqlite3.IOERR_DATA) || errors.Is(err, sqlite3.CORRUPT) || errors.Is(err, sqlite3.NOTADB) {
		return fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	return err
}

func runTransaction(ctx context.Context, database transactionSource, options *sql.TxOptions, use func(*sql.Tx) error) error {
	transaction, err := database.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("start a transaction: %w", err)
	}
	defer transaction.Rollback() // Does nothing after a commit.
	if err := use(transaction); err != nil {
		return err
	}
	if err := transaction.Commit(); err != nil {
		return fmt.Errorf("save the transaction: %w", err)
	}
	return nil
}

// CheckKey tells whether a key opens a database, with the errors of Open. It changes no file.
func CheckKey(path string, key Key) error { return checkBeforeOpening(path, key) }

// checkBeforeOpening proves, without changing any file, that this program can use the database with this key.
func checkBeforeOpening(path string, key Key) error {
	encrypted, err := IsEncrypted(path)
	if err != nil {
		return err
	}
	if encrypted && key.IsZero() {
		return ErrKeyNeeded
	}
	if !encrypted && !key.IsZero() {
		return ErrNotEncrypted
	}
	var identity fileIdentity
	err = retry(func() (err error) {
		identity, err = inspect(path, key)
		return err
	})
	if errors.Is(err, sqlite3.NOTADB) {
		if !encrypted {
			return ErrNotKnoten
		}
		return adviseIfLogRemains(path, ErrWrongKey)
	}
	if errors.Is(err, ErrDamaged) {
		return adviseIfLogRemains(path, err)
	}
	if err != nil {
		return fmt.Errorf("check the database: %w", err)
	}
	if identity.applicationID != applicationID {
		return ErrNotKnoten
	}
	return checkVersion(identity.schemaVersion, len(migrations))
}

// adviseIfLogRemains adds what to do if there is a WAL. A power cut while SQLite moves it into the file can leave the first page
// half written, and the WAL then still has that page and the newest notes.
func adviseIfLogRemains(path string, err error) error {
	if log, statErr := os.Stat(path + "-wal"); statErr != nil || log.Size() == 0 {
		return err
	}
	subject := "The"
	if errors.Is(err, ErrWrongKey) {
		subject = "If the key is right, the"
	}
	return fmt.Errorf("%w. %s first page is damaged, but the notes may be complete: keep this file and its -wal file, and "+
		"restore a backup or ask for help", err, subject)
}

// IsEncrypted tells whether a database needs a key. It only reads the start of the file, so any file without the header of
// a plain SQLite database counts as encrypted. It returns ErrMissing if there is no file.
func IsEncrypted(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, ErrMissing
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() < pageSize {
		return false, ErrNotKnoten
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	header := make([]byte, len(plainHeader))
	if _, err := io.ReadFull(file, header); err != nil {
		return false, err
	}
	return string(header) != plainHeader, nil
}
