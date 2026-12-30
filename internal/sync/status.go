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
	// NotesToSend counts the notes that the server does not have in their current version, and NotesToHide those of them that agents
	// can still read on the server.
	NotesToSend, NotesToHide int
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
	addProblem := func(noteID, problem string, toServer bool) {
		switch {
		case problem == "":
		case len(status.Problems) == mostListed:
			status.MoreProblems++
		default:
			status.Problems = append(status.Problems, Waiting{NoteID: noteID, ToServer: toServer, Reason: problem})
		}
	}
	for _, hiding := range []bool{true, false} {
		for after := int64(0); ; {
			unsent, err := d.notes.Unsent(ctx, owner, hiding, after, notes.MaxPageSize)
			if err != nil {
				return Status{}, err
			}
			if len(unsent) == 0 {
				break
			}
			after = unsent[len(unsent)-1].Number
			status.NotesToSend += len(unsent)
			if hiding {
				status.NotesToHide += len(unsent)
			}
			for _, note := range unsent {
				addProblem(note.NoteID, note.Problem, true)
			}
		}
	}
	for after := int64(0); ; {
		wanted, err := d.notes.Wanted(ctx, owner, after, notes.MaxPageSize)
		if err != nil {
			return Status{}, err
		}
		if len(wanted) == 0 {
			break
		}
		after = wanted[len(wanted)-1].Number
		status.NotesToReceive += len(wanted)
		for _, note := range wanted {
			addProblem(note.NoteID, note.Problem, false)
		}
	}
	for after := ""; ; {
		files, err := d.notes.WantedFiles(ctx, owner, after, notes.MaxPageSize)
		if err != nil {
			return Status{}, err
		}
		if len(files) == 0 {
			break
		}
		after = files[len(files)-1]
		status.FilesToReceive += len(files)
	}
	return status, nil
}
