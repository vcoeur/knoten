package access

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

func newPairingCode(t *testing.T, a *Access) PairingCode {
	t.Helper()
	code, _, err := a.ReplacePairingCode(t.Context(), notes.Owner(), "https://notes.example.org")
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestPairingCodeAsText(t *testing.T) {
	a := newAccess(t)
	for given, want := range map[string]string{
		"https://Notes.Example.org/": "https://notes.example.org", "https://notes.example.org:8443": "https://notes.example.org:8443",
		"https://notes.example.org:1": "https://notes.example.org:1", "https://notes.example.org:65535": "https://notes.example.org:65535", "http://127.0.0.1:7979": "http://127.0.0.1:7979", "http://localhost:7979": "http://localhost:7979", "http://[::1]:7979": "http://[::1]:7979",
	} {
		code, _, err := a.ReplacePairingCode(t.Context(), notes.Owner(), given)
		if err != nil {
			t.Fatalf("%s: %v", given, err)
		}
		read, err := ReadPairingCode(" " + code.String() + "\n")
		if err != nil || read != code || read.Address != want {
			t.Errorf("%s: got %+v, %v", given, read, err)
		}
		if !ContainsSecret(code.String()) || !ContainsSecret(code.Secret) || !strings.HasPrefix(code.String(), code.Secret) {
			t.Errorf("the code %s is not recognised", code)
		}
	}
	whole := newPairingCode(t, a).String()
	broken := []string{"", "x", "knoten_pair_", whole + "A", whole[1:], strings.ToLower(whole), whole[:20] + " " + whole[20:], whole[:70] + "7" + whole[70:]}
	for end := range len(whole) {
		broken = append(broken, whole[:end])
	}
	for _, text := range broken {
		_, err := ReadPairingCode(text)
		requireError(t, "a broken code", err, ErrBadPairingCode)
		if err != nil && len(text) > 30 && strings.Contains(err.Error(), text[12:30]) {
			t.Errorf("the error repeats the code: %v", err)
		}
	}
}

// Whoever makes a false code can also make its checksum, so the address is checked when it is read too.
func TestUnsafeAddressesInPairingCodes(t *testing.T) {
	a := newAccess(t)
	for _, address := range []string{"", "http://notes.example.org", "http://192.168.1.2:7979", "http://localhost.example.org", "http://127.0.0.1.example.org", "http://127.0.0.1@example.org",
		"ftp://notes.example.org", "file:///etc/passwd", "notes.example.org", "//notes.example.org", "https://", "https://:443", "https://user@notes.example.org", "https://notes.example.org/path",
		"https://notes.example.org?", "https://notes.example.org?a=b", "https://notes.example.org#", "https://nötes.example.org", "https://notes.example.org\n", "https://notes example.org",
		"https://n%D0%BEtes.example.org", "https://notes.example.org%E2%81%84.evil.example", "https://notes.example.org%E2%80%AEevil.example", "https://notes.example.org%2F.evil.example",
		"http://localho%C5%BFt:7979", "http://localho\u017ft:7979", "https://\u212anoten.example.org", "https://notes.example.org\\.evil.example", "https://notes.example.org,evil.example",
		"https://notes.example.org:", "https://notes.example.org:x", "https://notes.example.org:0", "https://notes.example.org:65536", "https://notes.example.org:99999", "https://my_notes.example.org", "https://[::1", "https://[::1%25eth0]", "https://[1.2.3.4]", "https://[:::]", "https:notes.example.org", "https:///notes.example.org"} {
		_, _, err := a.ReplacePairingCode(t.Context(), notes.Owner(), address)
		requireError(t, "make a code for "+address, err, ErrBadAddress)
		if address == "" { // Without an address, the text is too short.
			continue
		}
		_, err = ReadPairingCode(PairingCode{address, pairingPrefix + newSecret()}.String())
		requireError(t, "read a code for "+address, err, ErrBadAddress)
	}
}

// The form with xn-- is no help for a sign that is not a letter.
func TestWhyAnAddressIsRefused(t *testing.T) {
	for address, part := range map[string]string{"https://my_notes.example.org": "the sign _", "https://nötes.example.org": "xn--", "https://notes.example.org:0": "1 to 65535"} {
		if _, err := serverAddress(address); err == nil || !strings.Contains(err.Error(), part) || part != "xn--" && strings.Contains(err.Error(), "xn--") {
			t.Errorf("%s: %v", address, err)
		}
	}
}

// Whoever confirms the address must have seen the one to which the secret then goes.
func TestTheShownAddressIsTheOneConnectedTo(t *testing.T) {
	for given, host := range map[string]string{
		"HTTPS://Notes.Example.org": "notes.example.org:443", "https://xn--ntes-55d.example.org:8443/": "xn--ntes-55d.example.org:8443", "https://notes.example.org.": "notes.example.org.:443",
		"https://192.0.2.1": "192.0.2.1:443", "https://[2001:DB8::1]": "[2001:db8::1]:443", "http://[::1]:7979": "[::1]:7979",
	} {
		read, err := ReadPairingCode(PairingCode{given, pairingPrefix + newSecret()}.String())
		if err != nil {
			t.Errorf("%s: %v", given, err)
			continue
		}
		reached := ""
		client := http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			reached = address
			return nil, errors.New("not connected")
		}}}
		client.Get(read.Address)
		if _, shown, _ := strings.Cut(read.Address, "://"); reached != host || !strings.HasPrefix(host, shown) {
			t.Errorf("%s is shown as %s and leads to %s", given, read.Address, reached)
		}
	}
}

func TestSecretsInPairingCodes(t *testing.T) {
	for _, secret := range []string{"\x1b[2J\n" + strings.Repeat("A", 47), strings.Repeat("a", 52), strings.Repeat("A", 51) + "1"} {
		_, err := ReadPairingCode(PairingCode{"https://notes.example.org", pairingPrefix + secret}.String())
		requireError(t, "a secret with other characters", err, ErrBadPairingCode)
	}
}

func TestPairingCodesEndWithLogins(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	for what, end := range map[string]func() error{
		"every session has ended":  func() error { return a.EndSessions(ctx, owner) },
		"links were removed":       func() error { return a.RemoveLinks(ctx, owner) },
		"a link was replaced":      func() error { _, _, err := a.ReplaceLink(ctx, owner); return err },
		"the password was set":     func() error { return a.SetPassword(ctx, owner, "a long password") },
		"the password was removed": func() error { _, err := a.RemovePassword(ctx, owner); return err },
	} {
		code := newPairingCode(t, a)
		if err := end(); err != nil {
			t.Fatal(err)
		}
		_, _, err := a.PairDevice(ctx, code.Secret, "laptop")
		requireError(t, "a code after "+what, err, ErrDenied)
	}
}

func TestPairingCodesWorkOnce(t *testing.T) {
	a := newAccess(t)
	ctx := t.Context()
	denied := func(what, secret string) {
		t.Helper()
		_, _, err := a.PairDevice(ctx, secret, "denied")
		requireError(t, what, err, ErrDenied)
	}
	denied("no code", "")
	old, code := newPairingCode(t, a), newPairingCode(t, a)
	denied("a replaced code", old.Secret)
	denied("the whole text", code.String())
	var group sync.WaitGroup
	for position := range 8 {
		group.Go(func() {
			if _, _, err := a.PairDevice(ctx, code.Secret, string(rune('a'+position))); err != nil && !errors.Is(err, ErrDenied) {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if found, err := a.Devices(ctx, notes.Owner()); err != nil || len(found) != 1 {
		t.Errorf("one code made %d devices, %v", len(found), err)
	}
	code = newPairingCode(t, a)
	a.wait(PairingCodeLifetime)
	denied("a code after ten minutes", code.Secret)
}

// Two names that look the same would hide which device is which.
func TestDeviceNamesThatLookTheSame(t *testing.T) {
	for what, name := range map[string]string{"decomposed": "E\u0301mile", "Hangul filler": "Émile\u3164", "halfwidth filler": "Émile\uffa0", "variation selector": "Émile\ufe0f",
		"late variation selector": "Émile\U000E0100", "Mongolian variation selector": "Émile\u180b", "grapheme joiner": "É\u034fmile", "zero width space": "É\u200bmile", "zero width joiner": "É\u200dmile",
		"Braille blank": "Émile\u2800", "musical blank": "Émile\U0001D159", "Khitan filler": "Émile\U00016FE4", "hieroglyph blank": "Émile\U00013441", "missing object": "Émile\uFFFC",
		"tag": "Émile\U000E0061", "soft hyphen": "É\u00admile", "only a filler": "\u3164", "no-break space": "a\u00a0b"} {
		requireError(t, what, checkDeviceName(name), ErrBadDeviceName)
	}
	for _, name := range []string{"Émile", "Alice's laptop #2", "ноутбук", "φορητός", "笔记本电脑", "ノートパソコン", "노트북", "حاسوب محمول", "מחשב נייד", "लैपटॉप", "แล็ปท็อป", "máy tính", "💻"} {
		if err := checkDeviceName(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestShortDeviceNames(t *testing.T) {
	for name, want := range map[string]string{
		"laptop":                              "laptop",
		strings.Repeat("a", 60):               strings.Repeat("a", 60),
		strings.Repeat("a", 61):               strings.Repeat("a", 60),
		strings.Repeat("a", 59) + "é.b":       strings.Repeat("a", 59),
		strings.Repeat("a", 58) + "e\u0301.b": strings.Repeat("a", 58) + "é",
		strings.Repeat("a", 59) + " laptop":   strings.Repeat("a", 59),
	} {
		got := ShortDeviceName(name)
		if err := checkDeviceName(got); err != nil || got != want {
			t.Errorf("%q gives %q, %v, want %q", name, got, err, want)
		}
	}
}

func TestDevices(t *testing.T) {
	a := newAccess(t)
	ctx, owner := t.Context(), notes.Owner()
	code := newPairingCode(t, a)
	for _, name := range []string{"", " laptop", "laptop ", "two\nlines", "tab\there", "bell\a", "line\u2028break", "turned\u202eround", "\xff", strings.Repeat("x", longestDeviceName+1)} {
		_, _, err := a.PairDevice(ctx, code.Secret, name)
		requireError(t, "a bad name", err, ErrBadDeviceName)
	}
	first, secret, err := a.PairDevice(ctx, code.Secret, "Émile's laptop 2")
	if err != nil {
		t.Fatalf("the code does not work after a bad name: %v", err)
	}
	if !ContainsSecret(secret) || !IsDeviceToken(secret) {
		t.Error("the token of a device is not recognised")
	}
	if found, err := a.FindDevice(ctx, secret); err != nil || found != first {
		t.Errorf("got %+v, %v, want %+v", found, err, first)
	}
	_, agentSecret, err := a.CreateToken(ctx, owner, "helper", notes.WriteAccess, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"", first.ID, secret[1:], secret + "A", strings.ToLower(secret), agentSecret, devicePrefix + strings.TrimPrefix(agentSecret, tokenPrefix)} {
		_, err := a.FindDevice(ctx, wrong)
		requireError(t, "a wrong token", err, ErrDenied)
	}
	_, err = a.FindToken(ctx, secret)
	requireError(t, "a device as an agent", err, ErrDenied)

	if err := a.RecordDeviceUse(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if first, err = a.FindDevice(ctx, secret); err != nil || !first.LastUsed.Equal(a.thisHour()) || a.NeedsUseRecorded(first.LastUsed) {
		t.Errorf("got %+v, %v", first, err)
	}

	code = newPairingCode(t, a)
	_, _, err = a.PairDevice(ctx, code.Secret, first.Name)
	requireError(t, "a name that is in use", err, ErrDeviceNameTaken)
	_, _, err = a.PairDevice(ctx, "wrong", first.Name)
	requireError(t, "a wrong code with a name that is in use", err, ErrDenied)
	removed, err := a.RemoveDevice(ctx, owner, first.ID)
	if err != nil || removed.Removed.IsZero() {
		t.Errorf("got %+v, %v", removed, err)
	}
	_, err = a.FindDevice(ctx, secret)
	requireError(t, "a removed device", err, ErrDenied)
	a.wait(time.Minute)
	if again, err := a.RemoveDevice(ctx, owner, first.ID); err != nil || again != removed {
		t.Errorf("removed again: got %+v, %v", again, err)
	}
	second, _, err := a.PairDevice(ctx, code.Secret, first.Name)
	if err != nil || second.ID == first.ID {
		t.Errorf("the name of a removed device: got %+v, %v", second, err)
	}
	if found, err := a.Devices(ctx, owner); err != nil || !slices.Equal(found, []Device{removed, second}) {
		t.Errorf("got %+v, %v", found, err)
	}
	_, err = a.RemoveDevice(ctx, owner, first.Name)
	requireError(t, "a name instead of an id", err, notes.ErrNotFound)
}
