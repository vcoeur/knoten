package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestOneServerPerDatabase(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "notes.db")
	first := createStore(t, path, Key{})
	second, err := Open(t.Context(), path, Key{})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	reservation, err := first.ReserveServing()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.ReserveServing(); !errors.Is(err, ErrServed) {
		t.Errorf("a second server: got %v", err)
	}
	other := filepath.Join(folder, "other name.db")
	if err := os.Symlink(path, other); err == nil { // Windows may not allow it.
		linked, err := Open(t.Context(), other, Key{})
		if err != nil {
			t.Fatal(err)
		}
		defer linked.Close()
		if _, err := linked.ReserveServing(); !errors.Is(err, ErrServed) {
			t.Errorf("a second server through a link: got %v", err)
		}
	}
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	reservation, err = second.ReserveServing()
	if err != nil {
		t.Fatalf("after the first server ended: %v", err)
	}
	reservation.Close()
}

// Many writers at once must neither fail nor use up the connections.
func TestManyWritersTakeTurns(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), Key{})
	execute(t, opened, `CREATE TABLE counted (number INTEGER)`)
	execute(t, opened, `INSERT INTO counted VALUES (0)`)
	const writers = 4 * mostConnections
	var group sync.WaitGroup
	for range writers {
		group.Go(func() {
			err := opened.Write(t.Context(), func(transaction *sql.Tx) error {
				_, err := transaction.ExecContext(t.Context(), `UPDATE counted SET number = number + 1`)
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	var number int
	err := opened.Read(t.Context(), func(transaction *sql.Tx) error {
		return transaction.QueryRowContext(t.Context(), `SELECT number FROM counted`).Scan(&number)
	})
	if err != nil || number != writers {
		t.Errorf("got %d, %v, want %d", number, err, writers)
	}
}
