package sync

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

const (
	// connectTime is for reaching the server, and again for agreeing on the encryption.
	connectTime = 30 * time.Second
	// answerTime is for the start of an answer, once the request is sent. The server lets no request wait and work for so long.
	answerTime = 10 * time.Minute
	// usualSilence is how long nothing may move while a request is sent or an answer is read. The server gives up after a shorter one.
	usualSilence = 2 * time.Minute
	// keptOpen is how long an unused connection is kept. Servers and proxies close theirs later, so a request rarely meets a closed one.
	keptOpen = 30 * time.Second
	// longestPause is the most that the server can make a device wait with Retry-After, and that a device waits after errors.
	longestPause = time.Hour
	// longestUnreachable is the most after no answer came: a laptop can come back to a network at any time.
	longestUnreachable = 5 * time.Minute

	// The most bytes of an answer: of a description or an error, of a list of changes or files, of the results of a push, and of
	// revisions. One revision can need 68 MB as JSON, which is also the largest request that the server takes.
	smallAnswer     = 64 << 10
	listAnswer      = 1 << 20
	resultsAnswer   = 4 << 20
	revisionsAnswer = 68 << 20
	// fileLineSize is the most bytes of the line before the content of a file, as on the server.
	fileLineSize = 32 << 10
	// mostValues is how many JSON values and names an answer can have, as the server allows in a request for sync.
	mostValues = 400_000
)

func newClient() *http.Client {
	dialer := &net.Dialer{Timeout: connectTime, KeepAlive: keptOpen}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                  http.ProxyFromEnvironment,
			DialContext:            dialer.DialContext,
			TLSHandshakeTimeout:    connectTime,
			ResponseHeaderTimeout:  answerTime,
			IdleConnTimeout:        keptOpen,
			MaxResponseHeaderBytes: smallAnswer,
			DisableCompression:     true, // So that the limits count what arrives.
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ServerError is a refusal of the server, of a whole request or of one note or file in it.
type ServerError struct {
	// Status is the one of HTTP. It is 200 for a refusal of one note.
	Status int
	// Kind is the name of the error as next/api.md lists it, or empty if the answer named none: a proxy can answer too.
	Kind string
	// Message is what the server said, cut to a length. It is for the owner and never for a log, because it can name a note.
	Message string
	// RetryAfter is how long the server asks to wait, or zero.
	RetryAfter time.Duration
	cause      error
}

func (e *ServerError) Error() string {
	text := fmt.Sprintf("the server answers with the status %d", e.Status)
	if e.Kind != "" {
		text += " and the error " + e.Kind
	}
	if e.cause != nil {
		return e.cause.Error() + ": " + text
	}
	return text
}

// Unwrap returns the error of this program or of internal/notes that means the same, if there is one.
func (e *ServerError) Unwrap() error { return e.cause }

// FailureKind lets exchange.KindOf find the kind that the server named.
func (e *ServerError) FailureKind() string {
	if slices.ContainsFunc(exchange.ErrorKinds, func(kind exchange.ErrorKind) bool { return kind.Name == e.Kind }) {
		return e.Kind
	}
	return ""
}

// FailureDetails is for exchange.Failure.
func (e *ServerError) FailureDetails() map[string]any { return nil }

// forOwner is an error with what the server said of a note or a file. It is recorded for the owner, and never returned by a round.
type forOwner struct{ refusal *ServerError }

func (o forOwner) Error() string {
	if o.refusal.Message == "" {
		return o.refusal.Error()
	}
	return fmt.Sprintf("%v. It says: %q", o.refusal, o.refusal.Message)
}

func (o forOwner) Unwrap() error { return o.refusal }

// causes are the errors of internal/notes that the server names, so that a device can tell them apart as the core does.
var causes = map[string]error{
	"unknown_position": notes.ErrUnknownPosition, "missing_parent": notes.ErrMissingParent, "outdated": notes.ErrOutdated,
	"changed_meanwhile": notes.ErrChangedMeanwhile, "waiting_full": notes.ErrWaitingFull, "bad_revision": notes.ErrBadRevision,
	exchange.KindOverLimit: notes.ErrTooLong, exchange.KindNotFound: notes.ErrNotFound, "content_missing": notes.ErrContentMissing,
}

var kindPattern = regexp.MustCompile(`^[a-z_]{1,40}$`)

// refusalOf describes what the server says is wrong. Its words are cut, and its kind is only kept if it looks like one.
func refusalOf(status int, kind, message string) *ServerError {
	if !kindPattern.MatchString(kind) {
		kind = ""
	}
	return &ServerError{Status: status, Kind: kind, Message: notes.Shorten(message), cause: causes[kind]}
}

func refusalOfNote(failure exchange.NoteFailure) *ServerError {
	message := ""
	if failure.Message != nil {
		message = *failure.Message
	}
	return refusalOf(http.StatusOK, *failure.Error, message)
}

// isKind tells whether the server refused with an error of this name.
func isKind(err error, kind string) bool {
	var refused *ServerError
	return errors.As(err, &refused) && refused.Kind == kind
}

// remote is the server, as one device reaches it.
type remote struct {
	client  *http.Client
	address string
	token   secret // Empty before the device is paired.
	silence time.Duration
}

// payload is the body of a request: a JSON text, or a stream of a known size, or nothing.
type payload struct {
	text   string
	stream io.Reader
	size   int64
}

var errSilent = errors.New("nothing moved for too long")

// UnreachableError is a request that got no whole answer. It is an ErrUnreachable. Error leaves out what the network said, because
// that names the server, a proxy or a certificate: Unwrap returns it, for the owner.
type UnreachableError struct{ cause error }

func (e *UnreachableError) Error() string {
	var unknown *net.DNSError
	var untrusted *tls.CertificateVerificationError
	var slow net.Error
	switch {
	case errors.As(e.cause, &unknown):
		return ErrUnreachable.Error() + ": its name cannot be looked up"
	case errors.As(e.cause, &untrusted):
		return ErrUnreachable.Error() + ": its certificate is not accepted"
	case errors.As(e.cause, &slow) && slow.Timeout():
		return ErrUnreachable.Error() + ": it took too long"
	}
	return ErrUnreachable.Error()
}

// Is makes it an ErrUnreachable.
func (e *UnreachableError) Is(target error) bool { return target == ErrUnreachable }

// Unwrap returns what the network said.
func (e *UnreachableError) Unwrap() error { return e.cause }

// broken describes a request that got no whole answer. The cause is without the address that was asked, which can name a file.
func broken(ctx context.Context, err error) error {
	if context.Cause(ctx) == errSilent {
		return fmt.Errorf("%w: nothing moved for too long", ErrUnreachable)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var asked *url.Error
	if errors.As(err, &asked) {
		err = asked.Err
	}
	return &UnreachableError{err}
}

// send sends one request and gives its answer to use, if the status is 200. No part of the request or the answer may stand still
// for longer than the silence allows, but both may take as long as they need: a large file on a slow line takes up to an hour.
func (r *remote) send(ctx context.Context, method, path string, body payload, use func(*http.Response) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	silence := newWatch(r.silence, func() { cancel(errSilent) })
	defer silence.rest()
	// The connection reads and closes the body of the request once more at the end, possibly after the answer has begun. That stops
	// its timer, so the answer has one of its own.
	answerSilence := newWatch(r.silence, func() { cancel(errSilent) })
	defer answerSilence.rest()
	request, err := http.NewRequestWithContext(ctx, method, r.address+path, nil)
	if err != nil {
		return fmt.Errorf("%w: its address cannot be asked", ErrUnreachable)
	}
	switch {
	case body.stream != nil:
		request.Body, request.ContentLength = &outgoing{body.stream, silence}, body.size
	case body.text != "":
		// With GetBody, a request that met a connection which the server had just closed is sent again by itself.
		request.GetBody = func() (io.ReadCloser, error) { return &outgoing{strings.NewReader(body.text), silence}, nil }
		request.Body, request.ContentLength = &outgoing{strings.NewReader(body.text), silence}, int64(len(body.text))
		request.Header.Set("Content-Type", "application/json")
	}
	if r.token != "" {
		request.Header.Set("Authorization", "Bearer "+string(r.token))
	}
	answer, err := r.client.Do(request)
	if err != nil {
		return broken(ctx, err)
	}
	defer answer.Body.Close()
	answer.Body = &incoming{ctx, answer.Body, answerSilence}
	if answer.StatusCode != http.StatusOK {
		return r.refusal(answer)
	}
	return use(answer)
}

func (r *remote) refusal(answer *http.Response) error {
	if answer.StatusCode >= http.StatusMultipleChoices && answer.StatusCode < http.StatusBadRequest {
		return &ServerError{Status: answer.StatusCode, cause: ErrRedirected}
	}
	var said struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if text, err := io.ReadAll(io.LimitReader(answer.Body, smallAnswer)); err == nil {
		json.Unmarshal(text, &said) // Without JSON, the status alone tells.
	}
	refused := refusalOf(answer.StatusCode, said.Error, said.Message)
	if seconds, err := strconv.Atoi(answer.Header.Get("Retry-After")); err == nil && seconds > 0 {
		refused.RetryAfter = time.Duration(min(seconds, int(longestPause/time.Second))) * time.Second
	}
	// Only the server's own answer says that the device is gone: a proxy can answer with this status too.
	if answer.StatusCode == http.StatusUnauthorized && refused.Kind == exchange.KindUnauthorized && r.token != "" {
		refused.cause = ErrDeviceRemoved
	}
	return refused
}

// ask sends a question as JSON, or none, and reads an answer of at most limit bytes.
func ask[Answer any](ctx context.Context, r *remote, method, path string, question any, limit int64) (answer Answer, err error) {
	var body payload
	if question != nil {
		if body.text, err = exchange.Encode(question); err != nil {
			return answer, err
		}
	}
	err = r.send(ctx, method, path, body, func(got *http.Response) error {
		if got.ContentLength > limit {
			return fmt.Errorf("%w: it has more than %d bytes", ErrBadAnswer, limit)
		}
		text := bytes.NewBuffer(make([]byte, 0, max(got.ContentLength, 0)+bytes.MinRead))
		if _, err := text.ReadFrom(io.LimitReader(got.Body, limit+1)); err != nil {
			return err
		}
		if int64(text.Len()) > limit {
			return fmt.Errorf("%w: it has more than %d bytes", ErrBadAnswer, limit)
		}
		answer, err = read[Answer](text.Bytes())
		return err
	})
	return answer, err
}

// read decodes JSON of the server. Its shape is checked first, as the server does with a request: many short values need far more memory
// than their bytes.
func read[Answer any](text []byte) (answer Answer, err error) {
	if _, err := exchange.CheckShape[Answer](text, mostValues); err != nil {
		return answer, fmt.Errorf("%w: it has too many values, or one that is too long", ErrBadAnswer)
	}
	if err := json.Unmarshal(text, &answer); err != nil {
		return answer, fmt.Errorf("%w: it is not the JSON of this call", ErrBadAnswer)
	}
	return answer, nil
}

// partsAnswer is the answer with revisions, whose texts can be long.
type partsAnswer exchange.SyncResults[exchange.SyncPart]

// LongFields is for exchange.CheckShape.
func (partsAnswer) LongFields() exchange.LongFields {
	return exchange.LongFields{Level: 5, Most: map[string]int{"body": notes.MaxBodySize, "properties": notes.MaxDetailsSize}}
}

var errRequestEnded = errors.New("the request has ended")

// sendFile sends the line that describes a file, and then its content, which write produces piece by piece. readErr is what write
// returned, unless the request ended first, or a *fault if it panicked.
func (r *remote) sendFile(ctx context.Context, file notes.SharedFile, write func(io.Writer) error) (readErr, err error) {
	line, err := exchange.Encode(exchange.NewSyncFile(file))
	if err != nil {
		return nil, err
	}
	content, target := io.Pipe()
	written := make(chan error, 1)
	go func() {
		var err error
		defer func() {
			if cause := recover(); cause != nil { // Nobody else can catch it here, and it would end the program, which has other work.
				err = newFault(cause)
			}
			target.CloseWithError(err)
			written <- err
		}()
		err = write(target)
	}()
	body := payload{stream: io.MultiReader(strings.NewReader(line), content), size: int64(len(line)) + file.Size}
	err = r.send(ctx, http.MethodPost, "/api/v1/sync/files", body, func(*http.Response) error { return nil })
	content.CloseWithError(errRequestEnded)
	if readErr = <-written; errors.Is(readErr, errRequestEnded) {
		readErr = nil
	}
	return readErr, err
}

// fetchFile asks for a file, and gives what describes it and its content to receive. Nothing of the content is kept here.
func (r *remote) fetchFile(ctx context.Context, contentHash string, receive func(exchange.SyncFile, io.Reader) error) error {
	return r.send(ctx, http.MethodGet, "/api/v1/sync/files/"+contentHash, payload{}, func(answer *http.Response) error {
		content := bufio.NewReaderSize(answer.Body, fileLineSize)
		line, err := content.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) || err == io.EOF {
			return fmt.Errorf("%w: no line describes the file", ErrBadAnswer)
		}
		if err != nil {
			return err
		}
		file, err := read[exchange.SyncFile](line)
		if err != nil {
			return err
		}
		return receive(file, content)
	})
}

// watch ends a request when nothing moves for too long.
type watch struct {
	limit time.Duration
	timer *time.Timer
}

func newWatch(limit time.Duration, end func()) *watch {
	timer := time.AfterFunc(limit, end)
	timer.Stop()
	return &watch{limit, timer}
}

// wait starts the time in which something must move.
func (w *watch) wait() { w.timer.Reset(w.limit) }

func (w *watch) rest() { w.timer.Stop() }

// outgoing is the body of a request. The connection asks for the next piece once the one before is on its way, so a long time between
// two pieces means that the server does not read. The time that the device takes to get a piece from its database does not count.
type outgoing struct {
	source  io.Reader
	silence *watch
}

func (o *outgoing) Read(buffer []byte) (int, error) {
	o.silence.rest()
	length, err := o.source.Read(buffer)
	if err == nil { // After the last piece, the connection reads again and that stops the timer: the start of the answer has answerTime.
		o.silence.wait()
	}
	return length, err
}

func (o *outgoing) Close() error {
	o.silence.rest()
	return nil
}

// incoming is the body of an answer. Only the time in which the server sends nothing counts, not the time that the device takes to
// store a piece.
type incoming struct {
	ctx     context.Context
	source  io.ReadCloser
	silence *watch
}

func (i *incoming) Read(buffer []byte) (int, error) {
	i.silence.wait()
	length, err := i.source.Read(buffer)
	i.silence.rest()
	if err != nil && err != io.EOF {
		err = broken(i.ctx, err)
	}
	return length, err
}

func (i *incoming) Close() error { return i.source.Close() }
