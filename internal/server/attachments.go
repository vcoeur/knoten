package server

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"strconv"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

const (
	unknownMediaType = "application/octet-stream"
	// filePolicy also keeps a file that a browser opens from running scripts or reaching this server as the owner.
	filePolicy = "sandbox; default-src 'none'; frame-ancestors 'none'"
)

// shownInPlace are the only types that a browser may show. Any other file is downloaded, because it could be a page with
// scripts, which would run with the session of the owner. SVG is such a type.
var shownInPlace = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "application/pdf": true}

func (q *request) limitReading(duration time.Duration) {
	http.NewResponseController(q.answer).SetReadDeadline(time.Now().Add(duration))
}

func bodyFailure(err error) error {
	var overLimit *http.MaxBytesError
	switch {
	case errors.As(err, &overLimit):
		return tooLarge(overLimit.Limit)
	case errors.Is(err, os.ErrDeadlineExceeded):
		return failed(exchange.KindUsage, "the body did not arrive in time")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return failed(exchange.KindUsage, "the body ended too early")
	}
	return failed(exchange.KindUsage, "the body could not be received")
}

// upload takes a form with one file, as browsers and curl send it.
func upload(q *request) (any, error) {
	mostInBody := q.server.MaxUpload + q.server.limits.multipartSize
	if q.ContentLength > mostInBody {
		return nil, fileTooLarge(q.server.MaxUpload)
	}
	incoming := &uploadReader{request: q, end: time.Now().Add(q.server.limits.upload), source: http.MaxBytesReader(q.answer, q.Body, mostInBody)}
	q.Body = incoming
	form, err := q.MultipartReader()
	if err != nil {
		return nil, failed(exchange.KindUsage, "the body must be multipart/form-data with one part named file")
	}
	part, err := form.NextPart()
	if err != nil {
		return nil, incoming.explain(err)
	}
	if part.FormName() != "file" {
		return nil, failed(exchange.KindUsage, "the first part of the form must be named file")
	}
	file, err := q.notes().AddAttachment(q.Context(), q.visitor.viewer, part.FileName(), mediaTypeOf(part), &limitedFile{part, q.server.MaxUpload, q.server.MaxUpload})
	if err != nil {
		return nil, incoming.explain(err)
	}
	if _, err := form.NextPart(); err != io.EOF {
		if err != nil {
			return nil, incoming.explain(err)
		}
		return nil, failed(exchange.KindUsage, "only one file can be sent at a time. The first one is stored, and is removed after a day if no note uses it")
	}
	return exchange.NewAttachment(file), nil
}

// mediaTypeOf does as the command line if the sender does not know the type.
func mediaTypeOf(part *multipart.Part) string {
	given := part.Header.Get("Content-Type")
	if given == "" || given == unknownMediaType {
		return mime.TypeByExtension(path.Ext(part.FileName()))
	}
	return given
}

// uploadReader gives a slow sender time as long as something arrives, and remembers why it stopped.
type uploadReader struct {
	request *request
	end     time.Time
	source  io.ReadCloser
	failure error
}

func (u *uploadReader) Read(buffer []byte) (int, error) {
	u.request.limitReading(min(u.request.server.limits.uploadPause, time.Until(u.end)))
	length, err := u.source.Read(buffer)
	if err == io.EOF {
		u.request.bodyIsRead()
	} else if err != nil {
		u.failure = err
	}
	return length, err
}

func (u *uploadReader) Close() error { return u.source.Close() }

// explain prefers what was wrong with the connection to what that made of the form.
func (u *uploadReader) explain(err error) error {
	if u.failure != nil {
		return bodyFailure(u.failure)
	}
	if exchange.KindOf(err).Name == exchange.KindSystem && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		return failed(exchange.KindUsage, "the form is not complete")
	}
	return err
}

// limitedFile refuses a file over the limit, instead of storing its start.
type limitedFile struct {
	source      io.Reader
	left, limit int64
}

func (l *limitedFile) Read(buffer []byte) (int, error) {
	length, err := l.source.Read(buffer)
	if l.left -= int64(length); l.left < 0 {
		return 0, fileTooLarge(l.limit)
	}
	return length, err
}

func fileTooLarge(limit int64) error {
	return failed(exchange.KindOverLimit, "a file can have at most %d bytes here", limit)
}

func describeAttachment(q *request) (any, error) {
	file, err := q.notes().Attachment(q.Context(), q.visitor.viewer, q.PathValue("hash"))
	return exchange.NewAttachment(file), err
}

func sendAttachment(q *request) error {
	file, err := q.notes().Attachment(q.Context(), q.visitor.viewer, q.PathValue("hash"))
	if err != nil {
		return err
	}
	setFileHeaders(q.answer.Header(), file)
	return q.sendContent(q.visitor.viewer, file.Hash, nil)
}

// sendContent answers with the content of a file, after what comes before it. The headers are set already.
func (q *request) sendContent(viewer notes.Viewer, contentHash string, before []byte) error {
	if q.Method == http.MethodHead {
		// The request can have waited for its turn until the time to send was over.
		http.NewResponseController(q.answer).SetWriteDeadline(time.Now().Add(q.server.limits.send))
		q.answer.WriteHeader(http.StatusOK)
		return nil
	}
	target := &heldBack{request: q, before: before}
	if _, err := q.notes().ReadAttachment(q.Context(), viewer, contentHash, target); err != nil {
		if q.answer.status == 0 {
			clear(q.answer.Header())
			setSecurityHeaders(q.answer.Header())
		}
		return err
	}
	if target.piece == nil { // An empty file.
		target.piece = before
	}
	if len(target.piece) == 0 {
		q.answer.WriteHeader(http.StatusOK)
	}
	target.flush() // If the visitor has gone, nobody is left to tell.
	return nil
}

func setFileHeaders(header http.Header, file notes.Attachment) {
	mediaType, _, _ := mime.ParseMediaType(file.MediaType)
	disposition := "inline"
	if !shownInPlace[mediaType] {
		mediaType, disposition = unknownMediaType, "attachment"
	}
	if named := mime.FormatMediaType(disposition, map[string]string{"filename": file.Name}); named != "" {
		disposition = named
	}
	header.Set("Content-Type", mediaType)
	header.Set("Content-Disposition", disposition)
	header.Set("Content-Length", strconv.FormatInt(file.Size, 10))
	header.Set("Content-Security-Policy", filePolicy)
}

// heldBack sends each piece when the next one arrives. The last one is only sent after the whole file was compared with its
// hash, so a damaged file never arrives in full.
type heldBack struct {
	request *request
	before  []byte // It goes with the first piece.
	piece   []byte
}

func (h *heldBack) Write(piece []byte) (int, error) {
	if err := h.flush(); err != nil {
		return 0, err
	}
	h.piece = append(h.before, piece...)
	h.before = nil
	return len(piece), nil
}

func (h *heldBack) flush() error {
	answer := h.request.answer
	http.NewResponseController(answer).SetWriteDeadline(time.Now().Add(h.request.server.limits.send))
	if len(h.piece) == 0 {
		return nil
	}
	_, err := answer.Write(h.piece)
	h.piece = nil
	return err
}
