package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/text/unicode/norm"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// Connection is the server that a database syncs with, and the device that it is there.
type Connection struct {
	// Address is the scheme and the name of the server, such as https://notes.example.org.
	Address string
	// ServerID tells the database of the server from every other one, also after it was restored from a backup.
	ServerID string
	// DeviceID and Name are those of this device on the server.
	DeviceID string
	Name     string
	token    secret
}

// Format keeps a connection that is printed as a whole out of a log: neither its token, nor its name or its address. A command
// prints the fields that it wants to show.
func (Connection) Format(state fmt.State, _ rune) {
	io.WriteString(state, "[a connection to a server]")
}

// secret is the token of a device. Printing or logging it never shows its value.
type secret string

// Format hides the token from every fmt verb.
func (secret) Format(state fmt.State, _ rune) { io.WriteString(state, "[hidden token]") }

// record is the connection as its file holds it.
type record struct {
	Address  string `json:"address"`
	ServerID string `json:"server_id"`
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	Token    string `json:"token"`
}

// longestRecord is far more than a connection needs.
const longestRecord = 64 << 10

// ConnectionPath is where the connection of the database is kept: a file beside it, <name>.connection, which holds the token and
// which only its owner may read.
func (d *Device) ConnectionPath() string { return d.database + ".connection" }

// isSafeAddress tells whether secrets may go to an address: only with HTTPS, except on this computer.
func isSafeAddress(address string) bool {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	return parsed.Scheme == "https" || parsed.Scheme == "http" && access.IsLoopbackName(parsed.Hostname())
}

// Connection returns the server that the database is connected to, or ErrNotConnected.
func (d *Device) Connection() (Connection, error) {
	path := d.ConnectionPath()
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Connection{}, ErrNotConnected
	}
	if err != nil {
		return Connection{}, fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Connection{}, fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	if !info.Mode().IsRegular() {
		return Connection{}, fmt.Errorf("%w: %s is not an ordinary file", ErrBadConnection, path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return Connection{}, fmt.Errorf("%w: %s holds a token and must be readable by its owner only (chmod 600)", ErrBadConnection, path)
	}
	text, err := io.ReadAll(io.LimitReader(file, longestRecord))
	if err != nil {
		return Connection{}, fmt.Errorf("%w: %w", ErrBadConnection, err)
	}
	var kept record
	isWhole := json.Unmarshal(text, &kept) == nil && kept.ServerID != "" && kept.DeviceID != "" && kept.Name != ""
	if !isWhole || !isSafeAddress(kept.Address) || !access.IsDeviceToken(kept.Token) {
		// Without the reason of the JSON reader, which can repeat a part of the token.
		return Connection{}, fmt.Errorf("%w: %s is damaged. Disconnect, and pair the device again", ErrBadConnection, path)
	}
	return Connection{kept.Address, kept.ServerID, kept.DeviceID, kept.Name, secret(kept.Token)}, nil
}

// pairRequest is what a device sends for a pairing code: its secret, never the whole code.
type pairRequest struct {
	Secret string `json:"secret"`
	Name   string `json:"name"`
}

// Connect pairs the database with the server of a pairing code, under a name for this device, and keeps the connection. The code works
// once. It comes from access.ReadPairingCode, and the caller has shown code.Address to the user before: the secret goes there, and
// later every note. Anyone can make a code with a valid form.
//
// The server refuses with a *ServerError: ErrCodeRefused, or access.ErrBadDeviceName or access.ErrDeviceNameTaken, after which the code
// still works, or too many attempts, with the time to wait. ErrOtherProtocol means that the server is older, or none of knoten.
// ErrSameDatabase means that the device was made but cannot be used. The other errors are ErrRoundRunning, ErrAlreadyConnected,
// ErrBadConnection, access.ErrBadAddress, ErrUnreachable, ErrRedirected, ErrBadAnswer, a *DatabaseError, and the one of ctx.
func (d *Device) Connect(ctx context.Context, code access.PairingCode, name string) (Connection, error) {
	release, err := d.lock()
	if err != nil {
		return Connection{}, err
	}
	defer release()
	if _, err := d.Connection(); err == nil {
		return Connection{}, ErrAlreadyConnected
	} else if !errors.Is(err, ErrNotConnected) {
		return Connection{}, err
	}
	if !isSafeAddress(code.Address) {
		return Connection{}, fmt.Errorf("%w: it must start with https://, except for a server on this computer", access.ErrBadAddress)
	}
	identity, err := d.identity(ctx)
	if err != nil {
		return Connection{}, ofDatabase(ctx, err)
	}
	name = norm.NFC.String(name)
	server := &remote{client: d.client, address: code.Address, silence: d.silence}
	paired, err := ask[exchange.PairedDevice](ctx, server, http.MethodPost, "/api/v2/pair", pairRequest{code.Secret, name}, smallAnswer)
	if err != nil {
		return Connection{}, explainPairing(err)
	}
	if !access.IsDeviceToken(paired.Token) || paired.ID == "" || paired.ServerID == "" {
		return Connection{}, fmt.Errorf("%w: it has no token for the device", ErrBadAnswer)
	}
	if paired.ServerID == identity {
		return Connection{}, ErrSameDatabase
	}
	// What an earlier server confirmed says nothing about this one.
	if err := d.notes.CompareAll(ctx, notes.Owner()); err != nil {
		return Connection{}, ofDatabase(ctx, err)
	}
	d.forgetServer()
	connection := Connection{code.Address, paired.ServerID, paired.ID, name, secret(paired.Token)}
	text, err := json.Marshal(record{connection.Address, connection.ServerID, connection.DeviceID, connection.Name, paired.Token})
	if err != nil {
		return Connection{}, err
	}
	if err := writePrivately(d.ConnectionPath(), append(text, '\n')); err != nil {
		return Connection{}, fmt.Errorf("%w: the device is paired, but its connection cannot be kept. Remove the device on the server: %w", ErrBadConnection, err)
	}
	return connection, nil
}

// explainPairing gives a refusal of the pairing the error that tells a caller what the user can do.
func explainPairing(err error) error {
	var refused *ServerError
	if !errors.As(err, &refused) {
		return err
	}
	switch refused.Status {
	case http.StatusNotFound:
		if refused.Kind == exchange.KindNotFound { // Every knoten server since 2.0 has this call. Another service can answer like this too.
			return fmt.Errorf("%w: it does not know this call, so it is older, or no knoten server is at this address. "+
				"Update the server, and then connect with a new code", ErrOtherProtocol)
		}
	case http.StatusUnauthorized:
		refused.cause = ErrCodeRefused
	case http.StatusBadRequest:
		refused.cause = access.ErrBadDeviceName
	case http.StatusConflict:
		refused.cause = access.ErrDeviceNameTaken
	}
	return refused
}

// Disconnect forgets the server. The notes stay, and so does the device on the server, until the owner removes it there. It returns
// the connection that was removed, or ErrNotConnected.
func (d *Device) Disconnect() (Connection, error) {
	release, err := d.lock()
	if err != nil {
		return Connection{}, err
	}
	defer release()
	connection, readErr := d.Connection()
	if errors.Is(readErr, ErrNotConnected) {
		return Connection{}, ErrNotConnected
	}
	// A file that cannot be read is removed too: nothing else would let the user pair again.
	if err := os.Remove(d.ConnectionPath()); err != nil {
		return Connection{}, err
	}
	return connection, nil
}

// writePrivately replaces a file in one step by one that only its owner can read.
func writePrivately(path string, content []byte) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*") // It gets the mode 0600.
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(file.Name())
		}
	}()
	_, writeErr := file.Write(content)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	if runtime.GOOS == "windows" { // It cannot make the names in a folder survive a power cut.
		return nil
	}
	folder, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}
