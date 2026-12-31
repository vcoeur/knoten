package access

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/vcoeur/knoten/internal/notes"
)

var (
	// ErrBadDeviceName means that a device cannot have this name.
	ErrBadDeviceName = errors.New("not a usable name of a device")
	// ErrDeviceNameTaken means that a device that was not removed has this name.
	ErrDeviceNameTaken = errors.New("another device has this name")
)

const (
	// PairingCodeLifetime is how long a pairing code can be used.
	PairingCodeLifetime = 10 * time.Minute

	devicePrefix = "knoten_device_"
	// longestDeviceName is in bytes. The name becomes a part of the titles of notes.
	longestDeviceName = 60
)

// Device is a computer of the owner with a database of its own, which may sync with this one.
type Device struct {
	// ID never changes and is never given again. Tell devices apart by it: a name can be used again after a removal.
	ID      string
	Name    string
	Created time.Time
	// Removed and LastUsed are the zero time if that does not apply. LastUsed is only kept to the hour.
	Removed  time.Time
	LastUsed time.Time
}

// ReplacePairingCode makes a code with which one device can be paired with the server at this address, and makes every earlier
// code useless. The code cannot be shown again.
func (a *Access) ReplacePairingCode(ctx context.Context, viewer notes.Viewer, address string) (code PairingCode, expires time.Time, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return PairingCode{}, time.Time{}, err
	}
	if address, err = serverAddress(address); err != nil {
		return PairingCode{}, time.Time{}, err
	}
	code, expires = PairingCode{address, pairingPrefix + newSecret()}, timeFrom(a.milliseconds()).Add(PairingCodeLifetime)
	err = a.store.Write(ctx, func(transaction *sql.Tx) error {
		if err := removePairingCodes(ctx, transaction); err != nil {
			return err
		}
		_, err := transaction.ExecContext(ctx, `INSERT INTO access_pairing_codes (secret_hash, expires_at) VALUES (?, ?)`,
			hashSecret(code.Secret), expires.UnixMilli())
		return err
	})
	if err != nil {
		return PairingCode{}, time.Time{}, err
	}
	return code, expires, nil
}

func removePairingCodes(ctx context.Context, transaction *sql.Tx) error {
	_, err := transaction.ExecContext(ctx, `DELETE FROM access_pairing_codes`)
	return err
}

// PairDevice makes a device for the secret of a pairing code, and returns its token, which cannot be shown again. The code works
// once, even if two requests bring it together. It still works after an error about the name.
func (a *Access) PairDevice(ctx context.Context, codeSecret, name string) (Device, string, error) {
	if err := checkDeviceName(name); err != nil {
		return Device{}, "", err
	}
	paired := Device{ID: rand.Text(), Name: name, Created: timeFrom(a.milliseconds())}
	secret := devicePrefix + newSecret()
	err := a.store.Write(ctx, func(transaction *sql.Tx) error {
		used, err := countChanged(transaction.ExecContext(ctx, `DELETE FROM access_pairing_codes WHERE secret_hash = ? AND expires_at > ?`,
			hashSecret(codeSecret), paired.Created.UnixMilli()))
		if err != nil {
			return err
		}
		if used == 0 {
			return ErrDenied
		}
		added, err := countChanged(transaction.ExecContext(ctx, `INSERT INTO access_devices (id, name, secret_hash, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (name) WHERE removed_at IS NULL DO NOTHING`, paired.ID, name, hashSecret(secret), paired.Created.UnixMilli()))
		if err == nil && added == 0 {
			return fmt.Errorf("%q: %w", notes.Shorten(name), ErrDeviceNameTaken)
		}
		return err
	})
	if err != nil {
		return Device{}, "", err
	}
	return paired, secret, nil
}

// checkDeviceName refuses what could break the line of a list or the title of a note, be shown in another order, or make two names
// look the same although they differ.
func checkDeviceName(name string) error {
	if name == "" || len(name) > longestDeviceName || !utf8.ValidString(name) || name != strings.TrimSpace(name) || strings.ContainsFunc(name, isUnseen) {
		return fmt.Errorf("%w: it must have 1 to %d bytes on one line, without spaces around it and without control characters or invisible ones", ErrBadDeviceName, longestDeviceName)
	}
	if !norm.NFC.IsNormalString(name) {
		return fmt.Errorf("%w: its accents must be written in the usual way, which is the Unicode form NFC", ErrBadDeviceName)
	}
	return nil
}

// ShortDeviceName makes the name of a computer, which can be longer, short enough for a device.
func ShortDeviceName(name string) string {
	name = norm.NFC.String(name)
	for len(name) > longestDeviceName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return strings.TrimSpace(name)
}

// blankSigns are empty although Unicode counts them as letters, marks or symbols: of Braille, music, Khitan and hieroglyphs, and the
// place of a missing object.
const blankSigns = "\u2800\U0001D159\U00016FE4\U00013441\U00013442\uFFFC"

func isUnseen(r rune) bool {
	return !unicode.IsPrint(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) || strings.ContainsRune(blankSigns, r)
}

const deviceColumns = `id, name, created_at, removed_at, last_used_at`

func scanDevice(scan func(...any) error) (found Device, err error) {
	var created int64
	var removed, lastUsed sql.NullInt64
	err = scan(&found.ID, &found.Name, &created, &removed, &lastUsed)
	found.Created, found.Removed, found.LastUsed = timeFrom(created), timeOrZero(removed), timeOrZero(lastUsed)
	return found, err
}

// Devices returns every device, removed ones too, by name.
func (a *Access) Devices(ctx context.Context, viewer notes.Viewer) (found []Device, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return nil, err
	}
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		found, err = readAll(ctx, transaction, scanDevice, `SELECT `+deviceColumns+` FROM access_devices ORDER BY name, created_at, id`)
		return err
	})
	return found, err
}

// RemoveDevice makes the token of a device useless for good. Removing it again changes nothing.
func (a *Access) RemoveDevice(ctx context.Context, viewer notes.Viewer, id string) (removed Device, err error) {
	if err := viewer.RequireOwner(); err != nil {
		return Device{}, err
	}
	err = a.store.Write(ctx, func(transaction *sql.Tx) error {
		removed, err = scanDevice(transaction.QueryRowContext(ctx, `UPDATE access_devices SET removed_at = coalesce(removed_at, ?)
			WHERE id = ? RETURNING `+deviceColumns, a.milliseconds(), id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("a device with the id %q: %w", notes.Shorten(id), notes.ErrNotFound)
		}
		return err
	})
	return removed, err
}

// IsDeviceToken tells whether a secret has the form of a token for FindDevice, and not of one for FindToken.
func IsDeviceToken(secret string) bool { return strings.HasPrefix(secret, devicePrefix) }

// FindDevice returns the device with this token, or ErrDenied if there is none or it was removed.
func (a *Access) FindDevice(ctx context.Context, secret string) (found Device, err error) {
	if !IsDeviceToken(secret) {
		return Device{}, ErrDenied
	}
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		found, err = scanDevice(transaction.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM access_devices
			WHERE secret_hash = ? AND removed_at IS NULL`, hashSecret(secret)).Scan)
		return deniedIfMissing(err)
	})
	return found, err
}

// RecordDeviceUse keeps the hour in which the device with this id was used.
func (a *Access) RecordDeviceUse(ctx context.Context, id string) error {
	return a.store.Write(ctx, func(transaction *sql.Tx) error {
		_, err := transaction.ExecContext(ctx, `UPDATE access_devices SET last_used_at = ?1 WHERE id = ?2 AND coalesce(last_used_at, 0) < ?1`,
			a.thisHour().UnixMilli(), id)
		return err
	})
}

// Identity returns what tells this database from every other one. It is no secret. A restored backup has the same.
func (a *Access) Identity(ctx context.Context) (identity string, err error) {
	err = a.store.Read(ctx, func(transaction *sql.Tx) error {
		return transaction.QueryRowContext(ctx, `SELECT identity FROM access_identity`).Scan(&identity)
	})
	return identity, err
}
