package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// requireEnd fails if a call does not return.
func requireEnd(t *testing.T, name string, call func() error) error {
	t.Helper()
	ended := make(chan error, 1)
	go func() { ended <- call() }()
	select {
	case err := <-ended:
		return err
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: the call hangs", name)
		return nil
	}
}

func TestLibraryFailureReturnsAnErrorAndReleasesTheLocks(t *testing.T) {
	const memory = 32 << 20
	tooLarge := make([]byte, memory)
	run := func(statement string, arguments ...any) func(context.Context, *sql.Tx) error {
		return func(ctx context.Context, transaction *sql.Tx) error {
			_, err := transaction.ExecContext(ctx, statement, arguments...)
			return err
		}
	}
	query := func(statement string, arguments ...any) func(context.Context, *sql.Tx) error {
		return func(ctx context.Context, transaction *sql.Tx) error {
			var length int
			return transaction.QueryRowContext(ctx, statement, arguments...).Scan(&length)
		}
	}
	bothKinds(t, func(t *testing.T, key Key) {
		path := filepath.Join(t.TempDir(), "notes.db")
		other := createStore(t, path, key)
		limited := sqlite3.WithMaxMemory(t.Context(), memory)
		opened, err := Open(limited, path, key)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		opened.database.SetMaxOpenConns(1)

		for _, failure := range []struct {
			name       string
			isInCommit bool
			use        func(context.Context, *sql.Tx) error
		}{
			{"out of memory in a query", false, query(`SELECT length(randomblob(100000000))`)},
			{"out of memory in a statement", false, run(`SELECT randomblob(100000000)`)},
			{"argument of a query too large", false, query(`SELECT length(?)`, tooLarge)},
			{"argument of a statement too large", false, run(`SELECT ?`, tooLarge)},
			{"with a statement left open", false, func(ctx context.Context, transaction *sql.Tx) error {
				if _, err := transaction.PrepareContext(ctx, `SELECT 1`); err != nil {
					return err
				}
				if _, err := transaction.QueryContext(ctx, `SELECT 1 UNION SELECT 2`); err != nil {
					return err
				}
				return run(`SELECT randomblob(100000000)`)(ctx, transaction)
			}},
			{"error that the caller ignores", false, func(ctx context.Context, transaction *sql.Tx) error {
				run(`SELECT randomblob(100000000)`)(ctx, transaction)
				return nil
			}},
			{"panic inside SQLite", false, query(`SELECT fail()`)},
			{"out of memory while saving", true, run(`INSERT INTO search_owner (title) VALUES ('unsaved'); PRAGMA hard_heap_limit=1`)}, // Search is written by the commit.
			{"panic inside SQLite while saving", true, run(`SELECT fail_when_saved()`)},
		} {
			prepareToFail(t, opened)
			for kind, transact := range map[string]func(context.Context, func(*sql.Tx) error) error{"read": opened.Read, "write": opened.Write} {
				if kind == "read" && failure.isInCommit {
					continue
				}
				name := kind + ", " + failure.name
				err := requireEnd(t, name, func() error {
					return transact(limited, func(transaction *sql.Tx) error {
						if kind == "write" {
							if err := run(`INSERT INTO metadata VALUES ('unsaved', 'x')`)(limited, transaction); err != nil {
								return err
							}
						}
						return failure.use(limited, transaction)
					})
				})
				if !errors.Is(err, errLibraryFailed) {
					t.Errorf("%s: got %v", name, err)
				}
				if open := opened.database.Stats().OpenConnections; open != 0 {
					t.Errorf("%s: the connection is still open", name)
				}
				started := time.Now()
				execute(t, other, `INSERT OR REPLACE INTO metadata VALUES ('other', 'x')`)
				if waited := time.Since(started); waited > busyTimeout/2 {
					t.Errorf("%s: another program waited %v", name, waited)
				}
				prepareToFail(t, opened) // It opens a new connection.
			}
		}
		execute(t, opened, `INSERT INTO metadata VALUES ('saved', 'x')`)
		var names string
		err = other.Read(t.Context(), func(transaction *sql.Tx) error {
			return transaction.QueryRowContext(t.Context(), `SELECT group_concat(name ORDER BY name) FROM metadata`).Scan(&names)
		})
		if err != nil || names != "other,saved" {
			t.Errorf("the database holds %q, %v", names, err)
		}
		var found int
		err = other.Read(t.Context(), func(transaction *sql.Tx) error {
			return transaction.QueryRowContext(t.Context(), `SELECT count(*) FROM search_owner`).Scan(&found)
		})
		if err != nil || found != 0 {
			t.Errorf("%d unsaved search entries, %v", found, err)
		}
		if err := other.Check(t.Context()); err != nil {
			t.Error(err)
		}
	})
}

// prepareToFail adds SQL functions that panic to the only connection.
func prepareToFail(t *testing.T, opened *Store) {
	t.Helper()
	connection, err := opened.database.Conn(sqlite3.WithMaxMemory(t.Context(), 32<<20))
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	err = connection.Raw(func(driverConnection any) error {
		raw := driverConnection.(driver.Conn).Raw()
		return errors.Join(
			raw.CreateFunction("fail", 0, 0, func(sqlite3.Context, ...sqlite3.Value) { panic("inside a function") }),
			raw.CreateFunction("fail_when_saved", 0, 0, func(sqlite3.Context, ...sqlite3.Value) {
				raw.CommitHook(func() bool { panic("inside a commit") })
			}))
	})
	if err != nil {
		t.Fatal(err)
	}
}
