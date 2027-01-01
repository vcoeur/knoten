package exchange

import (
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// SyncProtocol is the version of the calls for sync, and the first number of the version of knoten. A device and a server with different ones do not sync.
const SyncProtocol = 2

// SyncServer is what a device must know of the server before it syncs. Its JSON stays as it is: version 1 needs protocol and server_id to
// tell that it does not fit.
type SyncServer struct {
	Protocol int    `json:"protocol"`
	ServerID string `json:"server_id"`
	Time     Moment `json:"time"`
	Device   string `json:"device"` // The name of the one who asks.
}

// Position is a place in the changes of the server, as one text: the number, a hyphen and the mark. It is "0" before the first change.
type Position notes.Position

const beforeFirstChange = "0"

var positionPattern = regexp.MustCompile(`^([1-9][0-9]*)-([0-9a-f]{16})$`)

// MarshalText writes the position.
func (p Position) MarshalText() ([]byte, error) {
	if p == (Position{}) {
		return []byte(beforeFirstChange), nil
	}
	return fmt.Appendf(nil, "%d-%s", p.Number, p.Mark), nil
}

// UnmarshalText refuses every text that MarshalText does not write.
func (p *Position) UnmarshalText(text []byte) error {
	if string(text) == beforeFirstChange {
		*p = Position{}
		return nil
	}
	parts := positionPattern.FindStringSubmatch(string(text))
	if parts == nil {
		return fmt.Errorf("a position must be 0, or a number, a hyphen and 16 hexadecimal digits")
	}
	number, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return fmt.Errorf("the number of a position is too high")
	}
	*p = Position{number, parts[2]}
	return nil
}

// SyncChanges is a page of the notes that changed on the server.
type SyncChanges struct {
	Data   []SyncChange `json:"data"`
	Last   Position     `json:"last"` // Where the next page starts.
	Newest Position     `json:"newest"`
	More   bool         `json:"more"`
}

// SyncChange is a note with the revision that it has after its latest change.
type SyncChange struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Number   int64  `json:"number"` // Of the change.
}

// NewSyncChanges describes a page of changes.
func NewSyncChanges(list notes.ChangeList) SyncChanges {
	return SyncChanges{Last: Position(list.Last), Newest: Position(list.Newest), More: list.More,
		Data: ListOf(list.Notes, func(changed notes.ChangedNote) SyncChange {
			return SyncChange{changed.NoteID, changed.RevisionID, changed.Number}
		}).Data}
}

// SyncRevision is a revision with everything that its hash covers. The dates and the properties are written as in the hash, so that
// no program changes them on the way.
type SyncRevision struct {
	ID           string   `json:"id"` // Of the note, as everywhere.
	Revision     string   `json:"revision"`
	Parent       *string  `json:"parent"`        // Nil for the first revision.
	SecondParent *string  `json:"second_parent"` // Nil except for a merge.
	Created      int64    `json:"created_ms"`    // Since 1970.
	NoteCreated  int64    `json:"note_created_ms"`
	Author       string   `json:"author"`
	Title        string   `json:"title"`
	Kind         string   `json:"kind"`
	Body         string   `json:"body"`
	Properties   string   `json:"properties"` // The JSON text.
	Hidden       bool     `json:"hidden"`
	Deleted      bool     `json:"deleted"`
	Aliases      []string `json:"aliases"`
	Hash         []byte   `json:"hash"` // In Base64.
}

// NewSyncRevision describes a revision for the other side.
func NewSyncRevision(revision notes.SharedRevision) SyncRevision {
	content := revision.Content
	return SyncRevision{ID: revision.NoteID, Revision: revision.ID, Parent: NilIfEmpty(revision.ParentID), SecondParent: NilIfEmpty(revision.SecondParentID),
		Created: revision.Created.UnixMilli(), NoteCreated: revision.NoteCreated.UnixMilli(), Author: revision.Author,
		Title: content.Title, Kind: content.Kind, Body: content.Body, Properties: content.Properties.String(),
		Hidden: revision.Hidden, Deleted: revision.Deleted, Aliases: append([]string{}, content.Aliases...), Hash: revision.Hash}
}

// Shared returns the revision for Notebook.Receive, which checks it. The error is ErrBadRevision if the properties cannot be read, and
// also ErrTooLong if they are too long to try. Receive refuses what comes with an error, so that nothing of the note waits any more.
func (r SyncRevision) Shared() (notes.SharedRevision, error) {
	properties, err := r.readProperties()
	if err != nil {
		return notes.SharedRevision{ID: r.Revision, NoteID: r.ID}, fmt.Errorf("%w: revision %q: %w", notes.ErrBadRevision, notes.Shorten(r.Revision), err)
	}
	return notes.SharedRevision{ID: r.Revision, NoteID: r.ID, ParentID: textOrEmpty(r.Parent), SecondParentID: textOrEmpty(r.SecondParent),
		Created: time.UnixMilli(r.Created).UTC(), NoteCreated: time.UnixMilli(r.NoteCreated).UTC(), Author: r.Author, Hash: r.Hash,
		Content: notes.Content{Title: r.Title, Kind: r.Kind, Body: r.Body, Aliases: r.Aliases, Properties: properties}, Hidden: r.Hidden, Deleted: r.Deleted}, nil
}

// readProperties looks at the size first, because reading short values needs many times their size in memory.
func (r SyncRevision) readProperties() (notes.Properties, error) {
	if len(r.Properties) > notes.MaxDetailsSize {
		return notes.Properties{}, fmt.Errorf("%w: its properties have %d bytes, and the most is %d", notes.ErrTooLong, len(r.Properties), notes.MaxDetailsSize)
	}
	return notes.ParseProperties([]byte(r.Properties))
}

func textOrEmpty(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// SyncReadRequest asks for what a device lacks of some notes. Proof is a pointer, so that leaving it out is noticed.
type SyncReadRequest struct {
	Proof *Position      `json:"proof"`
	Notes []SyncReadNote `json:"notes"`
}

// SyncReadNote names a note, and what the device has of it: see Notebook.RevisionsAfter.
type SyncReadNote struct {
	ID    string   `json:"id"`
	Have  []string `json:"have"`
	After string   `json:"after"`
}

// NoteFailure is what went wrong with one note of a request. Both fields are nil if nothing did.
type NoteFailure struct {
	Error   *string `json:"error"` // The name of a kind.
	Message *string `json:"message"`
}

// NewNoteFailure describes an error with one note.
func NewNoteFailure(kind ErrorKind, message string) NoteFailure {
	return NoteFailure{&kind.Name, &message}
}

// SyncPart is a part of the revisions that a device lacks of one note.
type SyncPart struct {
	ID        string         `json:"id"`
	Head      *string        `json:"head"` // The current revision. Nil after an error.
	Revisions []SyncRevision `json:"revisions"`
	More      bool           `json:"more"`
	Newest    Position       `json:"newest"`
	NoteFailure
}

// NewSyncPart describes a part.
func NewSyncPart(noteID string, part notes.RevisionPart) SyncPart {
	return SyncPart{ID: noteID, Head: NilIfEmpty(part.Head), Revisions: ListOf(part.Revisions, NewSyncRevision).Data, More: part.More, Newest: Position(part.Newest)}
}

// SyncPushRequest brings revisions to the server, and says which of them become the current ones of their notes.
type SyncPushRequest struct {
	Proof     *Position      `json:"proof"`
	Revisions []SyncRevision `json:"revisions"`
	Accept    []SyncAccept   `json:"accept"`
}

// LongFields is for CheckShape.
func (SyncPushRequest) LongFields() LongFields {
	return LongFields{Level: 3, Most: map[string]int{"body": notes.MaxBodySize, "properties": notes.MaxDetailsSize}}
}

// SyncAccept names a revision that shall become the current one of its note.
type SyncAccept struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

// SyncPushed is what became of a note that was sent.
type SyncPushed struct {
	ID       string    `json:"id"`
	Accepted bool      `json:"accepted"` // False without an error if its revisions wait for the rest.
	Newest   *Position `json:"newest"`   // Nil unless it was accepted.
	NoteFailure
}

// SyncResults has one result for each note of a request.
type SyncResults[T any] struct {
	Data []T `json:"data"`
}

// SyncMissingRequest asks which files the server lacks.
type SyncMissingRequest struct {
	Hashes []string `json:"hashes"`
}

// SyncMissing are the files that the server lacks.
type SyncMissing struct {
	Data    []string `json:"data"`
	MaxSize int64    `json:"max_size"` // The server takes no larger file.
}

// SyncFile describes a file. On its way in either direction it is one line of JSON, and the content follows directly after the line.
type SyncFile struct {
	Hash           string  `json:"hash"`
	Size           int64   `json:"size"`
	Name           string  `json:"name"`
	MediaType      string  `json:"media_type"`
	AgentName      *string `json:"agent_name"` // Both are nil if no agent ever uploaded it.
	AgentMediaType *string `json:"agent_media_type"`
}

// NewSyncFile describes a file for the other side.
func NewSyncFile(file notes.SharedFile) SyncFile {
	return SyncFile{file.Hash, file.Size, file.Name, file.MediaType, NilIfEmpty(file.AgentName), NilIfEmpty(file.AgentMediaType)}
}

// Shared returns the file for Notebook.ReceiveFile, which checks it.
func (f SyncFile) Shared() notes.SharedFile {
	return notes.SharedFile{Attachment: notes.Attachment{Hash: f.Hash, Name: f.Name, MediaType: f.MediaType, Size: f.Size},
		AgentName: textOrEmpty(f.AgentName), AgentMediaType: textOrEmpty(f.AgentMediaType)}
}
