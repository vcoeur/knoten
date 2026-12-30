package sync

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// mostFileFailures is after how many files in a row without a usable answer a round stops to send or fetch files.
const mostFileFailures = 2

var errNoSpace = errors.New("this device has too little free space for the file")

func fileKey(contentHash string) string { return "file " + contentHash }

// fileTrouble decides what an error with one file means for the other files. isFatal ends the round, and stop only the work on
// files: a file that cannot be sent or fetched stops no note.
func (r *round) fileTrouble(err error, failures *int) (isFatal, stop bool) {
	var refused *ServerError
	hasAnswer := errors.As(err, &refused) && !errors.Is(err, ErrRedirected)
	switch {
	case r.ctx.Err() != nil, errors.Is(err, ErrDeviceRemoved):
		return true, true
	case errors.Is(err, errNoSpace), isKind(err, exchange.KindDiskFull):
		r.later = true
		return false, true
	case hasAnswer && (refused.Kind == exchange.KindOverLimit || refused.Kind == exchange.KindInvalid || refused.Kind == "damaged"):
		*failures = 0 // The server will say the same of this file in each round.
		return false, false
	case hasAnswer && refused.Kind != "" && refused.Kind != exchange.KindInUse && refused.Kind != exchange.KindStopped:
		*failures = 0 // Such as a file that came too slowly: waiting longer can help.
		r.later = true
		return false, false
	}
	// The server is busy or stops, or the line is broken. The next file would likely fail too.
	r.later = true
	*failures++
	return false, *failures >= mostFileFailures
}

// askMissing asks which of some files the server lacks.
func (r *round) askMissing(hashes []string) (missing exchange.SyncMissing, isMissing map[string]bool, err error) {
	request := exchange.SyncMissingRequest{Hashes: hashes}
	missing, err = ask[exchange.SyncMissing](r.ctx, r.server, http.MethodPost, "/api/v1/sync/files/missing", request, listAnswer)
	if err != nil {
		return missing, nil, err
	}
	isAsked, isMissing := map[string]bool{}, map[string]bool{}
	for _, contentHash := range hashes {
		isAsked[contentHash] = true
	}
	for _, contentHash := range missing.Data {
		if !isAsked[contentHash] || isMissing[contentHash] {
			return missing, nil, fmt.Errorf("%w: it lacks files that were not asked for", ErrBadAnswer)
		}
		isMissing[contentHash] = true
	}
	return missing, isMissing, nil
}

// sendFiles sends the files that the server lacks, of the notes that changed since every file had arrived. A file that cannot be sent
// stops no note, so the only errors are those that end the round.
func (r *round) sendFiles() error {
	now := r.now()
	if now.Sub(r.allFilesAsked) >= refusalLasts { // The server can lose files, and a file can be stored here after its note was sent.
		r.filesSentUntil = 0
	}
	changedAfter, newest, haveAllArrived, failures := r.filesSentUntil, int64(0), true, 0
	for after := ""; ; {
		page, err := r.notes.FilesToSend(r.ctx, notes.Owner(), changedAfter, after, mostFiles)
		if err != nil {
			return r.local(err)
		}
		if after == "" {
			newest = page.Newest
		}
		if len(page.Hashes) == 0 {
			break
		}
		after = page.Hashes[len(page.Hashes)-1]
		missing, _, err := r.askMissing(page.Hashes)
		if err != nil {
			if isFatal, _ := r.fileTrouble(err, &failures); isFatal {
				return err
			}
			return nil
		}
		for _, contentHash := range missing.Data {
			hasArrived, err := r.sendFile(contentHash, missing.MaxSize)
			haveAllArrived = haveAllArrived && hasArrived
			if err == nil {
				failures = 0
				continue
			}
			if isFatal, stop := r.fileTrouble(err, &failures); isFatal {
				return err
			} else if stop {
				return nil
			}
		}
	}
	if haveAllArrived {
		if r.filesSentUntil = newest; changedAfter == 0 {
			r.allFilesAsked = now
		}
	}
	return nil
}

// sendFile sends one file. What is wrong with the file is recorded. The error is what the server or the line did, for fileTrouble.
func (r *round) sendFile(contentHash string, maxSize int64) (hasArrived bool, err error) {
	owner := notes.Owner()
	waiting := Waiting{FileHash: contentHash, ToServer: true}
	leave := func(kind, reason string) (bool, error) {
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = kind, reason, true
		r.wait(waiting)
		return false, nil
	}
	if r.isLeftAlone(fileKey(contentHash)) {
		return leave("", "the file was refused less than a day ago")
	}
	file, err := r.notes.SharedFile(r.ctx, owner, contentHash)
	switch {
	case r.ctx.Err() != nil:
		return false, r.ctx.Err()
	case errors.Is(err, notes.ErrNotFound): // Removed since it was listed.
		return true, nil
	case err != nil:
		return leave(kindOf(err), err.Error())
	case file.Size > maxSize:
		return leave(exchange.KindOverLimit, fmt.Sprintf("the file has %d bytes, and the server takes at most %d: its owner can start it with a higher limit", file.Size, maxSize))
	}
	readErr, err := r.server.sendFile(r.ctx, file, func(content io.Writer) error {
		_, err := r.notes.ReadAttachment(r.ctx, owner, contentHash, content)
		return err
	})
	switch {
	case r.ctx.Err() != nil:
		return false, r.ctx.Err()
	case readErr != nil: // The content cannot be read here, so the server got a part of it at most.
		r.leftAlone[fileKey(contentHash)] = r.now().Add(refusalLasts)
		return leave(kindOf(readErr), readErr.Error())
	case err == nil:
		r.result.FilesSent++
		return true, nil
	}
	waiting.Kind, waiting.Reason = kindOf(err), forOwnerOf(err).Error()
	if isKind(err, exchange.KindOverLimit) || isKind(err, exchange.KindInvalid) {
		waiting.NeedsOwner = true
		r.leftAlone[fileKey(contentHash)] = r.now().Add(refusalLasts)
	}
	r.wait(waiting)
	return false, err
}

// fetchFiles gets the files that notes name and that this device lacks, if the server has them.
func (r *round) fetchFiles() error {
	failures := 0
	for after := ""; ; {
		wanted, err := r.notes.WantedFiles(r.ctx, notes.Owner(), after, mostFiles)
		if err != nil {
			return r.local(err)
		}
		if len(wanted) == 0 {
			return nil
		}
		after = wanted[len(wanted)-1]
		_, isMissing, err := r.askMissing(wanted)
		if err != nil {
			return err // Nothing follows that could go on without the server.
		}
		for _, contentHash := range wanted {
			if isMissing[contentHash] { // A text can name a file that nobody has.
				continue
			}
			if r.isLeftAlone(fileKey(contentHash)) {
				r.wait(Waiting{FileHash: contentHash, Kind: "damaged", Reason: "the file came damaged less than a day ago", NeedsOwner: true})
				continue
			}
			err := r.fetchFile(contentHash)
			if err == nil {
				failures = 0
				continue
			}
			var failed *DatabaseError
			if isFatal, stop := r.fileTrouble(err, &failures); isFatal || errors.As(err, &failed) {
				return err
			} else if stop {
				return nil
			}
		}
	}
}

// fetchFile gets one file. What is wrong with the file is recorded, and the error is for fileTrouble.
func (r *round) fetchFile(contentHash string) error {
	err := r.server.fetchFile(r.ctx, contentHash, func(described exchange.SyncFile, content io.Reader) error {
		file := described.Shared()
		if file.Hash != contentHash {
			return fmt.Errorf("%w: it sends another file than the one that was asked for", ErrBadAnswer)
		}
		// The server says how large the file is, so it could fill the disk.
		free, err := r.store.FreeSpace()
		if err == nil && (file.Size < 0 || uint64(file.Size) > free || free-uint64(file.Size) < r.freeSpace) {
			return errNoSpace
		}
		_, err = r.notes.ReceiveFile(r.ctx, notes.Owner(), file, content)
		return err
	})
	waiting := Waiting{FileHash: contentHash}
	if errors.Is(err, notes.ErrIncomplete) { // The core has its own word for a connection that was cut.
		err = fmt.Errorf("%w: a file ended too early", ErrUnreachable)
	}
	switch {
	case err == nil:
		r.result.FilesReceived++
		return nil
	case r.ctx.Err() != nil:
		return r.ctx.Err()
	case errors.Is(err, ErrDeviceRemoved):
		return err
	case isKind(err, exchange.KindNotFound), isKind(err, "content_missing"): // The server has lost it since it was asked.
		return nil
	case errors.Is(err, errNoSpace):
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = exchange.KindDiskFull, errNoSpace.Error(), true
	case errors.Is(err, ErrUnreachable), errors.Is(err, ErrBadAnswer), errors.As(err, new(*ServerError)):
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = kindOf(err), forOwnerOf(err).Error(), isKind(err, "damaged")
	case errors.Is(err, notes.ErrBadAttachment), errors.Is(err, notes.ErrTooLong), errors.Is(err, store.ErrDamaged):
		// What came does not match its hash, or its names cannot be used here. Nothing of it is kept, and the same would come again.
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = "damaged", err.Error(), true
		r.leftAlone[fileKey(contentHash)] = r.now().Add(refusalLasts)
		err = &ServerError{Status: http.StatusOK, Kind: "damaged", cause: store.ErrDamaged} // As if the server had said so.
	default:
		return r.local(err)
	}
	r.wait(waiting)
	return err
}
