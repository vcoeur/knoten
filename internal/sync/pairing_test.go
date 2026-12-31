package sync

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func TestADeviceIsPaired(t *testing.T) {
	s := newSite(t)
	d := newDatabase(t, "laptop")
	if _, err := d.Connection(); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("before: %v", err)
	}
	if _, err := d.Round(t.Context()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("a round before: %v", err)
	}
	code := s.pairingCode()
	read := check(access.ReadPairingCode(code.String()))(t)
	if read.Address != s.server.URL() {
		t.Fatalf("the code leads to %q", read.Address)
	}
	// The name comes in two characters, and the server gets it in one.
	connection := check(d.Connect(t.Context(), read, "cafe\u0301"))(t)
	devices := check(s.access.Devices(t.Context(), notes.Owner()))(t)
	if len(devices) != 1 || devices[0].Name != "caf\u00e9" || devices[0].ID != connection.DeviceID {
		t.Fatalf("the server has %+v", devices)
	}
	identity := check(s.access.Identity(t.Context()))(t)
	if connection.Address != s.server.URL() || connection.ServerID != identity || connection.Name != "caf\u00e9" {
		t.Errorf("the connection is %+v", connection)
	}
	kept := check(d.Connection())(t)
	if kept != connection || !access.IsDeviceToken(string(kept.token)) {
		t.Errorf("kept is %+v", kept)
	}
	for _, shown := range []string{fmt.Sprint(kept), fmt.Sprintf("%+v %#v %s %q", kept, kept, kept.token, kept.token)} {
		if strings.Contains(shown, string(kept.token)) || strings.Contains(shown, "knoten_device_") {
			t.Errorf("the token shows in %s", shown)
		}
	}
	if !strings.Contains(strings.Join(d.line.all(), " "), "POST /api/v2/pair") || len(d.line.all()) != 1 {
		t.Errorf("pairing asked %v", d.line.all())
	}

	if _, err := d.Connect(t.Context(), s.pairingCode(), "other"); !errors.Is(err, ErrAlreadyConnected) {
		t.Errorf("a second pairing: %v", err)
	}
	note := createIn(t, d.book, "Tree", "An oak.")
	d.sync()
	s.requireSame(d)

	removed := check(d.Disconnect())(t)
	if removed.DeviceID != connection.DeviceID {
		t.Errorf("removed %+v", removed)
	}
	if _, err := os.Stat(d.ConnectionPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file is still there: %v", err)
	}
	if _, err := d.Disconnect(); !errors.Is(err, ErrNotConnected) {
		t.Errorf("a second disconnect: %v", err)
	}
	if _, err := d.Round(t.Context()); !errors.Is(err, ErrNotConnected) {
		t.Errorf("a round after: %v", err)
	}
	if got := check(d.book.Get(t.Context(), notes.Owner(), note.ID))(t); got.Body != "An oak." {
		t.Errorf("the note is %+v", got)
	}
	// The same database can be paired again, as another device of the server.
	check(d.Connect(t.Context(), s.pairingCode(), "again"))(t)
	writeIn(t, d.book, note.ID, "A beech.")
	d.sync()
	s.requireSame(d)
}

func TestCodesAndNamesThatTheServerRefuses(t *testing.T) {
	s := newSite(t)
	first := s.device("laptop")
	d := newDatabase(t, "phone")

	code := s.pairingCode()
	wrong := access.PairingCode{Address: code.Address, Secret: code.Secret[:len(code.Secret)-4] + "abcd"}
	_, err := d.Connect(t.Context(), wrong, "phone")
	var refused *ServerError
	if !errors.Is(err, ErrCodeRefused) || !errors.As(err, &refused) || refused.Status != http.StatusUnauthorized {
		t.Fatalf("a wrong code: %v", err)
	}
	requireNothingPrivate(t, err, wrong.Secret, "phone")

	if _, err := d.Connect(t.Context(), code, "laptop"); !errors.Is(err, access.ErrDeviceNameTaken) {
		t.Fatalf("a name that is taken: %v", err)
	}
	for _, name := range []string{"", "two\nlines", strings.Repeat("n", 61)} {
		_, err := d.Connect(t.Context(), code, name)
		if !errors.Is(err, access.ErrBadDeviceName) {
			t.Fatalf("the name %q: %v", name, err)
		}
		requireNothingPrivate(t, err, code.Secret)
	}
	if _, err := d.Connection(); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("after refusals: %v", err)
	}
	check(d.Connect(t.Context(), code, "phone"))(t) // The code still works after an error about the name.

	third := newDatabase(t, "tablet")
	if _, err := third.Connect(t.Context(), code, "tablet"); !errors.Is(err, ErrCodeRefused) {
		t.Fatalf("a used code: %v", err)
	}
	for _, address := range []string{"http://notes.example.org", "ftp://127.0.0.1", "https://user@notes.example.org", "https://notes.example.org/path"} {
		_, err := third.Connect(t.Context(), access.PairingCode{Address: address, Secret: code.Secret}, "tablet")
		if !errors.Is(err, access.ErrBadAddress) {
			t.Errorf("the address %s: %v", address, err)
		}
	}
	if asked := third.line.all(); len(asked) != 1 {
		t.Errorf("the tablet asked %v", asked)
	}

	var limited *ServerError
	for range 40 {
		if _, err := third.Connect(t.Context(), wrong, "tablet"); errors.As(err, &limited) && limited.Status == http.StatusTooManyRequests {
			break
		}
	}
	if limited == nil || limited.Kind != "too_many_attempts" || limited.RetryAfter <= 0 {
		t.Fatalf("many wrong codes: %+v", limited)
	}
	requireNothingPrivate(t, limited, wrong.Secret)
	if _, err := first.Connection(); err != nil {
		t.Error(err)
	}
}

// A redirect could send the secret of the code, and later every note, to another place.
func TestARedirectIsNotFollowed(t *testing.T) {
	reached := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer target.Close()
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		redirecting := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			http.Redirect(writer, request, target.URL+request.URL.Path, status)
		}))
		d := newDatabase(t, "laptop")
		_, err := d.Connect(t.Context(), access.PairingCode{Address: redirecting.URL, Secret: "knoten_pair_0123456789"}, "laptop")
		var refused *ServerError
		if !errors.Is(err, ErrRedirected) || !errors.As(err, &refused) || refused.Status != status {
			t.Errorf("with %d: %v", status, err)
		}
		requireNothingPrivate(t, err)
		if _, err := d.Connection(); !errors.Is(err, ErrNotConnected) {
			t.Errorf("with %d, the device is connected: %v", status, err)
		}

		// A device that is connected does not follow one either.
		record := `{"address":"` + redirecting.URL + `","server_id":"s","device_id":"d","name":"laptop","token":"knoten_device_0123456789"}`
		if err := writePrivately(d.ConnectionPath(), []byte(record)); err != nil {
			t.Fatal(err)
		}
		result, err := d.Round(t.Context())
		if !errors.Is(err, ErrRedirected) || result.RetryAfter <= 0 {
			t.Errorf("a round with %d: %+v, %v", status, result, err)
		}
		requireNothingPrivate(t, err)
		redirecting.Close()
	}
	if reached {
		t.Error("the redirect was followed")
	}
}

func TestACopyOfTheServerIsNotConnected(t *testing.T) {
	s := newSite(t)
	createIn(t, s.notes, "Tree", "An oak.")
	copied := s.backUp()
	d := deviceOf(t, "copy", copied, openStore(t, copied, store.Open))
	if _, err := d.Connect(t.Context(), s.pairingCode(), "copy"); !errors.Is(err, ErrSameDatabase) {
		t.Fatalf("a copy: %v", err)
	}
	if _, err := d.Connection(); !errors.Is(err, ErrNotConnected) {
		t.Errorf("the copy is connected: %v", err)
	}

	// A device whose database is replaced by a copy of the server's after the pairing stops too.
	later := s.device("laptop")
	record := check(os.ReadFile(later.ConnectionPath()))(t)
	if err := os.WriteFile(d.ConnectionPath(), record, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Round(t.Context()); !errors.Is(err, ErrSameDatabase) {
		t.Errorf("a round of the copy: %v", err)
	}
}

func TestTheFileWithTheTokenIsPrivate(t *testing.T) {
	s := newSite(t)
	d := s.device("laptop")
	token := d.token()
	path := d.ConnectionPath()
	if path != d.path+".connection" {
		t.Errorf("the file is %s", path)
	}
	info := check(os.Stat(path))(t)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the file has the mode %v", info.Mode())
	}
	if content := check(os.ReadFile(path))(t); !strings.Contains(string(content), token) {
		t.Errorf("the file does not hold the token")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o640); err != nil {
			t.Fatal(err)
		}
		_, err := d.Round(t.Context())
		if !errors.Is(err, ErrBadConnection) || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("a file that others can read: %v", err)
		}
		requireNothingPrivate(t, err, token)
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.sync()

	for _, damaged := range []string{"", "{", `{"address":"` + s.server.URL() + `","server_id":"s","device_id":"d","name":"n","token":"` + token[1:] + `"}`,
		`{"address":"http://notes.example.org","server_id":"s","device_id":"d","name":"n","token":"` + token + `"}`,
		`{"address":"` + s.server.URL() + `","server_id":"s","device_id":"d","name":"n","token":["` + token + `"]}`} {
		if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := d.Round(t.Context())
		if !errors.Is(err, ErrBadConnection) {
			t.Errorf("with %q: %v", damaged, err)
		}
		requireNothingPrivate(t, err, token, token[1:])
		if _, err := d.Status(t.Context()); !errors.Is(err, ErrBadConnection) {
			t.Errorf("the status with %q: %v", damaged, err)
		}
	}
	if _, err := d.Disconnect(); err != nil { // Nothing else would let the owner pair again.
		t.Errorf("disconnect from a damaged file: %v", err)
	}
	if _, err := d.Connection(); !errors.Is(err, ErrNotConnected) {
		t.Errorf("after: %v", err)
	}
	// Nothing is left of the files that were written beside the database.
	for _, entry := range check(os.ReadDir(filepath.Dir(d.path)))(t) {
		if strings.Contains(entry.Name(), ".connection") {
			t.Errorf("left behind: %s", entry.Name())
		}
	}
}
