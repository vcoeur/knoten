package sync

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// mostFileFailures is after how many files in a row without a usable answer a round stops to send or fetch files.
const mostFileFailures = 2

// tookAndLacks is what the owner reads of a file that was sent and is missing again.
const tookAndLacks = "the server took the file, and then said that it lacks it"

var errNoSpace = errors.New("this device has too little free space for the file")

func sendFileKey(contentHash string) string { return "send file " + contentHash }

func fetchFileKey(contentHash string) string { return "fetch file " + contentHash }

// fileWork is how the files of one round go in one direction.
type fileWork struct {
	failures int // In a row, without a usable answer.
	// stopped is what is told of the file after which no other one is tried in this round, or nil.
	stopped *Waiting
	// until is when no other file begins in this round. The first one sets it, so each round tries at least one.
	until time.Time
	// isCut tells that files were left for the next round, because the time was over.
	isCut bool
}

// hasTime tells whether another file may begin in this round. If not, another round follows at once and goes on with the files, after
// everything else had its turn.
func (r *round) hasTime(work *fileWork) bool {
	if work.until.IsZero() {
		work.until = r.now().Add(r.fileTime)
		return true
	}
	if !work.isCut && r.now().Before(work.until) {
		return true
	}
	work.isCut = true
	r.result.Again, r.result.filesLeft = true, true
	return false
}

// endsRound tells whether an error of the work on files is about more than files, which stop no note.
func (r *round) endsRound(err error) bool {
	return r.ctx.Err() != nil || errors.Is(err, ErrDeviceRemoved)
}

// fileTrouble decides what an error with one file means for the others in this round. The file has its own pause already.
func (w *fileWork) fileTrouble(err error, waiting Waiting) {
	var refused *ServerError
	switch {
	case errors.Is(err, errNoSpace), isKind(err, exchange.KindDiskFull):
		w.stopped = &waiting
		return
	case errors.As(err, &refused) && (refused.Status == http.StatusRequestEntityTooLarge || // Also from a proxy, which names no kind.
		refused.Kind != "" && refused.Kind != exchange.KindInUse && refused.Kind != exchange.KindStopped):
		w.failures = 0 // This is about the one file, such as one that came too slowly.
		return
	}
	// The server is busy or stops, or the line is broken. The next file would likely fail too.
	if w.failures++; w.failures >= mostFileFailures {
		w.stopped = &waiting
	}
}

// skipStopped tells whether no more files are tried in this round, and lists the file as waiting for the same reason then. So the
// result names every file that waits, however early the work stopped.
func (r *round) skipStopped(work *fileWork, contentHash string) bool {
	if work.stopped == nil {
		return false
	}
	waiting := *work.stopped
	waiting.FileHash = contentHash
	r.wait(waiting)
	return true
}

// postpone leaves a file alone after err, longer each time that it fails in a row. So a large file does not use the line in every round.
func (r *round) postpone(key string, waiting Waiting, err error) {
	r.leaveAlone(key, waiting, pauseAfter(r.leftAlone[key].tries+1, longestPause, err))
}

// distrust gives a file a pause although nothing failed, because only a later answer of the server tells what became of it. If isWaiting is
// not set, the file is listed only if a later round finds it missing.
func (r *round) distrust(key string, waiting Waiting, isWaiting bool) {
	tries := r.leftAlone[key].tries + 1
	r.leftAlone[key] = leftAlone{r.now().Add(pauseAfter(tries, longestPause, nil)), tries, waiting}
	if isWaiting {
		r.wait(waiting)
	}
}

// waitForAnswer lists files as waiting because the server did not say which of them it lacks. The next round asks again, and no note
// waits for that.
func (r *round) waitForAnswer(hashes []string, toServer bool, err error) {
	for _, contentHash := range hashes {
		r.wait(Waiting{FileHash: contentHash, ToServer: toServer, Kind: kindOf(err), Reason: forOwnerOf(err).Error()})
	}
}

// fewestTriesFirst keeps files that fail again and again from taking the turn of those behind them.
func (r *round) fewestTriesFirst(hashes []string, key func(contentHash string) string) {
	slices.SortStableFunc(hashes, func(one, other string) int { return r.leftAlone[key(one)].tries - r.leftAlone[key(other)].tries })
}

// askMissing asks which of some files the server lacks.
func (r *round) askMissing(hashes []string) (missing exchange.SyncMissing, isMissing map[string]bool, err error) {
	request := exchange.SyncMissingRequest{Hashes: hashes}
	missing, err = ask[exchange.SyncMissing](r.ctx, r.server, http.MethodPost, "/api/v2/sync/files/missing", request, listAnswer)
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

// sendFiles sends the files that the server lacks, of the notes that changed since every file had arrived. A file has arrived when the
// server no longer names it as missing, so a round that sends files leaves that question to the next one. A file that cannot be sent
// stops no note, so the only errors are those that end the round.
func (r *round) sendFiles() error {
	now := r.now()
	if now.Sub(r.allFilesAsked) >= refusalLasts { // The server can lose files, and a file can be stored here after its note was sent.
		r.filesSentUntil = 0
	}
	changedAfter, newest, haveAllArrived, work := r.filesSentUntil, int64(0), true, &fileWork{}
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
		missing, isMissing, err := r.askMissing(page.Hashes)
		if err != nil {
			if r.endsRound(err) {
				return err
			}
			r.waitForAnswer(page.Hashes, true, err)
			return nil
		}
		for _, contentHash := range page.Hashes {
			key := sendFileKey(contentHash)
			switch waiting := r.leftAlone[key].waiting; {
			case isMissing[contentHash]:
				r.result.lacksTaken = r.result.lacksTaken || waiting.Reason == tookAndLacks
			case waiting != (Waiting{}): // It has arrived, so it has no pause. It would not be new if the server lost it.
				r.leftAlone[key] = leftAlone{until: now, tries: 1}
			}
		}
		haveAllArrived = haveAllArrived && len(missing.Data) == 0
		r.fewestTriesFirst(missing.Data, sendFileKey)
		for _, contentHash := range missing.Data {
			if err := r.sendFile(work, contentHash, missing.MaxSize); err != nil {
				return err
			}
		}
		if work.isCut {
			return nil
		}
	}
	if haveAllArrived {
		if r.filesSentUntil = newest; changedAfter == 0 {
			r.allFilesAsked = now
		}
	}
	return nil
}

// sendFile sends one file, unless it has a pause, the work has stopped or its time is over. What is wrong with the file is recorded, so
// the only errors are those that end the round.
func (r *round) sendFile(work *fileWork, contentHash string, maxSize int64) error {
	owner, key := notes.Owner(), sendFileKey(contentHash)
	waiting := Waiting{FileHash: contentHash, ToServer: true}
	needOwner := func(kind, reason string) Waiting {
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = kind, reason, true
		return waiting
	}
	if r.skips(key) {
		return nil
	}
	file, err := r.notes.SharedFile(r.ctx, owner, contentHash)
	switch {
	case r.ctx.Err() != nil:
		return r.ctx.Err()
	case errors.Is(err, notes.ErrNotFound): // Removed since it was listed.
		return nil
	case err != nil:
		r.wait(needOwner(kindOf(err), err.Error()))
		return nil
	case file.Size > maxSize:
		r.wait(needOwner(exchange.KindOverLimit, fmt.Sprintf("the file has %d bytes, and the server takes at most %d: its owner can start it with a higher limit", file.Size, maxSize)))
		return nil
	case r.skipStopped(work, contentHash), !r.hasTime(work):
		return nil
	}
	readErr, err := r.server.sendFile(r.ctx, file, func(content io.Writer) error {
		_, err := r.notes.ReadAttachment(r.ctx, owner, contentHash, content)
		return err
	})
	switch {
	case r.ctx.Err() != nil:
		return r.ctx.Err()
	case readErr != nil: // The content cannot be read here, so the server got a part of it at most.
		errors.As(readErr, &r.result.fault) // If it was a panic, for the log.
		r.leaveAlone(key, needOwner(kindOf(readErr), readErr.Error()), refusalLasts)
		return nil
	case err == nil:
		work.failures = 0
		r.result.FilesSent++
		before := r.leftAlone[key]
		if before.tries == 0 {
			r.result.newFiles++
		}
		waiting.Reason = tookAndLacks
		r.distrust(key, waiting, before.waiting == waiting)
		return nil
	case r.endsRound(err):
		return err
	case isKind(err, exchange.KindOverLimit), isKind(err, exchange.KindInvalid): // The server will say the same in each round.
		r.leaveAlone(key, needOwner(kindOf(err), forOwnerOf(err).Error()), refusalLasts)
	default:
		waiting.Kind, waiting.Reason = kindOf(err), forOwnerOf(err).Error()
		r.postpone(key, waiting, err)
	}
	work.fileTrouble(err, waiting)
	return nil
}

// fetchFiles gets the files that notes name and that this device lacks, if the server has them.
func (r *round) fetchFiles() error {
	work := &fileWork{}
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
			if r.endsRound(err) {
				return err
			}
			r.waitForAnswer(wanted, false, err)
			return nil
		}
		r.fewestTriesFirst(wanted, fetchFileKey)
		for _, contentHash := range wanted {
			if isMissing[contentHash] { // A text can name a file that nobody has.
				continue
			}
			if r.skips(fetchFileKey(contentHash)) || r.skipStopped(work, contentHash) || !r.hasTime(work) {
				continue
			}
			if err := r.fetchFile(work, contentHash); err != nil {
				return err
			}
		}
		if work.isCut {
			return nil
		}
	}
}

// fetchFile gets one file. What is wrong with the file is recorded, so the only errors are those that end the round.
func (r *round) fetchFile(work *fileWork, contentHash string) error {
	key := fetchFileKey(contentHash)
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
		delete(r.leftAlone, key)
		work.failures = 0
		r.result.FilesReceived++
		r.result.newFiles++ // The server cannot bring it twice: from now on it is here.
		return nil
	case r.ctx.Err() != nil:
		return r.ctx.Err()
	case errors.Is(err, ErrDeviceRemoved):
		return err
	case isKind(err, exchange.KindNotFound), isKind(err, "content_missing"): // The server has lost it since it was asked, or lies.
		work.failures = 0
		waiting.Kind, waiting.Reason = kindOf(err), "the server said that it has the file, and then did not give it"
		r.distrust(key, waiting, r.leftAlone[key].tries > 0) // Once can be chance.
		return nil
	case errors.Is(err, errNoSpace):
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = exchange.KindDiskFull, errNoSpace.Error(), true
	case errors.Is(err, ErrUnreachable), errors.Is(err, ErrBadAnswer), errors.As(err, new(*ServerError)):
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = kindOf(err), forOwnerOf(err).Error(), isKind(err, "damaged")
	case errors.Is(err, notes.ErrBadAttachment), errors.Is(err, notes.ErrTooLong), errors.Is(err, store.ErrDamaged):
		// What came does not match its hash, or its names cannot be used here. Nothing of it is kept, and the same would come again.
		waiting.Kind, waiting.Reason, waiting.NeedsOwner = "damaged", err.Error(), true
		work.failures = 0
		r.leaveAlone(key, waiting, refusalLasts)
		return nil
	default:
		return r.local(err)
	}
	r.postpone(key, waiting, err)
	work.fileTrouble(err, waiting)
	return nil
}
