package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// KeyVariable is the environment variable that may hold the encryption key.
const KeyVariable = "KNOTEN_KEY"

const keySize = 32

var (
	// ErrMalformedKey means that some text is not a key. The text itself is never repeated.
	ErrMalformedKey = errors.New("malformed encryption key: expected 64 hexadecimal digits")
	// ErrKeyFileExposed means that other users of the computer can read the key file.
	ErrKeyFileExposed = errors.New("the key file must be readable by its owner only (chmod 600)")
	// ErrKeyFileUnusable means that the key file is not an ordinary file. Opening a pipe could wait without end.
	ErrKeyFileUnusable = errors.New("the key file must be an ordinary file. A program can give the key in " + KeyVariable)
)

// Key encrypts a database. The zero Key means that the database is not encrypted.
// Printing or logging a Key never shows its value.
type Key struct {
	secret *[keySize]byte
}

// GenerateKey returns a new random key.
func GenerateKey() Key {
	secret := new([keySize]byte)
	rand.Read(secret[:]) // Never returns an error: the program stops if the system has no randomness.
	return Key{secret}
}

// ParseKey reads a key written as 64 hexadecimal digits. Surrounding spaces are ignored.
func ParseKey(text string) (Key, error) {
	return parseKey([]byte(text))
}

func parseKey(text []byte) (Key, error) {
	digits := bytes.TrimSpace(text)
	secret := new([keySize]byte)
	if len(digits) != hex.EncodedLen(keySize) {
		return Key{}, ErrMalformedKey
	}
	if _, err := hex.Decode(secret[:], digits); err != nil {
		return Key{}, ErrMalformedKey // The original error quotes a digit of the key.
	}
	return Key{secret}, nil
}

// KeyFromEnvironment reads the key from KNOTEN_KEY. It returns the zero Key if the variable is unset or empty.
func KeyFromEnvironment() (Key, error) {
	text := os.Getenv(KeyVariable)
	if text == "" {
		return Key{}, nil
	}
	key, err := ParseKey(text)
	if err != nil {
		return Key{}, fmt.Errorf("%s: %w", KeyVariable, err)
	}
	return key, nil
}

// ReadKeyFile reads the key from a file. On Unix it refuses a file that other users can access.
func ReadKeyFile(path string) (Key, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Key{}, fmt.Errorf("read the key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Key{}, fmt.Errorf("%s: %w", path, ErrKeyFileUnusable)
	}
	file, err := os.Open(path)
	if err != nil {
		return Key{}, fmt.Errorf("read the key file: %w", err)
	}
	defer file.Close()
	if info, err = file.Stat(); err != nil {
		return Key{}, fmt.Errorf("read the key file: %w", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return Key{}, fmt.Errorf("%s: %w", path, ErrKeyFileExposed)
	}
	const longestKeyFile = 1024
	text, err := io.ReadAll(io.LimitReader(file, longestKeyFile))
	if err != nil {
		return Key{}, fmt.Errorf("read the key file: %w", err)
	}
	key, err := parseKey(text)
	if err != nil {
		return Key{}, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// WriteKeyFile saves the key in a new file that only its owner can read. It never replaces a file.
func WriteKeyFile(path string, key Key) error {
	if key.IsZero() {
		return errors.New("there is no key to write")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write the key file: %w", err)
	}
	_, writeErr := file.WriteString(key.hex() + "\n")
	if err := errors.Join(writeErr, file.Sync(), file.Close(), syncFolder(filepath.Dir(path))); err != nil {
		return fmt.Errorf("write the key file: %w", errors.Join(err, os.Remove(path)))
	}
	return nil
}

// IsZero tells whether there is no key.
func (k Key) IsZero() bool { return k.secret == nil }

// Format hides the key from every fmt verb, and so from logs.
func (k Key) Format(state fmt.State, _ rune) {
	if k.IsZero() {
		io.WriteString(state, "[no key]")
		return
	}
	io.WriteString(state, "[hidden key]")
}

func (k Key) hex() string { return hex.EncodeToString(k.secret[:]) }
