package exchange

import (
	"context"
	"errors"
	"io/fs"
	"net/http"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/turns"
)

// ErrBadOptions means that the server cannot start with the options that were given.
var ErrBadOptions = errors.New("the server cannot start like this")

// Kinds of errors that no cause tells: a Failure names them.
const (
	KindUsage            = "usage"
	KindAmbiguous        = "ambiguous"
	KindInvalid          = "invalid"
	KindOverLimit        = "over_limit"
	KindForbidden        = "forbidden"
	KindNotFound         = "not_found"
	KindOldAddress       = "old_address"
	KindConfirmation     = "confirmation_needed"
	KindKey              = "key"
	KindFile             = "file"
	KindExists           = "exists"
	KindInUse            = "in_use"
	KindStopped          = "stopped"
	KindSystem           = "system"
	KindUnauthorized     = "unauthorized"
	KindTooManyAttempts  = "too_many_attempts"
	KindDiskFull         = "disk_full"
	KindNotConnected     = "not_connected"
	KindAlreadyConnected = "already_connected"
	KindWrongServer      = "wrong_server"
	KindServerFailed     = "server_failed"
	KindUnreachable      = "unreachable"
)

// ErrorKind is a sort of failure that a program can tell from the others.
type ErrorKind struct {
	Name string
	// Code is the exit code of the command line: 1 if the request can be corrected, 2 if something is wrong with the system. It
	// is 0 for an error that only the server makes.
	Code int
	// Status is the one of HTTP.
	Status  int
	Meaning string
	causes  []error
}

// ErrorKinds is in the order in which the causes are looked for. The last one is for everything else.
var ErrorKinds = []ErrorKind{
	{KindUsage, 1, http.StatusBadRequest, "the command line or an environment variable is wrong", []error{ErrBadOptions}},
	{KindUnauthorized, 1, http.StatusUnauthorized, "a login or a token is needed, or the one given is not accepted, or a pairing code is not", []error{access.ErrDenied}},
	{KindTooManyAttempts, 2, http.StatusTooManyRequests, "too many wrong passwords, tokens or codes: wait for the seconds in Retry-After", nil},
	{KindNotConnected, 1, http.StatusConflict, "this database is not connected to a server: `knoten connect` does that", nil},
	{KindAlreadyConnected, 1, http.StatusConflict, "this database is connected to a server already: `knoten disconnect` ends that", nil},
	{KindWrongServer, 1, http.StatusBadGateway, "this database cannot sync with what is at the address of the server: another server, another version of sync, the same database, or a redirect", nil},
	{KindServerFailed, 2, http.StatusBadGateway, "the server refused or failed: the message has its status and its error", nil},
	{KindUnreachable, 2, http.StatusBadGateway, "the server cannot be reached, or the connection broke: try again later", nil},
	// Before not_found, which it is too.
	{"content_missing", 1, http.StatusNotFound, "a note names the attachment, but its content is not here: another device may still send it", []error{notes.ErrContentMissing}},
	{KindNotFound, 1, http.StatusNotFound, "there is no such note, revision or attachment", []error{notes.ErrNotFound}},
	{KindOldAddress, 0, http.StatusGone, "the address belongs to knoten 1: the calls are at /api/v2 now", nil},
	{KindAmbiguous, 1, http.StatusConflict, "several notes in the trash have this name: use an id", nil},
	{"conflict", 1, http.StatusConflict, "the note has changed since the revision given with --from", []error{notes.ErrConflict}},
	{"title_taken", 1, http.StatusConflict, "another note has this title", []error{notes.ErrTitleTaken}},
	{"in_trash", 1, http.StatusConflict, "the note must be restored first", []error{notes.ErrInTrash}},
	{"not_in_trash", 1, http.StatusConflict, "only a note in the trash can be restored or purged", []error{notes.ErrNotInTrash}},
	{KindOverLimit, 1, http.StatusRequestEntityTooLarge, "a note or a name is larger than allowed", []error{notes.ErrTooLong}},
	// Before invalid, because what is wrong with a revision is often a title or a kind.
	{"bad_revision", 0, http.StatusBadRequest, "a revision from a device breaks a rule, so it will never be accepted", []error{notes.ErrBadRevision}},
	{"unknown_position", 0, http.StatusConflict, "the server does not know this place in its changes: it was restored from a backup, so everything must be compared", []error{notes.ErrUnknownPosition}},
	{"missing_parent", 0, http.StatusConflict, "an earlier revision of the note is missing on the server, so everything must be compared", []error{notes.ErrMissingParent}},
	{"outdated", 0, http.StatusConflict, "the note has changed on the server: get its new version and merge first", []error{notes.ErrOutdated}},
	{"changed_meanwhile", 0, http.StatusConflict, "the note was changed on the server all the time: try again in the next round", []error{notes.ErrChangedMeanwhile}},
	{"waiting_full", 0, http.StatusConflict, "too many revisions of other notes wait on the server for the rest of their notes: finish those, or try again later", []error{notes.ErrWaitingFull}},
	{"bad_changes", 2, http.StatusBadGateway, "a device got an answer that cannot come from a knoten server that works", []error{notes.ErrBadChanges}},
	{KindDiskFull, 2, http.StatusInsufficientStorage, "the disk of the server has too little free space", nil},
	{KindInvalid, 1, http.StatusBadRequest, "a title, a kind, a text, properties or a file name cannot be used, or the note does not fit the schema, or the schema is wrong: see problems",
		[]error{notes.ErrBadTitle, notes.ErrBadKind, notes.ErrBadText, notes.ErrBadProperties, notes.ErrBadAttachment, notes.ErrBadID,
			notes.ErrIncomplete, notes.ErrNothingToCapture, notes.ErrBreaksRules, notes.ErrNoTodayType, access.ErrBadPassword, access.ErrBadToken, access.ErrBadDeviceName, access.ErrBadPairingCode, access.ErrBadAddress}},
	{KindForbidden, 1, http.StatusForbidden, "this agent may not do that", []error{notes.ErrForbidden, notes.ErrNoViewer}},
	{KindConfirmation, 1, http.StatusBadRequest, "the command must be confirmed, for example with --yes", nil},
	{"restore_interrupted", 2, http.StatusServiceUnavailable, "a restore was stopped halfway: the message says how to go on", []error{store.ErrRestoreInterrupted}},
	{"no_database", 1, http.StatusServiceUnavailable, "there is no database at this place: `knoten init` creates one", []error{store.ErrMissing}},
	{KindKey, 1, http.StatusServiceUnavailable, "the encryption key is missing, wrong or badly protected",
		[]error{store.ErrKeyNeeded, store.ErrWrongKey, store.ErrMalformedKey, store.ErrKeyFileExposed, store.ErrKeyFileUnusable, store.ErrNotEncrypted}},
	{"not_a_database", 1, http.StatusServiceUnavailable, "the file is not a knoten database", []error{store.ErrNotKnoten}},
	{KindExists, 1, http.StatusConflict, "the file already exists, and knoten does not replace it",
		[]error{store.ErrDestinationExists, fs.ErrExist, access.ErrNameTaken, access.ErrDeviceNameTaken}},
	{"newer_version", 2, http.StatusServiceUnavailable, "a newer version of knoten has changed the database", []error{store.ErrNewerVersion}},
	{"too_slow", 1, http.StatusServiceUnavailable, "finding the answer takes too long: ask for less, for example a smaller depth", []error{notes.ErrTooSlow}},
	{KindInUse, 2, http.StatusServiceUnavailable, "another program uses the database: try again in a moment",
		[]error{store.ErrInUse, store.ErrLocked, store.ErrServed, turns.ErrBusy}},
	{"damaged", 2, http.StatusInternalServerError, "the database or an attachment is damaged", []error{store.ErrDamaged}},
	{KindStopped, 2, http.StatusServiceUnavailable, "the command was stopped before its end", []error{context.Canceled}},
	{KindFile, 1, http.StatusInternalServerError, "a file or a folder cannot be read or written",
		[]error{fs.ErrNotExist, fs.ErrPermission}},
	{KindSystem, 2, http.StatusInternalServerError, "anything else", nil},
}

// Failure is an error that names its kind, or that has more to tell a program.
type Failure interface {
	error
	// FailureKind is empty if the cause tells the kind.
	FailureKind() string
	// FailureDetails are more fields for the JSON document.
	FailureDetails() map[string]any
}

// KindOf returns the kind of an error.
func KindOf(err error) ErrorKind {
	var known Failure
	if errors.As(err, &known) {
		for _, kind := range ErrorKinds {
			if known.FailureKind() == kind.Name {
				return kind
			}
		}
	}
	for _, kind := range ErrorKinds {
		for _, cause := range kind.causes {
			if errors.Is(err, cause) {
				return kind
			}
		}
	}
	return ErrorKinds[len(ErrorKinds)-1]
}

// ErrorDocument is how an error looks in JSON. The message can be another one than that of the error.
func ErrorDocument(err error, kind ErrorKind, message string) map[string]any {
	document := map[string]any{}
	var conflict *notes.ConflictError
	if errors.As(err, &conflict) {
		document["id"], document["current_revision"] = conflict.Current.ID, conflict.Current.RevisionID
	}
	var taken *notes.TitleTakenError
	if errors.As(err, &taken) {
		document["taken_by"] = taken.HolderID
	}
	var broken *notes.BrokenRulesError
	if errors.As(err, &broken) {
		document["problems"] = BrokenRules(broken.Problems)
	}
	var known Failure
	if errors.As(err, &known) {
		for name, value := range known.FailureDetails() {
			document[name] = value
		}
	}
	document["error"], document["message"] = kind.Name, message
	return document
}

// BrokenRule is one thing in a note, or in a schema, that the rules do not allow.
type BrokenRule struct {
	Property string `json:"property"`
	Reason   string `json:"reason"`
	Value    string `json:"value"`   // As written. Empty if something is missing.
	Message  string `json:"message"` // All of it as a sentence.
}

// BrokenRules describes what is wrong with a note or with a schema.
func BrokenRules(problems []notes.BrokenRule) []BrokenRule {
	described := []BrokenRule{}
	for _, problem := range problems {
		described = append(described, BrokenRule{problem.Property, problem.Reason, problem.Value, problem.String()})
	}
	return described
}
