package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"strings"

	"github.com/vcoeur/knoten/internal/exchange"
)

const (
	exitUserError   = 1
	exitSystemError = 2
)

const (
	kindUsage        = exchange.KindUsage
	kindAmbiguous    = exchange.KindAmbiguous
	kindConfirmation = exchange.KindConfirmation
	kindKey          = exchange.KindKey
	kindFile         = exchange.KindFile
	kindExists       = exchange.KindExists
	kindInUse        = exchange.KindInUse
	kindStopped      = exchange.KindStopped
	kindSystem       = exchange.KindSystem

	kindUnauthorized     = exchange.KindUnauthorized
	kindTooManyAttempts  = exchange.KindTooManyAttempts
	kindDiskFull         = exchange.KindDiskFull
	kindNotConnected     = exchange.KindNotConnected
	kindAlreadyConnected = exchange.KindAlreadyConnected
	kindWrongServer      = exchange.KindWrongServer
	kindServerFailed     = exchange.KindServerFailed
	kindUnreachable      = exchange.KindUnreachable
)

// errorKind is an exchange.ErrorKind that a command can end with.
type errorKind struct {
	name    string
	code    int
	meaning string
}

// errorKinds leaves out the errors that only the server makes.
var errorKinds = func() (kinds []errorKind) {
	for _, kind := range exchange.ErrorKinds {
		if kind.Code != 0 {
			kinds = append(kinds, errorKind{kind.Name, kind.Code, kind.Meaning})
		}
	}
	return kinds
}()

// errorFields tells what the fields mean that only some errors have.
var errorFields = map[string]string{
	"id":               "the note that has changed",
	"current_revision": "the revision that the note has now",
	"taken_by":         "the id of the note that has the title",
	"problems":         "what is wrong with a note: each has a property, a reason as a code, the value, and a message that says it in words",
	"close_titles":     "notes with a similar title",
	"in_trash":         "notes with this name in the trash",
	"candidates":       "the notes in the trash that have this name",
	textFile:           "the file that holds the text of the note that was given, and nothing else",
	batchFile:          "the file that holds what was given for --batch and could not be read or used, as JSON: the whole list, or one item",
	textIsCut:          "true if only the start of it was read",
}

// failure is an error with what the caller needs to act on it.
type failure struct {
	kind    string // Empty if the cause tells it.
	cause   error
	details map[string]any // More fields for the JSON document.
}

func (f *failure) Error() string { return f.cause.Error() }
func (f *failure) Unwrap() error { return f.cause }

func (f *failure) FailureKind() string            { return f.kind }
func (f *failure) FailureDetails() map[string]any { return f.details }

func failed(kind, format string, arguments ...any) *failure {
	return &failure{kind: kind, cause: fmt.Errorf(format, arguments...)}
}

func usageError(format string, arguments ...any) *failure {
	return failed(kindUsage, format, arguments...)
}

// extend adds a sentence, unless it is empty, and details to an error, and keeps its kind and its own details.
func extend(err error, sentence string, details map[string]any) *failure {
	extended := &failure{cause: err, details: map[string]any{}}
	if sentence != "" {
		extended.cause = fmt.Errorf("%w. %s", err, sentence)
	}
	var known *failure
	if errors.As(err, &known) {
		extended.kind = known.kind
		maps.Copy(extended.details, known.details)
	}
	maps.Copy(extended.details, details)
	return extended
}

func kindOf(err error) errorKind {
	kind := exchange.KindOf(err)
	return errorKind{kind.Name, kind.Code, kind.Meaning}
}

// orStopped replaces the error of SQLite when a stopped command was waiting for another program.
func orStopped(ctx context.Context, err error) error {
	if ctx.Err() != nil && kindOf(err).name == kindInUse {
		return ctx.Err()
	}
	return err
}

// kindWhen is kindOf for an error that can come from stopping the command: SQLite then has an error of its own.
func kindWhen(ctx context.Context, err error) errorKind {
	kind := kindOf(err)
	if kind.name == kindSystem && ctx.Err() != nil {
		return kindOf(ctx.Err())
	}
	return kind
}

// errorDocument is how an error looks in JSON, alone or in the report of a batch.
func (p *program) errorDocument(ctx context.Context, err error) map[string]any {
	kind := exchange.KindOf(err)
	if stopped := kindWhen(ctx, err); stopped.name != kind.Name {
		kind = exchange.KindOf(ctx.Err())
	}
	document := exchange.ErrorDocument(err, kind, p.message(err))
	document["code"] = kind.Code
	return document
}

// inPlainWords replaces what the libraries say when a command is stopped.
var inPlainWords = strings.NewReplacer(context.Canceled.Error(), "the command was stopped", "sqlite3: interrupted", "the command was stopped")

// message is what an error says to people and programs. Someone can give the key in the wrong place, even with a digit missing, so
// nothing like a key that came in from there is repeated.
func (p *program) message(err error) string {
	message := inPlainWords.Replace(err.Error())
	given := []string{os.Getenv(keyFileVariable), os.Getenv(databaseVariable), os.Getenv(agentVariable), os.Getenv(accessVariable)}
	for _, argument := range p.arguments {
		given = append(given, strings.Split(strings.TrimLeft(argument, "-"), "=")...)
	}
	for _, text := range given {
		if text = strings.TrimSpace(text); looksLikeKey(text) {
			message = regexp.MustCompile("(?i)"+text).ReplaceAllString(message, "[hidden: it looks like a key]")
		}
	}
	return message
}

var aboutAsLongAsAKey = regexp.MustCompile(`^[0-9A-Za-z]{56,72}$`)

// looksLikeKey also recognises a key with some wrong, missing or added digits.
func looksLikeKey(text string) bool {
	digits := 0
	for _, r := range text {
		if strings.ContainsRune("0123456789abcdefABCDEF", r) {
			digits++
		}
	}
	return aboutAsLongAsAKey.MatchString(text) && digits*10 >= len(text)*9
}
