// Package server offers the notes of one database over HTTP: to the owner in a browser, by a session, and to agents and the
// devices of the owner, by a token. It finds out who is asking, calls internal/notes and writes JSON. It adds no rule about notes.
//
// Every route is in the table in routes.go, with who may use it.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/turns"
	"github.com/vcoeur/knoten/internal/web"
)

// UsualAddress is where the server listens unless something else is said.
const UsualAddress = "127.0.0.1:7979"

// UsualMaxUpload is the most bytes of one uploaded file, unless something else is said.
const UsualMaxUpload = 100 << 20

// Options say what to serve, and where. The caller opens and closes the database.
type Options struct {
	Store     *store.Store
	Notes     *notes.Notebook
	Access    *access.Access
	Pages     web.Pages
	Database  string // Its path, for the owner.
	Encrypted bool

	// Listen is an address with a port. Port 0 lets the system choose one.
	Listen string
	// PublicURL is how browsers reach the server, such as https://notes.example.org. It is needed if other computers can reach
	// the address, and can be empty otherwise.
	PublicURL string
	// TrustedProxy is the address or the range of addresses whose X-Forwarded-For counts, or empty.
	TrustedProxy string
	// MaxUpload is in bytes.
	MaxUpload int64
	// Log receives a line for each request, without anything about its content or its sender.
	Log io.Writer
	// SyncState tells the owner how this database syncs with another server. It is nil if nothing does that, and can be set until Run.
	SyncState func(context.Context) (exchange.SyncState, error)
	// SyncNow asks for a sync at once and does not wait for it. It is set together with SyncState, which then tells of it.
	SyncNow func()
	// LastWork makes Run end by itself after the last page was closed: if no other one comes within PageGrace, it is called, and then
	// Run ends. It must return when its context ends, which means that a page has come. Without it, the server goes on. It can be set
	// until Run.
	LastWork  func(context.Context)
	PageGrace time.Duration
}

// Server is a server that already listens. Run makes it answer.
type Server struct {
	Options
	// LoginLink lets the owner log in once until LoginLinkExpires. It is empty if the server is not only for this computer.
	LoginLink        string
	LoginLinkExpires time.Time

	site         site
	trustedProxy netip.Prefix // The zero value trusts nobody.
	crossOrigin  *http.CrossOriginProtection
	mux          *http.ServeMux
	log          *slog.Logger
	limits       limits
	listener     net.Listener
	zone         string // Of a link-local IPv6 address, which names the network. The listener does not say it.
	reservation  io.Closer

	passwords, secrets *attempts
	checkingPassword   turns.Turns // Each check needs much memory.
	checkingNotes      turns.Turns
	largeNotes         *turns.Queue // Each one needs much memory.
	searches           *turns.Queue // Each one can take seconds, and holds a connection to the database.
	agentCalls         *turns.ByAgent
	agentFiles         *turns.ByAgent // Apart from the other calls, because a slow line can take an hour.
	deviceCalls        *turns.ByAgent
	deviceFiles        *turns.ByAgent // Apart from the other calls, so that notes never wait for a file.
	transfers          turns.Turns    // Requests of all devices that move revisions. Each one can hold much memory for long.
	usesOfTokens       recordedUses
	usesOfDevices      recordedUses
	pages              *openPages

	untrustedProxy, missingPublicURL sync.Once // Warnings.

	entrance  sync.RWMutex // Of isClosed. Whoever holds it for reading keeps the server open.
	isClosed  bool
	running   sync.WaitGroup // Requests.
	recording sync.WaitGroup // Uses of tokens.
}

// limits keep one visitor from using up the server. Tests make them smaller.
type limits struct {
	header, body, idle      time.Duration // For the header of a request, the start of its body, and between requests.
	json                    time.Duration // For a JSON body.
	uploadPause, upload     time.Duration // Between two parts of an upload, and for all of it.
	send                    time.Duration // For an answer, or for each piece of an attachment or of an answer with revisions.
	transfer                time.Duration // For all of a body or an answer with revisions, while the pauses are as in an upload.
	work, longWork, turn    time.Duration // For the work of a request, and for waiting until another one has ended.
	fileTurn                time.Duration // For an upload or a download that waits. Until its body is read, nobody notices that its client has left.
	agentSearch             time.Duration // For finding something for an agent, because other agents wait. The owner has the limit of notes.
	stop                    time.Duration // For running requests when the server stops.
	jsonSize, smallJSONSize int64
	mediumJSONSize          int64
	hugeJSONSize            int64
	syncPage                int64  // For the revisions in one answer. One that is larger goes alone.
	freeSpace               uint64 // With less on the disk, nothing is taken from devices, except for a short request that hides notes.
	freeSpaceToHide         uint64 // For such a request.
	freeSpaceForFiles       uint64 // What a file from a device must leave. It is more, so that files never take the place of notes.
	spaceCheck              int64  // After so many bytes of a file, the free space is looked at again.
	headerSize              int
	largeNote               int64
	multipartSize           int64 // For what is around the file in an upload.
}

var usualLimits = limits{
	header: 10 * time.Second, body: 30 * time.Second, idle: 2 * time.Minute,
	json: 2 * time.Minute, uploadPause: 30 * time.Second, upload: time.Hour,
	send: time.Minute, work: 2 * time.Minute, longWork: time.Hour, turn: 30 * time.Second, fileTurn: 5 * time.Minute,
	agentSearch: 5 * time.Second,
	stop:        10 * time.Second, jsonSize: 11 << 20, smallJSONSize: 16 << 10, headerSize: 32 << 10,
	largeNote: 1 << 20, multipartSize: 64 << 10,
	// JSON writes a control character with 6 bytes, so the largest note can need 66 MB.
	transfer: 10 * time.Minute, mediumJSONSize: 1 << 20, hugeJSONSize: 68 << 20, syncPage: 4 << 20,
	// Room for the largest step of one note, which is 200 MB, in the write-ahead log and in the file, and for the search.
	freeSpace: 1 << 30, freeSpaceToHide: 100 << 20, freeSpaceForFiles: 5 << 28, spaceCheck: 8 << 20,
}

// ownSearches is how many searches of the owner run at the same time, so that a slow one does not keep the others waiting.
const ownSearches = 4

// agentRequests is how many requests of one token are at work at the same time. The others wait before their body is read, so
// many at once need little memory and do not slow the owner.
const agentRequests = 4

// Start checks the options, becomes the only server of the database and starts to listen.
func Start(ctx context.Context, options Options) (*Server, error) {
	return start(ctx, options, usualLimits)
}

func start(ctx context.Context, options Options, limits limits) (started *Server, err error) {
	place, err := readSite(options.Listen, options.PublicURL)
	if err != nil {
		return nil, err
	}
	trustedProxy, err := readProxy(options.TrustedProxy)
	if err != nil {
		return nil, err
	}
	s := &Server{Options: options, trustedProxy: trustedProxy, limits: limits,
		log:              slog.New(slog.NewTextHandler(options.Log, nil)),
		passwords:        newAttempts(allowance{10, time.Minute}, allowance{50, 10 * time.Second}),
		secrets:          newAttempts(allowance{20, 10 * time.Second}, allowance{200, time.Second}),
		checkingPassword: turns.New(1), checkingNotes: turns.New(1), largeNotes: turns.NewQueue(1), searches: turns.NewQueue(ownSearches),
		agentCalls: turns.NewByAgent(agentRequests), agentFiles: turns.NewByAgent(agentRequests),
		deviceCalls: turns.NewByAgent(deviceRequests), deviceFiles: turns.NewByAgent(deviceRequests), transfers: turns.New(revisionTransfers),
		pages: newOpenPages(),
	}
	if s.mux, err = s.newMux(routes); err != nil {
		return nil, err
	}
	if s.reservation, err = options.Store.ReserveServing(); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			s.reservation.Close()
		}
	}()
	if s.listener, err = net.ListenTCP("tcp", place.listen); err != nil {
		return nil, fmt.Errorf("listen on %s: %w", options.Listen, err)
	}
	defer func() {
		if err != nil {
			s.listener.Close()
		}
	}()
	s.zone = place.listen.Zone
	s.site = place.at(s.listener.Addr().(*net.TCPAddr).Port)
	s.crossOrigin = http.NewCrossOriginProtection()
	if err := s.crossOrigin.AddTrustedOrigin(s.site.origin); err != nil {
		return nil, err
	}
	return s, s.offerLoginLink(ctx)
}

// offerLoginLink makes the link only for a server that nobody else can reach. An earlier one never stays valid.
func (s *Server) offerLoginLink(ctx context.Context) error {
	if !s.site.isLocal {
		return s.Access.RemoveLinks(ctx, notes.Owner())
	}
	code, expires, err := s.Access.ReplaceLink(ctx, notes.Owner())
	s.LoginLink, s.LoginLinkExpires = s.site.origin+"/login?code="+code, expires
	return err
}

// URL is the address for browsers.
func (s *Server) URL() string { return s.site.origin }

// Address is where the server listens.
func (s *Server) Address() string {
	address := *s.listener.Addr().(*net.TCPAddr)
	address.Zone = s.zone
	return address.String()
}

// Run answers requests until ctx is cancelled, or with LastWork also until the last page was closed. It returns once no request runs
// any more, so the database can then be closed.
func (s *Server) Run(ctx context.Context) error {
	defer s.reservation.Close()
	requests, cancelRequests := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRequests()
	server := &http.Server{
		Handler:                      s,
		BaseContext:                  func(net.Listener) context.Context { return requests },
		ReadHeaderTimeout:            s.limits.header,
		ReadTimeout:                  s.limits.body,
		WriteTimeout:                 s.limits.send, // Each answer starts it again. This one ends what the request before left.
		IdleTimeout:                  s.limits.idle,
		MaxHeaderBytes:               s.limits.headerSize,
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     slog.NewLogLogger(slog.DiscardHandler, slog.LevelError), // Its lines have the addresses of visitors.
	}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(s.listener) }()
	ended, stopAwaiting := s.awaitLastPage(ctx)
	defer stopAwaiting()
	var err error
	select {
	case err = <-failed:
	case <-ctx.Done():
	case <-ended:
	}
	patience, stopWaiting := context.WithTimeout(requests, s.limits.stop)
	defer stopWaiting()
	if server.Shutdown(patience) != nil {
		cancelRequests()
		server.Close()
	}
	s.listener.Close() // Shutdown does not know it if Serve has not begun yet.
	s.close()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("the server failed: %w", err)
	}
	return nil
}

// awaitLastPage closes ended when the server has ended by itself. Nothing of it runs any more after stop.
func (s *Server) awaitLastPage(ctx context.Context) (ended <-chan struct{}, stop func()) {
	if s.LastWork == nil {
		return nil, func() {}
	}
	awaiting, cancel := context.WithCancel(ctx)
	hasEnded, isDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(isDone)
		if s.pages.awaitEnd(awaiting, s.PageGrace, s.LastWork, s.endUnlessAwaited) {
			close(hasEnded)
		}
	}()
	return hasEnded, func() {
		cancel()
		<-isDone
	}
}

// enter tells whether a request may start. After the end, none does.
func (s *Server) enter() bool {
	s.entrance.RLock()
	defer s.entrance.RUnlock()
	if s.isClosed {
		return false
	}
	s.running.Add(1)
	return true
}

func (s *Server) close() {
	s.entrance.Lock()
	s.isClosed = true
	s.entrance.Unlock()
	s.running.Wait()
	s.recording.Wait()
}

// recordedUses remembers for which tokens, by a name of each, this hour is already recorded, or is being recorded.
type recordedUses struct {
	mutex sync.Mutex
	hours map[string]time.Time
}

func (r *recordedUses) isNew(name string, hour time.Time) bool {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.hours[name].Equal(hour) {
		return false
	}
	if r.hours == nil {
		r.hours = map[string]time.Time{}
	}
	r.hours[name] = hour
	return true
}

// recordUse does not keep the request waiting: another program may be changing the database.
func (s *Server) recordUse(ctx context.Context, recorded *recordedUses, name string, record func(ctx context.Context, name string) error) {
	if !recorded.isNew(name, time.Now().UTC().Truncate(time.Hour)) {
		return
	}
	s.recording.Go(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.limits.turn)
		defer cancel()
		if err := record(ctx, name); err != nil {
			s.log.Warn("the last use of a token could not be recorded")
		}
	})
}
