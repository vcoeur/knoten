package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/browser"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/web"
)

// Tests replace these: none of them opens a window, and they need no built pages.
var (
	embeddedPages = web.Embedded
	findBrowser   = browser.Find
	showInBrowser = browser.Program.Show
)

// servingRecord is what a server leaves in the file <name>.address beside its database, so that `knoten open` and
// `knoten status --server` find it. The file stays when the server has ended, and only counts while a server holds the
// reservation of the database.
type servingRecord struct {
	URL    string `json:"url"`
	Listen string `json:"listen"` // Unlike the URL, it never leads through a proxy.
	// OnlyThisComputer means that the server made a login link, which it only does if no other computer reaches it.
	OnlyThisComputer bool `json:"only_this_computer"`
	Process          int  `json:"process"`
}

// servingRecordPath follows links as the reservation does, so that two names of one database share one record.
func servingRecordPath(database string) (string, error) {
	real, err := filepath.EvalSymlinks(database)
	return real + ".address", err
}

// readServingRecord returns false if there is no record, or if it is still being written.
func readServingRecord(path string) (record servingRecord, isThere bool) {
	content, err := os.ReadFile(path)
	return record, err == nil && json.Unmarshal(content, &record) == nil && record.URL != ""
}

// mayGetLogin tells whether a login link may be sent to the server of the record: it made one itself, and its address is plain
// HTTP to a name that always means this computer.
func (r servingRecord) mayGetLogin() bool {
	address, err := url.Parse(r.URL)
	return err == nil && r.OnlyThisComputer && address.Scheme == "http" && access.IsLoopbackName(address.Hostname()) &&
		address.User == nil && address.Path == "" && address.RawQuery == "" && address.Fragment == ""
}

// startServer is server.Start, and writes the record once the server listens. Before that it removes the record of a server that
// has ended. For an instant before the removal, the database counts as served while the old record is still there.
func (v *vault) startServer(ctx context.Context, options server.Options) (*server.Server, error) {
	recordPath, err := servingRecordPath(v.path)
	if err != nil {
		return nil, err
	}
	reservation, err := v.store.ReserveServing()
	if err != nil {
		return nil, err
	}
	err = os.Remove(recordPath)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err := errors.Join(err, reservation.Close()); err != nil {
		return nil, err
	}
	running, err := server.Start(ctx, options)
	if err != nil {
		return nil, err
	}
	content, err := json.Marshal(servingRecord{URL: running.URL(), Listen: running.Address(), OnlyThisComputer: running.LoginLink != "", Process: os.Getpid()})
	if err == nil {
		err = os.WriteFile(recordPath, content, 0o600)
	}
	if err != nil { // `knoten open` would not find this server, and could not start one either.
		stopUnused(ctx, running)
		return nil, fmt.Errorf("the address of the server cannot be written beside the database: %w", err)
	}
	return running, nil
}

// stopUnused ends a server that listens and has not answered anything yet.
func stopUnused(ctx context.Context, running *server.Server) {
	stopped, stop := context.WithCancel(ctx)
	stop()
	running.Run(stopped)
}

type openDocument struct {
	URL       string `json:"url"`
	Started   bool   `json:"started"`    // False if a server that already ran is used.
	OwnWindow bool   `json:"own_window"` // False if the usual browser shows the notes, in a tab.
	Process   int    `json:"process"`    // Of the server.
}

func (d openDocument) describeWindow() string {
	if d.OwnWindow {
		return "Your notes are open in a window of their own"
	}
	return "Your notes are open in your browser"
}

func (p *program) openCommand() *cobra.Command {
	var listen string
	command := forOwner(p.command("open", "Show the notes in a browser window on this computer: start the server or use the running one, and log in",
		func(ctx context.Context, caller caller, _ []string) (result, error) {
			pages := embeddedPages()
			if _, isBuilt := pages.Find(web.StartPage); !isBuilt {
				return result{}, failed(kindSystem, "this knoten was built without its web pages, so there is nothing to open. Run `make web` and then `make go-build`")
			}
			// A name could mean another computer, so only an address in numbers is taken.
			if address, err := netip.ParseAddrPort(listen); err != nil || !address.Addr().IsLoopback() {
				return result{}, usageError("`knoten open` is only for this computer: --listen must be one of its own addresses with a port, such as %s, not %q. "+
					"`knoten serve` offers the notes to other computers", server.UsualAddress, notes.Shorten(listen))
			}
			return p.withVault(ctx, caller, func(v *vault) (result, error) { return v.showInWindow(ctx, pages, listen) })
		}))
	command.Flags().StringVar(&listen, "listen", server.UsualAddress, "start the server on this `ADDRESS` of this computer. Port 0 takes a free one")
	return command
}

// servingPatience is how long `knoten open` waits for a server that has just started to write where it listens, or for one that is
// stopping to end, which takes up to 10 seconds. Tests make it shorter.
var servingPatience = 15 * time.Second

var errSilent = errors.New("does not answer")

func (v *vault) showInWindow(ctx context.Context, pages web.Pages, listen string) (result, error) {
	isEncrypted, err := store.IsEncrypted(v.path)
	if err != nil {
		return result{}, err
	}
	recordPath, err := servingRecordPath(v.path)
	if err != nil {
		return result{}, err
	}
	// Before a server is started or a login link is made: an `open` that can show nothing must change nothing.
	found, err := findBrowser()
	if err != nil {
		return result{}, noBrowser(err)
	}
	options := server.Options{Store: v.store, Notes: v.notes, Access: v.entrance(), Pages: pages, Database: v.path, Encrypted: isEncrypted,
		Listen: listen, MaxUpload: server.UsualMaxUpload, Log: v.program.errors}
	for end := time.Now().Add(servingPatience); ; {
		running, err := v.startServer(ctx, options)
		if err == nil {
			return v.showStarted(ctx, running, found)
		}
		if !errors.Is(err, store.ErrServed) {
			return result{}, explainTakenAddress(err)
		}
		record, isThere := readServingRecord(recordPath)
		if isThere {
			shown, err := v.showRunning(ctx, record, found)
			if !errors.Is(err, errSilent) || !time.Now().Before(end) {
				return shown, err
			}
		} else if !time.Now().Before(end) {
			return result{}, extend(err, "That server did not write where it listens, so it cannot be used. Stop it, and run `knoten open` again", nil)
		}
		select {
		case <-ctx.Done():
			return result{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// explainTakenAddress says what to do when the server cannot listen, which mostly means that another program has the address.
func explainTakenAddress(err error) error {
	var failedCall *net.OpError
	if errors.As(err, &failedCall) && failedCall.Op == "listen" {
		return extend(err, "Another program may have this address, perhaps knoten with another database. Give this one an address of its own with --listen, such as 127.0.0.1:7980", nil)
	}
	return err
}

// noBrowser never repeats the address that was to be shown: it holds the login.
func noBrowser(err error) error {
	return failed(kindSystem, "the notes cannot be shown in a browser: %w. `knoten serve` prints a link that you can open yourself", err)
}

// showStarted serves until the command is stopped or the last page was closed. The server answers before the browser is started, so
// the window never waits.
func (v *vault) showStarted(ctx context.Context, running *server.Server, found browser.Program) (result, error) {
	serving, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan error, 1)
	go func() { ended <- v.runServer(serving, running, true) }()
	document := openDocument{URL: running.URL(), Started: true, OwnWindow: found.HasOwnWindow, Process: os.Getpid()}
	if err := showInBrowser(found, running.LoginLink); err != nil {
		stop() // The link is useless without a server, and the next server replaces it.
		return result{}, errors.Join(noBrowser(err), <-ended)
	}
	// The window is open already, so a line that cannot be written is no reason to stop.
	if v.program.json {
		writeJSON(v.program.output, document)
	} else {
		io.WriteString(v.program.output, printable(fmt.Sprintf("knoten listens on %s\n%s\nClosing the last window or tab with your notes ends this, and so does Ctrl+C\n", running.Address(), document.describeWindow())))
	}
	if err := <-ended; err != nil {
		return result{}, err
	}
	return result{data: map[string]bool{"stopped": true}, text: "Stopped\n"}, nil
}

// showRunning logs in at a server that another process runs for the same database. The new link ends the one before it. It fails with
// errSilent if the server does not answer, perhaps because it is stopping.
func (v *vault) showRunning(ctx context.Context, record servingRecord, found browser.Program) (result, error) {
	if !record.mayGetLogin() {
		return result{}, usageError("the server of this database runs at %s, which is not only for this computer. `knoten open` sends no login there: "+
			"open that address in a browser, and log in with the password", notes.Shorten(record.URL))
	}
	silent := failed(kindInUse, "the server of this database %w at %s. Stop it, and run `knoten open` again", errSilent, notes.Shorten(record.URL))
	if !answersAt(ctx, record.URL, "") {
		return result{}, silent
	}
	code, _, err := v.entrance().ReplaceLink(ctx, v.viewer)
	if err != nil {
		return result{}, err
	}
	// A server does not end by itself while a link waits. So one that still answers after the link was made is there for the window.
	if !answersAt(ctx, record.URL, "") {
		return result{}, errors.Join(silent, v.entrance().RemoveLinks(ctx, v.viewer))
	}
	document := openDocument{URL: record.URL, OwnWindow: found.HasOwnWindow, Process: record.Process}
	if err := showInBrowser(found, record.URL+"/login?code="+code); err != nil {
		return result{}, errors.Join(noBrowser(err), v.entrance().RemoveLinks(ctx, v.viewer)) // Nobody will use the link.
	}
	return result{data: document, text: fmt.Sprintf("knoten already runs at %s, as process %d\n%s\nIf `knoten open` started it, it stops after its last window is closed. To stop it now, press Ctrl+C where it was started, or end that process\n",
		document.URL, document.Process, document.describeWindow())}, nil
}

// serverStatus fails with the exit code 2 whatever the reason is, also without a database: there is no server then.
func (p *program) serverStatus(ctx context.Context) (result, error) {
	path, err := p.databasePath()
	if err != nil {
		return result{}, err
	}
	var record servingRecord
	if recordPath, err := servingRecordPath(path); err == nil {
		record, _ = readServingRecord(recordPath)
	}
	listen, err := netip.ParseAddrPort(record.Listen)
	if err != nil {
		return result{}, failed(kindUnreachable, "no server of this database has written where it listens. `knoten serve` starts one")
	}
	// The server knows this name whatever it listens on.
	name := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), listen.Port())
	if listen.Addr().IsUnspecified() {
		listen = name
	}
	address := url.URL{Scheme: "http", Host: listen.String()} // Escapes the % before the name of a network in an IPv6 address.
	if !answersAt(ctx, address.String(), name.String()) {
		return result{}, failed(kindUnreachable, "no server answers at %s, where the last one of this database listened", listen)
	}
	return result{data: map[string]any{"answers": true, "listen": listen.String()}, text: fmt.Sprintf("The server answers at %s\n", listen)}, nil
}

// answersAt tells whether a knoten server answers at an address of this computer. The host is the name by which the server is
// asked, or empty for the one in the address. The request holds nothing secret.
func answersAt(ctx context.Context, address, host string) bool {
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}, // Without the proxy of the environment.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/healthz", nil)
	if err != nil {
		return false
	}
	request.Host = host
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var health struct {
		OK bool `json:"ok"`
	}
	return response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 1<<10)).Decode(&health) == nil && health.OK
}
