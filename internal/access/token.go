package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

var (
	// ErrBadToken means that a token cannot be made with this name, access or end date.
	ErrBadToken = errors.New("not a usable token")
	// ErrNameTaken means that a token has or had this name.
	ErrNameTaken = errors.New("a token has or had this name already. The history of the notes uses it, so choose another one")
)

const kindAgent = "agent"

// Token lets an agent in. It never makes anyone the owner.
type Token struct {
	// Name is the name of the agent in the history of the notes.
	Name    string
	Access  notes.Access
	Created time.Time
	// Expires, Revoked and LastUsed are the zero time if that does not apply. LastUsed is only kept to the hour.
	Expires  time.Time
	Revoked  time.Time
	LastUsed time.Time
}

// Viewer returns the agent that the token stands for.
func (t Token) Viewer() notes.Viewer { return notes.Agent(t.Name, t.Access) }

// CreateToken makes a token and returns its secret, which cannot be shown again. The zero time means that it has no end.
func (a *Access) CreateToken(ctx context.Context, viewer notes.Viewer, name string, level notes.Access, expires time.Time) (Token, string, error) {
	if err := viewer.RequireOwner(); err != nil {
		return Token{}, "", err
	}
	if !notes.IsAgentName(name) {
		return Token{}, "", fmt.Errorf("%w: %q cannot be the name of an agent", ErrBadToken, notes.Shorten(name))
	}
	if level.String() == "" {
		return Token{}, "", fmt.Errorf("%w: its access must be read, append or write", ErrBadToken)
	}
	created := Token{Name: name, Access: level, Created: timeFrom(a.milliseconds())}
	var end sql.NullInt64
	if !expires.IsZero() {
		if !expires.After(created.Created) {
			return Token{}, "", fmt.Errorf("%w: its end is not in the future", ErrBadToken)
		}
		end = sql.NullInt64{Int64: expires.UnixMilli(), Valid: true}
		created.Expires = timeFrom(end.Int64)
	}
	secret := tokenPrefix + newSecret()
	err := a.store.Write(ctx, func(transaction *sql.Tx) error {
		added, err := countChanged(transaction.ExecContext(ctx, `INSERT INTO access_tokens (name, secret_hash, kind, access, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (name) DO NOTHING`,
			name, hashSecret(secret), kindAgent, level.String(), created.Created.UnixMilli(), end))
		if err == nil && added == 0 {
			return fmt.Errorf("%q: %w", notes.Shorten(name), ErrNameTaken)
		}
		return err
	})
	if err != nil {
		return Token{}, "", err
	}
	return created, secret, nil
}

const tokenColumns = `name, access, created_at, expires_at, revoked_at, last_used_at`

func scanToken(scan func(...any) error) (found Token, err error) {
	var level string
	var created int64
	var expires, revoked, lastUsed sql.NullInt64
	err = scan(&found.Name, &level, &created, &expires, &revoked, &lastUsed)
	found.Access, _ = notes.AccessNamed(level) // An unknown one gives a viewer that is refused everywhere.
	found.Created, found.Expires, found.Revoked, found.LastUsed = timeFrom(created), timeOrZero(expires), timeOrZero(revoked), timeOrZero(lastUsed)
	return found, err
}

// Tokens returns every token of an agent, revoked ones too, by name.
func (a *Access) Tokens(ctx context.Context, viewer notes.Viewer) (found []Token, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return nil, err
	}
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		found, err = readAll(ctx, transaction, scanToken, `SELECT `+tokenColumns+` FROM access_tokens WHERE kind = ? ORDER BY name`, kindAgent)
		return err
	})
	return found, err
}

// RevokeToken makes a token useless for good. Revoking it again changes nothing.
func (a *Access) RevokeToken(ctx context.Context, viewer notes.Viewer, name string) (revoked Token, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return Token{}, err
	}
	err = a.store.Write(ctx, func(transaction *sql.Tx) error {
		revoked, err = scanToken(transaction.QueryRowContext(ctx, `UPDATE access_tokens SET revoked_at = coalesce(revoked_at, ?)
			WHERE name = ? AND kind = ? RETURNING `+tokenColumns, a.milliseconds(), name, kindAgent).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("a token named %q: %w", notes.Shorten(name), notes.ErrNotFound)
		}
		return err
	})
	return revoked, err
}

// FindToken returns the token with this secret, or ErrDenied if there is none, or if it is revoked or has expired.
func (a *Access) FindToken(ctx context.Context, secret string) (found Token, err error) {
	if !strings.HasPrefix(secret, tokenPrefix) {
		return Token{}, ErrDenied
	}
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		found, err = scanToken(transaction.QueryRowContext(ctx, `SELECT `+tokenColumns+` FROM access_tokens
			WHERE secret_hash = ? AND kind = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`,
			hashSecret(secret), kindAgent, a.milliseconds()).Scan)
		return deniedIfMissing(err)
	})
	return found, err
}

// NeedsUseRecorded tells whether RecordUse or RecordDeviceUse would change something, so that most requests write nothing.
func (a *Access) NeedsUseRecorded(lastUsed time.Time) bool { return lastUsed.Before(a.thisHour()) }

// RecordUse keeps the hour in which the token with this name was used.
func (a *Access) RecordUse(ctx context.Context, name string) error {
	return a.store.Write(ctx, func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(ctx, `UPDATE access_tokens SET last_used_at = ?1 WHERE name = ?2 AND coalesce(last_used_at, 0) < ?1`,
			a.thisHour().UnixMilli(), name)
		return err
	})
}

func (a *Access) thisHour() time.Time { return a.now().UTC().Truncate(time.Hour) }
