package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

const (
	exitUserError   = 1
	exitSystemError = 2
)

const (
	kindUsage        = "usage"
	kindAmbiguous    = "ambiguous"
	kindConfirmation = "confirmation_needed"
	kindUnavailable  = "unavailable"
	kindKey          = "key"
	kindFile         = "file"
	kindExists       = "exists"
	kindInUse        = "in_use"
	kindStopped      = "stopped"
	kindSystem       = "system"
)

// errorKind is a sort of failure that a program can tell from the others.
type errorKind struct {
	name    string
	code    int
	meaning string
	causes  []error
}

// errorKinds is in the order in which the causes are looked for.
var errorKinds = []errorKind{
	{kindUsage, exitUserError, "the command line or an environment variable is wrong", nil},
	{"not_found", exitUserError, "there is no such note, revision or attachment", []error{notes.ErrNotFound}},
	{kindAmbiguous, exitUserError, "several notes in the trash have this name: use an id", nil},
	{"conflict", exitUserError, "the note has changed since the revision given with --from", []error{notes.ErrConflict}},
	{"title_taken", exitUserError, "another note has this title", []error{notes.ErrTitleTaken}},
	{"in_trash", exitUserError, "the note must be restored first", []error{notes.ErrInTrash}},
	{"not_in_trash", exitUserError, "only a note in the trash can be restored or purged", []error{notes.ErrNotInTrash}},
	{"over_limit", exitUserError, "a note or a name is larger than allowed", []error{notes.ErrTooLong}},
	{"invalid", exitUserError, "a title, a kind, a text, properties or a file name cannot be used",
		[]error{notes.ErrBadTitle, notes.ErrBadKind, notes.ErrBadText, notes.ErrBadProperties, notes.ErrBadAttachment}},
	{"forbidden", exitUserError, "this agent may not do that", []error{notes.ErrForbidden, notes.ErrNoViewer}},
	{kindConfirmation, exitUserError, "the command must be confirmed, for example with --yes", nil},
	{kindUnavailable, exitUserError, "a command of the Python version that this one does not have", nil},
	{"restore_interrupted", exitSystemError, "a restore was stopped halfway: the message says how to go on", []error{store.ErrRestoreInterrupted}},
	{"no_database", exitUserError, "there is no database at this place: `knoten init` creates one", []error{store.ErrMissing}},
	{kindKey, exitUserError, "the encryption key is missing, wrong or badly protected",
		[]error{store.ErrKeyNeeded, store.ErrWrongKey, store.ErrMalformedKey, store.ErrKeyFileExposed, store.ErrKeyFileUnusable, store.ErrNotEncrypted}},
	{"not_a_database", exitUserError, "the file is not a knoten database", []error{store.ErrNotKnoten}},
	{kindExists, exitUserError, "the file already exists, and knoten does not replace it", []error{store.ErrDestinationExists, fs.ErrExist}},
	{"newer_version", exitSystemError, "a newer version of knoten has changed the database", []error{store.ErrNewerVersion}},
	{kindInUse, exitSystemError, "another program uses the database: try again in a moment", []error{store.ErrInUse, store.ErrLocked}},
	{"damaged", exitSystemError, "the database or an attachment is damaged", []error{store.ErrDamaged}},
	{kindStopped, exitSystemError, "the command was stopped before its end", []error{context.Canceled}},
	{kindFile, exitUserError, "a file or a folder cannot be read or written", []error{fs.ErrNotExist, fs.ErrPermission, store.ErrNotPythonIndex, store.ErrPythonIndexVersion}},
	{kindSystem, exitSystemError, "anything else", nil},
}

// errorFields tells what the fields mean that only some errors have.
var errorFields = map[string]string{
	"id":               "the note that has changed",
	"current_revision": "the revision that the note has now",
	"taken_by":         "the id of the note that has the title",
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
	var known *failure
	errors.As(err, &known)
	for _, kind := range errorKinds {
		if known != nil && known.kind == kind.name {
			return kind
		}
	}
	for _, kind := range errorKinds {
		for _, cause := range kind.causes {
			if errors.Is(err, cause) {
				return kind
			}
		}
	}
	return errorKinds[len(errorKinds)-1]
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
	document := map[string]any{}
	var conflict *notes.ConflictError
	if errors.As(err, &conflict) {
		document["id"], document["current_revision"] = conflict.Current.ID, conflict.Current.RevisionID
	}
	var taken *notes.TitleTakenError
	if errors.As(err, &taken) {
		document["taken_by"] = taken.HolderID
	}
	var known *failure
	if errors.As(err, &known) {
		for name, value := range known.details {
			document[name] = value
		}
	}
	kind := kindWhen(ctx, err)
	document["error"], document["message"], document["code"] = kind.name, p.message(err), kind.code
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
