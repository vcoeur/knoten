// Package access decides who may use the server: the password and the sessions of the owner, one-time login links, the
// tokens of agents, and the devices of the owner with their pairing codes. It knows nothing about HTTP, and it is the only code that reads or changes the tables access_*.
//
// Every secret is random or a password, is shown once, and is only stored as a hash.
package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"regexp"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// ErrDenied means that a password, a session, a link, a token or a pairing code is not accepted. It never says why: whoever tries does not
// need to know.
var ErrDenied = errors.New("not accepted")

// Access looks after everything that lets someone in. It is safe for concurrent use.
type Access struct {
	store *store.Store
	cost  Cost
	now   func() time.Time
}

// New returns the access rules of an open database. New passwords get this cost: use RecommendedCost, except in tests.
func New(database *store.Store, cost Cost) *Access {
	return &Access{store: database, cost: cost, now: time.Now}
}

func (a *Access) milliseconds() int64 { return a.now().UnixMilli() }

// newSecret returns 260 random bits as letters and digits, which nobody can guess.
func newSecret() string { return rand.Text() + rand.Text() }

// hashSecret needs no salt and no cost: unlike a password, a random secret cannot be found by trying.
func hashSecret(secret string) []byte {
	hash := sha256.Sum256([]byte(secret))
	return hash[:]
}

const tokenPrefix = "knoten_"

var secretPattern = regexp.MustCompile(`(?:` + tokenPrefix + `|` + devicePrefix + `|` + pairingPrefix + `)[A-Z2-7]{52}`)

// ContainsSecret tells whether a text has something in it that looks like a token of an agent or a device, or like a pairing code.
func ContainsSecret(text string) bool { return secretPattern.MatchString(text) }

func timeFrom(milliseconds int64) time.Time { return time.UnixMilli(milliseconds).UTC() }

// timeOrZero reads a date that can be missing.
func timeOrZero(milliseconds sql.NullInt64) time.Time {
	if !milliseconds.Valid {
		return time.Time{}
	}
	return timeFrom(milliseconds.Int64)
}

func readAll[T any](ctx context.Context, transaction *sql.Tx, scan func(func(...any) error) (T, error), query string, arguments ...any) ([]T, error) {
	rows, err := transaction.QueryContext(ctx, query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := []T{}
	for rows.Next() {
		one, err := scan(rows.Scan)
		if err != nil {
			return nil, err
		}
		found = append(found, one)
	}
	return found, rows.Err()
}

func countChanged(result sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
