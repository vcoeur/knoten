package exchange

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// Encode writes one document on one line. The control characters that JSON allows in texts are escaped, because a
// terminal would obey them.
func Encode(document any) (string, error) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(document); err != nil {
		return "", err
	}
	return ReplaceRunes(encoded.String(), func(r rune) string {
		if r != '\n' && IsUnsafe(r) {
			return fmt.Sprintf(`\u%04x`, r)
		}
		return ""
	}), nil
}

// IsUnsafe tells the characters that change a terminal, or the order in which it shows a text.
func IsUnsafe(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }

// ReplaceRunes replaces the characters for which replacement returns something.
func ReplaceRunes(text string, replacement func(rune) string) string {
	var replaced strings.Builder
	replaced.Grow(len(text))
	for _, r := range text {
		if other := replacement(r); other != "" {
			replaced.WriteString(other)
		} else {
			replaced.WriteRune(r)
		}
	}
	return replaced.String()
}
