package notes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

const (
	inboxKind = "fleeting"
	inboxTag  = "inbox"
)

// Inbox keeps the captured notes that nobody has sorted yet: a note leaves it when its kind or its tag changes.
var Inbox = Filter{Kind: inboxKind, Tag: inboxTag}

// ErrNothingToCapture means that the text is empty.
var ErrNothingToCapture = errors.New("there is nothing to capture: the text is empty")

// Capture makes a note in the inbox from a text. Its title has the date, the local time and the first words of subject.
func (n *Notebook) Capture(ctx context.Context, viewer Viewer, subject, text string) (Note, error) {
	if err := viewer.require(agentAppending); err != nil {
		return Note{}, err
	}
	if strings.TrimSpace(text) == "" {
		return Note{}, ErrNothingToCapture
	}
	title := fmt.Sprintf("%s inbox %s", n.now().Format("2006-01-02 1504"), slug(subject))
	// The tag comes first: after the text, an open block of code could swallow it.
	content := Content{Title: title, Kind: inboxKind, Body: "#" + inboxTag + "\n\n" + text}
	const attempts = 100
	for number := 2; ; number++ {
		note, err := n.Create(ctx, viewer, content, false)
		if errors.Is(err, ErrTitleTaken) && number <= attempts {
			content.Title = fmt.Sprintf("%s %d", title, number)
			continue
		}
		return note, err
	}
}

var webAddress = regexp.MustCompile(`^https?://\S+$`)

// LooksLikeWebAddress tells whether a text is a single word that starts like a web address. It can still be a wrong one.
func LooksLikeWebAddress(text string) bool { return webAddress.MatchString(text) }

// WebAddressSubject returns the subject for Capture of a text that is a web address, and false for any other text.
func WebAddressSubject(text string) (subject string, isAddress bool) {
	if !LooksLikeWebAddress(text) {
		return "", false
	}
	address, err := url.Parse(text)
	if err != nil {
		return "", false
	}
	return address.Host + address.Path, true
}

// slug makes the first words of a text fit in a title.
func slug(text string) string {
	const longest = 40 // In characters.
	line, _, _ := strings.Cut(strings.TrimSpace(strings.ToValidUTF8(text, "")), "\n")
	words := strings.FieldsFunc(strings.ToLower(line), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) })
	joined := strings.Join(words, "-")
	if characters := []rune(joined); len(characters) > longest {
		joined = string(characters[:longest])
		if end := strings.LastIndex(joined, "-"); end > 0 { // Not in the middle of a word.
			joined = joined[:end]
		}
	}
	return cmp.Or(joined, "note")
}
