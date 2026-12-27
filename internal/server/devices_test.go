package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/notes"
)

func pairing(secret, name string) string {
	return inJSON(map[string]string{"secret": secret, "name": name})
}

func TestPairingADevice(t *testing.T) {
	r := newServer(t, public)
	made := r.asOwner("POST", "/api/v1/devices/code", "").require(http.StatusOK, `"expires":`)
	code, err := access.ReadPairingCode(made.text("code"))
	if err != nil || code.Address != "https://notes.example.org" {
		t.Fatalf("got the address %q, %v", code.Address, err)
	}
	r.ask("POST", "/api/v1/pair", pairing(code.Secret, "two\nlines"), r.host()).require(http.StatusBadRequest, `"error":"invalid"`)
	paired := r.ask("POST", "/api/v1/pair", pairing(code.Secret, "laptop"), r.host()).require(http.StatusOK, `"name":"laptop"`)
	if paired.header.Get("Cache-Control") != "no-store" || made.header.Get("Cache-Control") != "no-store" {
		t.Error("an answer with a secret can be cached")
	}
	laptop := bearer(paired.text("token"))
	info := r.ask("GET", "/api/v1/sync", "", laptop, r.host()).require(http.StatusOK, `"protocol":1`, `"device":"laptop"`)
	if info.text("server_id") != paired.text("server_id") || len(info.text("server_id")) != 32 {
		t.Errorf("the identity is %s and %s", paired.text("server_id"), info.text("server_id"))
	}
	if now, err := time.Parse(time.RFC3339, info.text("time")); err != nil || time.Since(now).Abs() > time.Minute {
		t.Errorf("the time is %s, %v", info.text("time"), err)
	}
	r.ask("POST", "/api/v1/pair", pairing(r.pairingSecret(), "laptop"), r.host()).require(http.StatusConflict, `"error":"exists"`)

	list := r.asOwner("GET", "/api/v1/devices", "").require(http.StatusOK, `"total":1`, paired.text("id"))
	if strings.Contains(list.body, "knoten_") {
		t.Errorf("the list shows a secret: %s", list.body)
	}
	r.asOwner("DELETE", "/api/v1/devices/"+paired.text("id"), "").require(http.StatusOK, `"name":"laptop"`)
	r.ask("GET", "/api/v1/sync", "", laptop, r.host()).require(http.StatusUnauthorized)
	r.asOwner("DELETE", "/api/v1/devices/laptop", "").require(http.StatusNotFound)
	r.stop() // Waits until the use of the device is recorded.
	if found := r.devices(); len(found) != 1 || time.Since(found[0].LastUsed) > 2*time.Hour {
		t.Errorf("got %+v", found)
	}
}

// Someone with a stolen session could otherwise pair a device after the owner has ended it.
func TestEndingEverySessionEndsPairingCodes(t *testing.T) {
	r := newServer(t, public)
	session := r.logIn() // First, because the link for it ends the codes from before.
	secret := r.pairingSecret()
	r.ask("DELETE", "/api/v1/sessions", "", session, r.origin(), r.host()).require(http.StatusOK)
	r.ask("POST", "/api/v1/pair", pairing(secret, "laptop"), r.host()).require(http.StatusUnauthorized)
}

// Such a server is of use behind a proxy that does not keep the header Host, so it starts.
func TestPublicAddressWithOtherLetters(t *testing.T) {
	r := newServer(t, func(s *settings) { s.options.PublicURL = "https://nötes.example.org" })
	link, _, err := r.Access.ReplaceLink(t.Context(), notes.Owner())
	if err != nil {
		t.Fatal(err)
	}
	session := cookieOf(r.ask("GET", "/login?code="+link, "").require(http.StatusSeeOther))
	r.ask("GET", "/api/v1/notes", "", session).require(http.StatusOK)
	r.ask("POST", "/api/v1/devices/code", "", session, "Sec-Fetch-Site: same-origin").require(http.StatusBadRequest, "--public-url", "xn--")
}

// Whoever tries codes must not learn which ones existed.
func TestRefusedPairingCodesLookTheSame(t *testing.T) {
	r := newServer(t)
	used := r.pairingSecret()
	r.ask("POST", "/api/v1/pair", pairing(used, "laptop")).require(http.StatusOK)
	replaced := r.pairingSecret()
	r.pairingSecret()
	first := r.ask("POST", "/api/v1/pair", pairing("knoten_pair_"+strings.Repeat("A", 52), "laptop")).require(http.StatusUnauthorized)
	for _, secret := range []string{used, replaced, "", "x"} {
		got := r.ask("POST", "/api/v1/pair", pairing(secret, "laptop")).require(http.StatusUnauthorized)
		if got.body != first.body {
			t.Errorf("got %s and %s", got.body, first.body)
		}
	}
}

func TestGuessingPairingCodes(t *testing.T) {
	r := newServer(t)
	secret := r.pairingSecret()
	for range r.secrets.perAddress.atOnce {
		r.ask("POST", "/api/v1/pair", pairing("wrong", "laptop")).require(http.StatusUnauthorized)
	}
	r.ask("POST", "/api/v1/pair", pairing("wrong", "laptop")).require(http.StatusTooManyRequests, "too_many_attempts")
	r.ask("GET", "/api/v1/sync", "", bearer("knoten_device_"+strings.Repeat("A", 52))).require(http.StatusTooManyRequests)
	r.ask("POST", "/api/v1/pair", pairing(secret, "laptop")).require(http.StatusOK) // Nobody can guess it, so it always works.
}

func TestRequestsForPairingAreLimited(t *testing.T) {
	r := newServer(t)
	secret := r.pairingSecret()
	r.ask("POST", "/api/v1/pair", pairing(secret, strings.Repeat("x", 20_000))).require(http.StatusRequestEntityTooLarge)
	r.ask("POST", "/api/v1/pair", pairing(secret, strings.Repeat("x", 100))).require(http.StatusBadRequest)
	r.ask("POST", "/api/v1/pair", pairing(secret, "laptop"), "Origin: https://evil.example").require(http.StatusForbidden)
	r.ask("POST", "/api/v1/pair", pairing(secret, "laptop"), "Content-Type: text/plain").require(http.StatusBadRequest)
	session := r.logIn()
	r.ask("POST", "/api/v1/devices/code", "", session).require(http.StatusForbidden)
	r.ask("POST", "/api/v1/devices/code", "", session, "Origin: https://evil.example").require(http.StatusForbidden)
	r.ask("DELETE", "/api/v1/devices/x", "", session, "Origin: https://evil.example").require(http.StatusForbidden)

	token := strings.TrimPrefix(string(r.device("tablet")), string(bearer("")))
	for _, path := range []string{"/api/v1/pair?secret=" + secret, "/api/v1/pair?x=" + strings.Replace(secret, "_", "%5F", 1), "/" + secret, "/api/v1/sync?token=" + token} {
		got := r.ask("GET", path, "").require(http.StatusBadRequest, "must not be in an address")
		if strings.Contains(got.body, secret[12:]) || strings.Contains(got.body, token[14:]) {
			t.Errorf("the answer repeats the secret: %s", got.body)
		}
	}
	r.ask("POST", "/api/v1/pair?name=laptop", pairing(secret, "laptop")).require(http.StatusBadRequest, "does not take the parameter")
}

// Only the calls for sync give a device notes, so another route that lets one in by mistake must refuse it.
func TestADeviceHasNoViewer(t *testing.T) {
	r := newServer(t)
	secret := strings.TrimPrefix(string(r.device("laptop")), string(bearer("")))
	found, err := r.findDevice(t.Context(), secret)
	if err != nil || found.isOwner() || found.viewer != (notes.Viewer{}) {
		t.Errorf("got %+v, %v", found, err)
	}
}
