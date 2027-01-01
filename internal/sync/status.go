package sync

import (
	"context"
	"errors"

	"github.com/vcoeur/knoten/internal/notes"
)

// Status is what a device knows about its sync without asking the server.
type Status struct {
	// Connection is the server, or nil if the database is not connected.
	Connection *Connection
	// HasSynced is false until a round has read changes of the server, and again after everything had to be compared.
	HasSynced bool
	// NotesToSend counts the notes that the server does not have in their current version. The schema counts as one
	// once the owner has changed it.
	NotesToSend int
	// NotesToHide counts the notes that are hidden here and that agents can perhaps still read on the server, also those that must be
	// received first. It counts too many rather than too few, and is 0 once every note went across.
	NotesToHide int
	// NotesToReceive counts the notes that the server has in a version that is not here yet.
	NotesToReceive int
	// FilesToReceive counts the files that notes name and that are not here. A text can name a file that nobody has.
	FilesToReceive int
	// Problems are the notes that the last try left with a problem, and MoreProblems counts those that the list leaves out. What is
	// wrong with a file is only in the Result of a round.
	Problems     []Waiting
	MoreProblems int
}

// Status tells what waits on this device, from its database and the file with the connection. It asks nothing of the server. It works
// while a round runs. Its errors are ErrBadConnection, and those of internal/notes as they are, which can name a note.
func (d *Device) Status(ctx context.Context) (Status, error) {
	var status Status
	connection, err := d.Connection()
	if err == nil {
		status.Connection = &connection
	} else if !errors.Is(err, ErrNotConnected) {
		return Status{}, err
	}
	owner := notes.Owner()
	state, err := d.notes.SyncState(ctx, owner)
	if err != nil {
		return Status{}, err
	}
	status.HasSynced = state != notes.SyncState{}
	unsynced, err := d.notes.Unsynced(ctx, owner, mostListed)
	if err != nil {
		return Status{}, err
	}
	status.NotesToSend, status.NotesToHide = unsynced.NotesToSend, unsynced.NotesToHide
	status.NotesToReceive, status.FilesToReceive = unsynced.NotesToReceive, unsynced.FilesToReceive
	for _, problem := range unsynced.Problems {
		status.Problems = append(status.Problems, Waiting{NoteID: problem.NoteID, ToServer: problem.ToServer, Reason: problem.Reason})
	}
	status.MoreProblems = unsynced.MoreProblems
	return status, nil
}
