package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stoppedMove returns the files of a database whose WAL was being moved into the file when the power failed, with only the
// first sector of the first page written. It also returns the file as it was before.
func stoppedMove(t *testing.T, key Key) (halfWritten, before, log []byte) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "notes.db")
	closeStore(t, createStore(t, path, key))
	opened, err := Open(t.Context(), path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	execute(t, opened, `CREATE TABLE added (content TEXT)`) // Changes the first page.
	files := folderContent(t, filepath.Dir(path))
	closeStore(t, opened)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const sector = 512
	return append(bytes.Clone(after[:sector]), files[path][sector:]...), files[path], files[path+"-wal"]
}

// A database whose first page is damaged can still have its newest notes in the WAL, so a refusal must not change a byte.
func TestRefusalBesideALogChangesNothing(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		halfWritten, healthy, log := stoppedMove(t, key)
		damaged := bytes.Clone(healthy)
		for position := 100; position < pageSize; position += 100 {
			damaged[position] ^= 4
		}
		foreign := bytes.Repeat([]byte("just text. "), 1000)

		unreadable, withoutKey, withWrongKey, foreignWithKey := ErrWrongKey, ErrKeyNeeded, ErrWrongKey, ErrWrongKey
		if key.IsZero() {
			unreadable, withoutKey, withWrongKey, foreignWithKey = ErrDamaged, ErrDamaged, ErrNotEncrypted, ErrKeyNeeded
		}
		for _, attempt := range []struct {
			name      string
			file, log []byte
			key       Key
			want      error
		}{
			{"half-written page", halfWritten, log, key, unreadable},
			{"half-written page, damaged log", halfWritten, append([]byte("damage"), log[6:]...), key, unreadable},
			{"half-written page, empty log", halfWritten, nil, key, unreadable},
			{"half-written page, wrong key", halfWritten, log, GenerateKey(), withWrongKey},
			{"damaged page", damaged, log, key, unreadable},
			{"damaged page, no key", damaged, log, Key{}, withoutKey},
			{"healthy, wrong key", healthy, log, GenerateKey(), withWrongKey},
			{"not a database", foreign, log, key, foreignWithKey},
			{"not a database, wrong key", foreign, log, GenerateKey(), ErrWrongKey},
		} {
			path := filepath.Join(t.TempDir(), "notes.db")
			if err := errors.Join(os.WriteFile(path, attempt.file, 0o600), os.WriteFile(path+"-wal", attempt.log, 0o600)); err != nil {
				t.Fatal(err)
			}
			before := folderContent(t, filepath.Dir(path))
			opened, err := Open(t.Context(), path, attempt.key)
			if err == nil {
				opened.Close()
			}
			if !errors.Is(err, attempt.want) {
				t.Errorf("%s: got %v, want %v", attempt.name, err, attempt.want)
			}
			requireSameContent(t, before, folderContent(t, filepath.Dir(path)))
		}
	})
}

func TestDamagedFirstPageIsExplained(t *testing.T) {
	bothKinds(t, func(t *testing.T, key Key) {
		halfWritten, _, log := stoppedMove(t, key)
		path := filepath.Join(t.TempDir(), "notes.db")
		if err := os.WriteFile(path, halfWritten, 0o600); err != nil {
			t.Fatal(err)
		}
		const advice = "first page is damaged, but the notes may be complete: keep this file and its -wal file, and restore a backup or ask for help"
		err := CheckKey(path, key)
		if err == nil || !strings.Contains(err.Error(), "damaged") || strings.Contains(err.Error(), "I/O") || strings.Contains(err.Error(), advice) {
			t.Errorf("without a log: got %v", err)
		}
		if err := os.WriteFile(path+"-wal", log, 0o600); err != nil {
			t.Fatal(err)
		}
		want := "The " + advice
		if !key.IsZero() {
			want = "If the key is right, the " + advice
		}
		if err := CheckKey(path, key); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("with a log: got %v, want %q in it", err, want)
		}
	})
}
