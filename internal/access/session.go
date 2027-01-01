package access

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

const (
	// SessionLifetime is how long a login lasts. It is not prolonged.
	SessionLifetime = 7 * 24 * time.Hour
	// LinkLifetime is how long a login link can be used.
	LinkLifetime = 10 * time.Minute

	loginByPassword = "password"
	loginByLink     = "link"
)

// Session is a login of the owner in one browser.
type Session struct {
	ID string // For lists. It is not the secret.
	// Login is how it started: "password" or "link".
	Login   string
	Created time.Time
	Expires time.Time
}

// startSession saves a session if allow agrees, in the same transaction, and returns its secret.
func (a *Access) startSession(ctx context.Context, login string, allow func(*sql.Tx) error) (Session, string, error) {
	created := timeFrom(a.milliseconds())
	started := Session{ID: rand.Text(), Login: login, Created: created, Expires: created.Add(SessionLifetime)}
	secret := newSecret()
	err := a.store.Write(ctx, func(transaction *sql.Tx) error {
		if err := allow(transaction); err != nil {
			return err
		}
		if _, err := transaction.ExecContext(ctx, `DELETE FROM access_sessions WHERE expires_at <= ?`, created.UnixMilli()); err != nil {
			return err
		}
		_, err := transaction.ExecContext(ctx, `INSERT INTO access_sessions (id, secret_hash, login, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
			started.ID, hashSecret(secret), login, created.UnixMilli(), started.Expires.UnixMilli())
		return err
	})
	if err != nil {
		return Session{}, "", err
	}
	return started, secret, nil
}

const sessionColumns = `id, login, created_at, expires_at`

func scanSession(scan func(...any) error) (found Session, err error) {
	var created, expires int64
	err = scan(&found.ID, &found.Login, &created, &expires)
	found.Created, found.Expires = timeFrom(created), timeFrom(expires)
	return found, err
}

// FindSession returns the session with this secret, or ErrDenied if there is none or it has ended.
func (a *Access) FindSession(ctx context.Context, secret string) (found Session, err error) {
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		found, err = scanSession(transaction.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM access_sessions
			WHERE secret_hash = ? AND expires_at > ?`, hashSecret(secret), a.milliseconds()).Scan)
		return deniedIfMissing(err)
	})
	return found, err
}

func deniedIfMissing(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	return err
}

// Sessions returns the sessions that have not ended, the latest first.
func (a *Access) Sessions(ctx context.Context, viewer notes.Viewer) (found []Session, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return nil, err
	}
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		found, err = readAll(ctx, transaction, scanSession, `SELECT `+sessionColumns+` FROM access_sessions
			WHERE expires_at > ? ORDER BY created_at DESC, id`, a.milliseconds())
		return err
	})
	return found, err
}

// EndSession ends one session, named by its id.
func (a *Access) EndSession(ctx context.Context, viewer notes.Viewer, id string) error {
	if err := viewer.RequireOwner(); err != nil {
		return err
	}
	return a.store.Write(ctx, func(transaction *sql.Tx) error {
		ended, err := countChanged(transaction.ExecContext(ctx, `DELETE FROM access_sessions WHERE id = ?`, id))
		if err == nil && ended == 0 {
			return fmt.Errorf("session %s: %w", notes.Shorten(id), notes.ErrNotFound)
		}
		return err
	})
}

// EndSessions ends every session, login link and pairing code.
func (a *Access) EndSessions(ctx context.Context, viewer notes.Viewer) error {
	if err := viewer.RequireOwner(); err != nil {
		return err
	}
	return a.store.Write(ctx, func(transaction *sql.Tx) error { return endEveryLogin(ctx, transaction) })
}

// endEveryLogin also covers what was not used yet: whoever has a link or a code could still get in.
func endEveryLogin(ctx context.Context, transaction *sql.Tx) error {
	_, err := transaction.ExecContext(ctx, `DELETE FROM access_sessions`)
	return errors.Join(err, removeUnused(ctx, transaction))
}

// ReplaceLink makes a code that lets the owner log in once, and makes every earlier code useless, also for pairing.
func (a *Access) ReplaceLink(ctx context.Context, viewer notes.Viewer) (code string, expires time.Time, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return "", time.Time{}, err
	}
	code, expires = newSecret(), timeFrom(a.milliseconds()).Add(LinkLifetime)
	err = a.store.Write(ctx, func(transaction *sql.Tx) error {
		if err := removeUnused(ctx, transaction); err != nil {
			return err
		}
		_, err := transaction.ExecContext(ctx, `INSERT INTO access_login_links (secret_hash, expires_at) VALUES (?, ?)`,
			hashSecret(code), expires.UnixMilli())
		return err
	})
	return code, expires, err
}

// HasLink tells whether a login link waits that can still be used.
func (a *Access) HasLink(ctx context.Context, viewer notes.Viewer) (isThere bool, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return false, err
	}
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		return transaction.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM access_login_links WHERE expires_at > ?)`, a.milliseconds()).Scan(&isThere)
	})
	return isThere, err
}

// RemoveLinks makes every login link and pairing code useless.
func (a *Access) RemoveLinks(ctx context.Context, viewer notes.Viewer) error {
	if err := viewer.RequireOwner(); err != nil {
		return err
	}
	return a.store.Write(ctx, func(transaction *sql.Tx) error { return removeUnused(ctx, transaction) })
}

// removeUnused removes login links and pairing codes.
func removeUnused(ctx context.Context, transaction *sql.Tx) error {
	_, err := transaction.ExecContext(ctx, `DELETE FROM access_login_links`)
	return errors.Join(err, removePairingCodes(ctx, transaction))
}

// UseLink starts a session with a code from ReplaceLink. It works once, even if two requests bring the code together.
func (a *Access) UseLink(ctx context.Context, code string) (Session, string, error) {
	return a.startSession(ctx, loginByLink, func(transaction *sql.Tx) error {
		used, err := countChanged(transaction.ExecContext(ctx, `DELETE FROM access_login_links WHERE secret_hash = ? AND expires_at > ?`,
			hashSecret(code), a.milliseconds()))
		if err == nil && used == 0 {
			return ErrDenied
		}
		return err
	})
}
