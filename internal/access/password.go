package access

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/text/unicode/norm"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// ErrBadPassword means that a new password breaks the rules for passwords.
var ErrBadPassword = errors.New("not a usable password")

const (
	// MinPasswordLength is in characters.
	MinPasswordLength = 12
	// MaxPasswordSize is in bytes.
	MaxPasswordSize = 1000
)

// Cost is how much work it takes to try one password.
type Cost struct {
	Passes  uint32
	Memory  uint32 // In KiB.
	Threads uint8
}

// RecommendedCost is the second choice of RFC 9106, for computers without much memory: 64 MiB.
var RecommendedCost = Cost{Passes: 3, Memory: 64 << 10, Threads: 4}

// SetPassword replaces the password of the owner and ends every session and login link.
func (a *Access) SetPassword(ctx context.Context, viewer notes.Viewer, password string) error {
	if err := viewer.RequireOwner(); err != nil {
		return err
	}
	if !utf8.ValidString(password) {
		return fmt.Errorf("%w: it is not valid UTF-8", ErrBadPassword)
	}
	if utf8.RuneCountInString(password) < MinPasswordLength {
		return fmt.Errorf("%w: it needs at least %d characters", ErrBadPassword, MinPasswordLength)
	}
	if len(password) > MaxPasswordSize {
		return fmt.Errorf("%w: it can have at most %d bytes", ErrBadPassword, MaxPasswordSize)
	}
	hash := hashPassword(password, a.cost)
	return a.store.Write(ctx, func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(ctx, `INSERT INTO access_password (only_row, hash, set_at) VALUES (1, ?1, ?2)
			ON CONFLICT (only_row) DO UPDATE SET hash = ?1, set_at = ?2`, hash, a.milliseconds())
		if err != nil {
			return err
		}
		return endEveryLogin(ctx, transaction)
	})
}

// RemovePassword makes it impossible to log in with a password, and ends every session and login link. It tells whether there was one.
func (a *Access) RemovePassword(ctx context.Context, viewer notes.Viewer) (wasSet bool, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return false, err
	}
	err = a.store.Write(ctx, func(transaction *sql.Tx) error {
		removed, err := countChanged(transaction.ExecContext(ctx, `DELETE FROM access_password`))
		if err != nil {
			return err
		}
		wasSet = removed > 0
		return endEveryLogin(ctx, transaction)
	})
	return wasSet, err
}

// endEveryLogin also covers links that were not used yet: whoever has one could still start a session.
func endEveryLogin(ctx context.Context, transaction *sql.Tx) error {
	return errors.Join(endEverySession(ctx, transaction), removeLinks(ctx, transaction))
}

// HasPassword tells whether there is a password.
func (a *Access) HasPassword(ctx context.Context) (bool, error) {
	hash, err := a.passwordHash(ctx)
	return hash != "", err
}

func (a *Access) passwordHash(ctx context.Context) (hash string, err error) {
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		err := transaction.QueryRowContext(ctx, `SELECT hash FROM access_password`).Scan(&hash)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return hash, err
}

// LogIn starts a session if the password is right. It uses as much memory as the cost of the password says, so the caller must
// limit how many run at once.
func (a *Access) LogIn(ctx context.Context, password string) (Session, string, error) {
	hash, err := a.passwordHash(ctx)
	if err != nil {
		return Session{}, "", err
	}
	if len(password) > MaxPasswordSize {
		return Session{}, "", ErrDenied
	}
	if hash == "" {
		hashPassword(password, a.cost) // Takes as long as a check, so that the time does not tell that no password is set.
		return Session{}, "", ErrDenied
	}
	isRight, err := matchesPassword(password, hash)
	if err != nil {
		return Session{}, "", err
	}
	if !isRight {
		return Session{}, "", ErrDenied
	}
	return a.startSession(ctx, loginByPassword, func(transaction *sql.Tx) error {
		// The password may have been changed meanwhile, and that must end this session too.
		var isCurrent bool
		err := transaction.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM access_password WHERE hash = ?)`, hash).Scan(&isCurrent)
		if err == nil && !isCurrent {
			return ErrDenied
		}
		return err
	})
}

// The usual text form of Argon2id. It names the cost, so that the recommended one can change.
const passwordFormat = "$argon2id$v=19$m=%d,t=%d,p=%d$%s"

func hashPassword(password string, cost Cost) string {
	const saltSize, hashSize = 16, 32
	salt := make([]byte, saltSize)
	rand.Read(salt)
	encode := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf(passwordFormat, cost.Memory, cost.Passes, cost.Threads, encode(salt)+"$"+encode(deriveKey(password, salt, cost, hashSize)))
}

// deriveKey first composes the characters, because keyboards of different systems write the same accent in different ways.
func deriveKey(password string, salt []byte, cost Cost, size uint32) []byte {
	return argon2.IDKey([]byte(norm.NFC.String(password)), salt, cost.Passes, cost.Memory, cost.Threads, size)
}

func matchesPassword(password, stored string) (bool, error) {
	var cost Cost
	var saltAndHash string
	const saltLength, mostMemory = 22, 1 << 20 // The memory is a limit for damaged data.
	_, err := fmt.Sscanf(stored, passwordFormat, &cost.Memory, &cost.Passes, &cost.Threads, &saltAndHash)
	if err != nil || len(saltAndHash) <= saltLength+1 || cost.Memory > mostMemory || cost.Passes == 0 || cost.Threads == 0 {
		return false, fmt.Errorf("%w: the stored password cannot be read. `knoten password set` replaces it", store.ErrDamaged)
	}
	salt, saltErr := base64.RawStdEncoding.DecodeString(saltAndHash[:saltLength])
	hash, hashErr := base64.RawStdEncoding.DecodeString(saltAndHash[saltLength+1:])
	if err := errors.Join(saltErr, hashErr); err != nil {
		return false, fmt.Errorf("%w: the stored password cannot be read: %w", store.ErrDamaged, err)
	}
	return subtle.ConstantTimeCompare(deriveKey(password, salt, cost, uint32(len(hash))), hash) == 1, nil
}
