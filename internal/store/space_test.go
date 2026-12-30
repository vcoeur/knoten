package store

import (
	"path/filepath"
	"testing"
)

func TestFreeSpace(t *testing.T) {
	opened := createStore(t, filepath.Join(t.TempDir(), "notes.db"), Key{})
	if free, err := opened.FreeSpace(); err != nil || free < 1<<10 || free > 1<<60 {
		t.Errorf("got %d bytes, %v", free, err)
	}
}
