package notes

import (
	"cmp"
	"context"
	"database/sql"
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
	return n.capture(ctx, viewer, agentAppending, subject, text, func(s *session, content Content) (Note, error) {
		return s.createNow(newNoteID(s.now), content, false)
	})
}

// CaptureAs is Capture with the id of the new note, so that a request can be sent again when its answer was lost: if there is a
// note with this id that was made from this text, it is returned as it is now, and isNew is false. The id of any other note is
// refused with ErrBadID. A note that was purged leaves nothing behind, so it would be made again.
//
// Only the owner may give an id: whether it is free can tell of hidden notes.
func (n *Notebook) CaptureAs(ctx context.Context, viewer Viewer, id, subject, text string) (note Note, isNew bool, err error) {
	note, err = n.capture(ctx, viewer, owner, subject, text, func(s *session, content Content) (Note, error) {
		isNew = false // Another title was tried before.
		if !ownNoteID.MatchString(id) {
			return Note{}, fmt.Errorf("%w: a note needs a UUID of version 7 in lowercase", ErrBadID)
		}
		// The first revision, because the note can have been sorted and changed since.
		var first string
		err := s.queryRow(`SELECT body FROM revisions WHERE note_id = ? ORDER BY sequence LIMIT 1`, id).Scan(&first)
		if errors.Is(err, sql.ErrNoRows) {
			// In a damaged database, a note can have lost its history. Saving would replace it.
			var isTaken bool
			if err := s.queryRow(`SELECT EXISTS (SELECT 1 FROM notes WHERE id = ?)`, id).Scan(&isTaken); err != nil {
				return Note{}, err
			}
			if isTaken {
				return Note{}, fmt.Errorf("%w: another note has it", ErrBadID)
			}
			isNew = true
			return s.createNow(id, content, false)
		}
		if err != nil {
			return Note{}, err
		}
		if first != content.Body {
			return Note{}, fmt.Errorf("%w: another note has it", ErrBadID)
		}
		found, _, err := s.load(id)
		return found, err
	})
	return note, isNew && err == nil, err
}

func (n *Notebook) capture(ctx context.Context, viewer Viewer, needed role, subject, text string,
	save func(*session, Content) (Note, error)) (Note, error) {
	if err := viewer.require(needed); err != nil {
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
		note, err := n.create(ctx, viewer, needed, content, save)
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
