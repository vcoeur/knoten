package store

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
)

// ErrServed means that another program is the server of this database.
var ErrServed = errors.New("another server already uses this database")

// ReserveServing makes this program the only server of the database until the result is closed or the program ends. Programs
// that are not servers do not notice. It leaves an empty file, <name>.serving, beside the database.
func (s *Store) ReserveServing() (io.Closer, error) {
	real, err := filepath.EvalSymlinks(s.path) // Two names of one database must not give two servers.
	if err != nil {
		return nil, err
	}
	reservation, err := lockWholeFile(real + ".serving")
	if err != nil {
		return nil, fmt.Errorf("become the server of %s: %w", s.path, err)
	}
	return reservation, nil
}
