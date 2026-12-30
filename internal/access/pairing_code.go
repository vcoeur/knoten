package access

import (
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

var (
	// ErrBadPairingCode means that a text is not a whole pairing code.
	ErrBadPairingCode = errors.New("not a whole pairing code")
	// ErrBadAddress means that a device must not send its secrets to the address of a server.
	ErrBadAddress = errors.New("not a usable address of a server")

	errUnclearAddress = fmt.Errorf("%w: it must be a scheme and a name without a path, such as https://notes.example.org. The name can have the letters a to z, "+
		"digits, dots and hyphens. If it has letters of other alphabets, write it in its form that starts with xn--", ErrBadAddress)
	errUnderscore = fmt.Errorf("%w: its name has the sign _, which cannot be in a pairing code. Give the server a name with only letters, digits, dots and hyphens",
		ErrBadAddress)
)

// PairingCode is what the owner copies from the server to a new device. As a text it is the secret, the address and a
// checksum, all in capital letters and digits after the prefix, so that a double click selects all of it.
type PairingCode struct {
	// Address is the scheme and the name of the server, such as https://notes.example.org.
	Address string
	// Secret is what the device sends to that address.
	Secret string
}

const (
	pairingPrefix     = "knoten_pair_"
	pairingSecretSize = len(pairingPrefix) + 52
	checksumSize      = 8
)

var codeEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func (c PairingCode) String() string {
	content := c.Secret + codeEncoding.EncodeToString([]byte(c.Address))
	return content + checksum(content)
}

func checksum(content string) string {
	hash := sha256.Sum256([]byte(content))
	return codeEncoding.EncodeToString(hash[:])[:checksumSize]
}

// ReadPairingCode reads the text of a code. It refuses a code that was cut off, and one with an address that is not safe. No
// error repeats the code.
func ReadPairingCode(text string) (PairingCode, error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, pairingPrefix) {
		return PairingCode{}, fmt.Errorf("%w: it must start with %s", ErrBadPairingCode, pairingPrefix)
	}
	end := len(text) - checksumSize
	if end <= pairingSecretSize || checksum(text[:end]) != text[end:] {
		return PairingCode{}, fmt.Errorf("%w: a part is missing or changed. Copy all of it again", ErrBadPairingCode)
	}
	secret := text[:pairingSecretSize]
	if secretPattern.FindString(text) != secret {
		return PairingCode{}, fmt.Errorf("%w: its secret cannot be read", ErrBadPairingCode)
	}
	written, err := codeEncoding.DecodeString(text[pairingSecretSize:end])
	if err != nil {
		return PairingCode{}, fmt.Errorf("%w: its address cannot be read", ErrBadPairingCode)
	}
	address, err := serverAddress(string(written))
	if err != nil {
		return PairingCode{}, err
	}
	return PairingCode{address, secret}, nil
}

// addressPattern allows only names that can be read in one way. Percent signs and other letters could show another name than the one
// that is connected to.
var addressPattern = regexp.MustCompile(`^([A-Za-z]+)://([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?/?$`)

// serverAddress returns an address as browsers write it. Without HTTPS, others could read the secrets on their way, except on
// this computer.
func serverAddress(text string) (string, error) {
	parts := addressPattern.FindStringSubmatch(text)
	if parts == nil && addressPattern.MatchString(strings.ReplaceAll(text, "_", "-")) {
		return "", errUnderscore
	}
	if parts == nil {
		return "", errUnclearAddress
	}
	scheme, host, port := strings.ToLower(parts[1]), strings.ToLower(parts[2]), parts[3]
	name := strings.Trim(host, "[]")
	if address, _ := netip.ParseAddr(name); name != host && !address.Is6() {
		return "", errUnclearAddress
	}
	if scheme != "https" && !(scheme == "http" && IsLoopbackName(name)) {
		return "", fmt.Errorf("%w: it must start with https://, except for a server on this computer", ErrBadAddress)
	}
	if port != "" && !IsPort(port[1:]) {
		return "", fmt.Errorf("%w: its port must be a number from 1 to 65535", ErrBadAddress)
	}
	return scheme + "://" + host + port, nil
}

// IsPort tells whether a server can be reached at the port that a text names. Nothing can connect to port 0.
func IsPort(text string) bool {
	number, err := strconv.ParseUint(text, 10, 16)
	return err == nil && number > 0
}

// IsLoopbackName tells whether a name or an address in a URL always means the same computer.
func IsLoopbackName(name string) bool {
	address, err := netip.ParseAddr(name)
	return strings.EqualFold(name, "localhost") || err == nil && address.IsLoopback()
}
