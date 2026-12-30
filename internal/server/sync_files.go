package server

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
)

const (
	// mostMissingFiles is for one request.
	mostMissingFiles = 1000
	// fileLineSize is the most bytes of the line before a file. Four long names fit, however they are escaped.
	fileLineSize = 32 << 10
)

func listMissingFiles(q *request, body exchange.SyncMissingRequest) (any, error) {
	if len(body.Hashes) > mostMissingFiles {
		return nil, failed(exchange.KindOverLimit, "one request can name at most %d files", mostMissingFiles)
	}
	missing, err := q.notes().MissingFiles(q.Context(), q.viewerForSync(), body.Hashes)
	return exchange.SyncMissing{Data: append([]string{}, missing...), MaxSize: q.server.MaxUpload}, err
}

// receiveFile takes a line of JSON and then the content. The line comes first, so that a file which cannot be taken is refused before its
// content is read.
func receiveFile(q *request) (any, error) {
	incoming := &uploadReader{request: q, end: time.Now().Add(q.server.limits.upload), source: q.Body}
	source := bufio.NewReaderSize(incoming, fileLineSize)
	described, err := readFileLine(source)
	if err != nil {
		return nil, incoming.explain(err)
	}
	if described.Size > q.server.MaxUpload {
		return nil, failed(exchange.KindOverLimit, "a file can have at most %d bytes here", q.server.MaxUpload)
	}
	if err := q.requireSpaceForFile(max(described.Size, 0)); err != nil {
		return nil, err
	}
	content := &checkedContent{source: source, every: q.server.limits.spaceCheck,
		mayGoOn: func() error {
			if err := q.admit(); err != nil { // The device can have been removed while the content came.
				return err
			}
			return q.requireSpaceForFile(0)
		},
		mayStore: q.admit,
	}
	file, err := q.notes().ReceiveFile(q.Context(), q.viewerForSync(), described.Shared(), content)
	if err != nil {
		return nil, incoming.explain(err)
	}
	return exchange.NewAttachment(file), nil
}

func readFileLine(source *bufio.Reader) (described exchange.SyncFile, err error) {
	line, readErr := source.ReadSlice('\n')
	if errors.Is(readErr, bufio.ErrBufferFull) {
		return described, failed(exchange.KindOverLimit, "the first line of the body can have at most %d bytes", fileLineSize)
	}
	if readErr != nil && readErr != io.EOF {
		return described, readErr
	}
	if _, err := exchange.CheckShape[exchange.SyncFile](line, mostValues); err != nil {
		return described, err
	}
	if readErr == io.EOF {
		return described, failed(exchange.KindUsage, "the body must be one line of JSON that describes the file, and then its content")
	}
	if described, err = exchange.Parse[exchange.SyncFile](line); err != nil {
		return described, failed(exchange.KindInvalid, "the first line of the body cannot be read: %w", err)
	}
	return described, nil
}

func (q *request) requireSpaceForFile(size int64) error {
	free, err := q.server.Store.FreeSpace()
	if err != nil {
		return err
	}
	if free < q.server.limits.freeSpaceForFiles+uint64(size) {
		return failed(exchange.KindDiskFull, "the disk of the server has too little free space for this file")
	}
	return nil
}

// checkedContent asks again and again whether a file may still come, and at its end whether it may be stored.
type checkedContent struct {
	source            io.Reader
	every, sinceCheck int64
	mayGoOn, mayStore func() error
}

func (c *checkedContent) Read(buffer []byte) (int, error) {
	length, err := c.source.Read(buffer)
	if err == io.EOF {
		if refusal := c.mayStore(); refusal != nil {
			return 0, refusal
		}
		return length, io.EOF
	}
	if c.sinceCheck += int64(length); err == nil && c.sinceCheck >= c.every {
		c.sinceCheck, err = 0, c.mayGoOn()
	}
	return length, err
}

// sendFile answers in the form that receiveFile takes.
func sendFile(q *request) error {
	file, err := q.notes().SharedFile(q.Context(), q.viewerForSync(), q.PathValue("hash"))
	if err != nil {
		return err
	}
	line, err := exchange.Encode(exchange.NewSyncFile(file))
	if err != nil {
		return err
	}
	q.answer.Header().Set("Content-Type", unknownMediaType)
	q.answer.Header().Set("Content-Length", strconv.FormatInt(int64(len(line))+file.Size, 10))
	return q.sendContent(q.viewerForSync(), file.Hash, []byte(line))
}
