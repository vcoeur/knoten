package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
	"github.com/vcoeur/knoten/internal/sync"
)

// syncPace is how often a server syncs its own database with the server that it is connected to. Tests make it faster.
var syncPace = sync.UsualPace

// pageGrace is how long `knoten open` waits for another page after its last one was closed, and lastSyncLimit how long the sync after
// that may take. Tests make them shorter.
var (
	pageGrace     = 5 * time.Second
	lastSyncLimit = 20 * time.Second
)

// computerName is replaced by tests.
var computerName = os.Hostname

// device is the database as one that syncs with a server. Several can exist: the lock of a round is a file.
func (v *vault) device() (*sync.Device, error) {
	return sync.New(sync.Options{Store: v.store, Notes: v.notes, Database: v.path})
}

// runServer answers requests until ctx is cancelled, and meanwhile syncs the database if it is connected to a server. When it
// returns, nothing of both runs any more, so the database can be closed. With endsWithPages, it also ends after the last page was closed
// and a last sync.
func (v *vault) runServer(ctx context.Context, running *server.Server, endsWithPages bool) error {
	device, err := v.device()
	if err != nil {
		stopUnused(ctx, running)
		return err
	}
	running.SyncState = func(ctx context.Context) (exchange.SyncState, error) { return syncStateOf(ctx, device) }
	running.SyncNow = device.SyncNow
	if endsWithPages {
		running.PageGrace, running.LastWork = pageGrace, func(ctx context.Context) { syncLast(ctx, device) }
	}
	following, stop := context.WithCancel(ctx)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		device.Follow(following, syncPace, slog.New(slog.NewTextHandler(v.program.errors, nil)))
	}()
	defer func() {
		stop()
		<-ended
	}()
	return running.Run(ctx)
}

// syncLast asks for a sync and waits for its end, but not for long. What then still waits is sent at the next start.
func syncLast(ctx context.Context, device *sync.Device) {
	limited, cancel := context.WithTimeout(ctx, lastSyncLimit)
	defer cancel()
	device.SyncNow()
	for device.IsSyncing() {
		select {
		case <-limited.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func newConnectionDocument(connection sync.Connection) exchange.Connection {
	return exchange.Connection{Address: connection.Address, Name: connection.Name, DeviceID: connection.DeviceID}
}

func (p *program) connectCommand() *cobra.Command {
	var name optional
	var isConfirmed bool
	command := forOwner(p.command("connect [CODE]", "Connect this database to your server, with a pairing code from `knoten device add` there",
		func(ctx context.Context, caller caller, arguments []string) (result, error) {
			code, err := p.readPairingCode(ctx, arguments)
			if err != nil {
				return result{}, err
			}
			deviceName := name.value
			if !name.isSet {
				if deviceName, err = computerName(); err != nil {
					return result{}, usageError("this computer has no name. Give one with --name: %w", err)
				}
				deviceName = access.ShortDeviceName(deviceName)
			}
			return p.withVault(ctx, caller, func(v *vault) (result, error) { return v.connect(ctx, code, deviceName, isConfirmed) })
		}))
	command.Long = command.Short + ".\n\n" +
		"Without CODE, it is asked for without showing it, or read from standard input. That is safer: other programs can see arguments, and shells keep them. " +
		"The code works once and for 10 minutes.\n\n" +
		"It shows the address of the server and asks before it sends anything. Then `knoten sync` exchanges the notes, or a `knoten serve` that runs for this database does."
	command.Flags().Var(&name, "name", "the `NAME` of this device on the server, instead of the name of this computer")
	addConfirmation(&isConfirmed, command)
	return command
}

// readPairingCode reads the code from the argument, or from the terminal or standard input. Its errors never repeat it.
func (p *program) readPairingCode(ctx context.Context, arguments []string) (access.PairingCode, error) {
	const longestCode = 4 << 10 // Far more than a code needs.
	if len(arguments) > 0 && arguments[0] != standardInput {
		return access.ReadPairingCode(arguments[0])
	}
	if isTerminal(p.input) {
		text, err := p.askSecretly(ctx, "Pairing code, which is not shown: ")
		if err != nil {
			return access.PairingCode{}, err
		}
		return access.ReadPairingCode(text)
	}
	text, err := p.readInput(ctx, standardInput, longestCode)
	if err != nil {
		return access.PairingCode{}, err
	}
	return access.ReadPairingCode(string(text))
}

func (v *vault) connect(ctx context.Context, code access.PairingCode, name string, isConfirmed bool) (result, error) {
	device, err := v.device()
	if err != nil {
		return result{}, err
	}
	// Before the question, although Connect checks it again.
	if _, err := device.Connection(); err == nil {
		return result{}, syncFailure(sync.ErrAlreadyConnected)
	} else if !errors.Is(err, sync.ErrNotConnected) {
		return result{}, syncFailure(err)
	}
	question := fmt.Sprintf("This code leads to the server at %s. All notes of this database will go there with the next sync, with their files and earlier versions, "+
		"hidden ones and the trash too, and the notes of that server will come here. Whoever made the code can then read them, so go on only if it is your own server. Connect this database to it, as the device %q?",
		code.Address, name)
	if err := v.program.confirm(ctx, isConfirmed, question); err != nil {
		return result{}, err
	}
	connection, err := device.Connect(ctx, code, name)
	if err != nil {
		return result{}, connectFailure(err, name)
	}
	return result{data: newConnectionDocument(connection), text: fmt.Sprintf("Connected to %s as the device %q, with the id %s\n"+
		"Nothing was exchanged yet. Run `knoten sync` now. If `knoten serve` runs for this database, it syncs by itself\n",
		connection.Address, connection.Name, connection.DeviceID)}, nil
}

// connectFailure adds what may be left on the server: after some errors, the device exists there and nobody can use it.
func connectFailure(err error, name string) error {
	var ownDatabase *sync.DatabaseError
	var network *net.OpError
	var refused *sync.ServerError
	wasNeverSent := errors.As(err, &network) && network.Op == "dial"
	hasFailed := errors.As(err, &refused) && refused.Status >= http.StatusInternalServerError // A proxy can also give up while the server goes on.
	switch {
	case errors.Is(err, sync.ErrSameDatabase), errors.Is(err, sync.ErrBadConnection):
		kind, advice := adviceOnSync(err)
		isThere := fmt.Sprintf("THE DEVICE %q NOW EXISTS ON THE SERVER, and nothing can use it. Remove it there, with `knoten device remove` or in the settings of the web pages", name)
		if errors.Is(err, sync.ErrSameDatabase) {
			isThere += ". " + advice
		}
		return withKind(err, kind, isThere)
	case errors.Is(err, sync.ErrUnreachable) && !wasNeverSent, hasFailed, errors.Is(err, sync.ErrBadAnswer), errors.As(err, &ownDatabase), errors.Is(err, context.Canceled):
		return extend(syncFailure(err), fmt.Sprintf("The server may have made the device %q all the same. Look there with `knoten device list`, and remove it before you use a new code", name), nil)
	}
	return syncFailure(err)
}

func newWaitingDocument(waiting sync.Waiting) exchange.SyncWaiting {
	return exchange.SyncWaiting{ID: exchange.NilIfEmpty(waiting.NoteID), File: exchange.NilIfEmpty(waiting.FileHash), ToServer: waiting.ToServer,
		Error: exchange.NilIfEmpty(waiting.Kind), Message: waiting.Reason, NeedsOwner: waiting.NeedsOwner}
}

func describeWaiting(waiting sync.Waiting) string {
	what, way := "note "+waiting.NoteID, "from the server"
	if waiting.FileHash != "" {
		what = "file " + waiting.FileHash
	}
	if waiting.ToServer {
		way = "to the server"
	}
	return fmt.Sprintf("  %s, %s: %s\n", what, way, waiting.Reason)
}

type syncDocument struct {
	NotesSent     int                    `json:"notes_sent"`
	NotesReceived int                    `json:"notes_received"`
	FilesSent     int                    `json:"files_sent"`
	FilesReceived int                    `json:"files_received"`
	Conflicts     int                    `json:"conflicts"`    // The conflict notes that this sync made.
	ComparedAll   bool                   `json:"compared_all"` // The server was restored from a backup, or does not know this device's changes.
	Waiting       []exchange.SyncWaiting `json:"waiting"`
	MoreWaiting   int                    `json:"more_waiting"` // How many the list leaves out.
	Again         bool                   `json:"again"`        // Another sync at once can do more.
}

func (p *program) syncCommand() *cobra.Command {
	command := forOwner(p.notesCommand("sync", "Exchange notes and files with the server now",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			device, err := v.device()
			if err != nil {
				return result{}, err
			}
			done, err := device.Sync(ctx)
			if err != nil {
				before := ""
				if done.NotesSent+done.NotesReceived+done.FilesSent+done.FilesReceived > 0 {
					before = "Before that: " + describeExchanged(done)
				}
				if done.Conflicts > 0 {
					before += ". " + describeConflicts(done.Conflicts)
				}
				return result{}, extend(syncFailure(err), before, nil)
			}
			return syncResult(done), nil
		}))
	command.AddCommand(p.syncStatusCommand())
	return command
}

func describeExchanged(done sync.Result) string {
	return fmt.Sprintf("%d notes and %d files sent, %d notes and %d files received", done.NotesSent, done.FilesSent, done.NotesReceived, done.FilesReceived)
}

func describeConflicts(count int) string {
	return fmt.Sprintf("Conflict notes made: %d. They keep what was changed here, because it contradicts the server. `knoten search conflict` finds them, "+
		"and the web pages compare them, under \"Conflicts\"", count)
}

// syncResult has the exit code 1 if something waits for the owner, as a batch has it for an item that failed.
func syncResult(done sync.Result) result {
	document := syncDocument{done.NotesSent, done.NotesReceived, done.FilesSent, done.FilesReceived, done.Conflicts, done.ComparedAll, []exchange.SyncWaiting{}, done.MoreWaiting, done.Again}
	outcome, unlistedForOwner := result{}, done.NeedOwner
	if done.NeedOwner > 0 {
		outcome.code = exitUserError
	}
	var forOwner, forLater strings.Builder
	for _, waiting := range done.Waiting {
		document.Waiting = append(document.Waiting, newWaitingDocument(waiting))
		if waiting.NeedsOwner {
			unlistedForOwner--
			forOwner.WriteString(describeWaiting(waiting))
		} else {
			forLater.WriteString(describeWaiting(waiting))
		}
	}
	outcome.data, outcome.text = document, "Done: "+describeExchanged(done)+"\n"
	if done.Conflicts > 0 {
		outcome.text += describeConflicts(done.Conflicts) + "\n"
	}
	if done.ComparedAll {
		outcome.text += "The server did not know what this device had read, as after a restore from a backup, so every note was compared\n"
	}
	if done.Again {
		outcome.text += "There is more to do. Run `knoten sync` again\n"
	}
	if forOwner.Len() > 0 {
		outcome.text += "THESE NEED YOU, because another sync does not help by itself:\n" + forOwner.String()
	}
	if forLater.Len() > 0 {
		outcome.text += "These wait for a later sync:\n" + forLater.String()
	}
	if done.MoreWaiting > 0 {
		outcome.text += fmt.Sprintf("%d more wait, which are not listed. %d of these need you\n", done.MoreWaiting, unlistedForOwner)
	}
	return outcome
}

func (p *program) syncStatusCommand() *cobra.Command {
	return forOwner(p.notesCommand("status", "Show the server of this database, what waits and what went wrong, without asking the server",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			device, err := v.device()
			if err != nil {
				return result{}, err
			}
			status, err := device.Status(ctx)
			if err != nil {
				return result{}, syncFailure(err)
			}
			document := newSyncStatusDocument(status)
			if status.Connection == nil {
				return result{data: document, text: "This database is not connected to a server. `knoten connect` does that\n"}, nil
			}
			return result{data: document, text: describeSyncStatus(status)}, nil
		}))
}

func newSyncStatusDocument(status sync.Status) exchange.SyncStatus {
	document := exchange.SyncStatus{HasSynced: status.HasSynced, NotesToSend: status.NotesToSend, NotesToHide: status.NotesToHide,
		NotesToReceive: status.NotesToReceive, FilesToReceive: status.FilesToReceive, Problems: []exchange.SyncProblem{}, MoreProblems: status.MoreProblems}
	for _, problem := range status.Problems {
		document.Problems = append(document.Problems, exchange.SyncProblem{ID: problem.NoteID, ToServer: problem.ToServer, Message: problem.Reason})
	}
	if status.Connection != nil {
		connection := newConnectionDocument(*status.Connection)
		document.Connection = &connection
	}
	return document
}

// syncStateOf puts together what the database and the loop of a server know of its sync.
func syncStateOf(ctx context.Context, device *sync.Device) (exchange.SyncState, error) {
	isSyncing := device.IsSyncing() // First. Otherwise a sync that ends meanwhile could seem to be over with the state from before it.
	status, err := device.Status(ctx)
	if errors.Is(err, sync.ErrBadConnection) {
		state := exchange.NewSyncState("bad_connection", "")
		state.Error, state.Message = explainSync(err)
		return state, nil
	}
	if err != nil {
		return exchange.SyncState{}, err
	}
	if status.Connection == nil {
		return exchange.NotConnected(), nil
	}
	following := device.Following(*status.Connection)
	state := exchange.NewSyncState(string(following.State), following.Message)
	state.SyncStatus, state.Syncing = newSyncStatusDocument(status), isSyncing
	state.MoreWaiting, state.NeedOwner = following.MoreWaiting, following.NeedOwner
	for _, waiting := range following.Waiting {
		state.Waiting = append(state.Waiting, newWaitingDocument(waiting))
	}
	if !following.LastSuccess.IsZero() {
		moment := exchange.Moment(following.LastSuccess)
		state.LastSuccess = &moment
	}
	if following.Err != nil {
		kind, message := explainSync(following.Err)
		state.Error, state.Message = kind, state.Message+": "+message
	}
	return state, nil
}

// explainSync returns the kind of an error, or nil, and what `knoten sync` says of it.
func explainSync(err error) (kind *string, message string) {
	name, advice := adviceOnSync(err)
	if message = err.Error(); advice != "" {
		message += ". " + advice
	}
	return exchange.NilIfEmpty(name), message
}

func describeSyncStatus(status sync.Status) string {
	hasSynced := "yes"
	if !status.HasSynced {
		hasSynced = "not yet, or everything must be compared again. The next sync does that"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Server      %s\nDevice      %q, with the id %s\nHas synced  %s\nTo send     %d notes\nTo receive  %d notes, %d files\n",
		status.Connection.Address, status.Connection.Name, status.Connection.DeviceID, hasSynced, status.NotesToSend, status.NotesToReceive, status.FilesToReceive)
	if status.NotesToHide > 0 {
		fmt.Fprintf(&text, "%d NOTES ARE HIDDEN HERE AND PERHAPS NOT YET ON THE SERVER, so agents can perhaps still read them there\n", status.NotesToHide)
	}
	if len(status.Problems) > 0 {
		text.WriteString("Problems of the last try:\n")
	}
	for _, problem := range status.Problems {
		text.WriteString(describeWaiting(problem))
	}
	if status.MoreProblems > 0 {
		fmt.Fprintf(&text, "%d more problems are not listed\n", status.MoreProblems)
	}
	text.WriteString("Whether a file cannot be sent is only known during a sync: `knoten sync` lists it\n")
	return text.String()
}

func (p *program) disconnectCommand() *cobra.Command {
	var isConfirmed bool
	command := forOwner(p.notesCommand("disconnect", "Forget the server of this database. Every note stays here",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			device, err := v.device()
			if err != nil {
				return result{}, err
			}
			if question := disconnectQuestion(device.Status(ctx)); question != "" {
				if err := p.confirm(ctx, isConfirmed, question); err != nil {
					return result{}, err
				}
			}
			removed, err := device.Disconnect()
			if errors.Is(err, sync.ErrRoundRunning) { // Waiting would not help: a first sync can take hours, perhaps with the wrong server.
				return result{}, withKind(err, kindInUse, "Stop `knoten serve`, `knoten open` or `knoten sync` with Ctrl+C where it runs, and then run `knoten disconnect` again")
			}
			if err != nil {
				return result{}, syncFailure(err)
			}
			document := struct {
				Disconnected bool                 `json:"disconnected"`
				Connection   *exchange.Connection `json:"connection"` // Nil if it could not be read.
			}{Disconnected: true}
			if removed == (sync.Connection{}) {
				return result{data: document, text: "Disconnected. The connection was damaged, so its server is not known. Every note stays here\n" +
					"The server still knows this device: remove it there, with `knoten device remove` or in the settings of the web pages\n"}, nil
			}
			connection := newConnectionDocument(removed)
			document.Connection = &connection
			return result{data: document, text: fmt.Sprintf("Disconnected from %s. Every note stays here\n"+
				"The server still knows the device %q: remove it there, with `knoten device remove %s` or in the settings of the web pages\n",
				removed.Address, removed.Name, removed.DeviceID)}, nil
		}))
	addConfirmation(&isConfirmed, command)
	return command
}

// disconnectQuestion warns of notes that nothing would hide on the server any more. It is empty if there are none, or if the connection
// is missing or damaged, so that such a connection can always be removed.
func disconnectQuestion(status sync.Status, err error) string {
	const advice = "If this is the right server, `knoten sync` first hides them there. Disconnect all the same?"
	switch {
	case errors.Is(err, sync.ErrBadConnection):
		return ""
	case err != nil:
		return "It is not known whether agents can still read notes on the server that are hidden here. " + advice
	case status.Connection == nil || status.NotesToHide == 0:
		return ""
	}
	return fmt.Sprintf("Notes that are hidden here, and that agents can perhaps still read on the server: %d. %s", status.NotesToHide, advice)
}

func withKind(err error, kind, advice string) error {
	extended := extend(err, advice, nil)
	extended.kind = kind
	return extended
}

// syncFailure gives an error of internal/sync its kind, and adds what the owner can do and what the server or the network said.
func syncFailure(err error) error {
	kind, advice := adviceOnSync(err)
	if kind == "" {
		return err
	}
	return withKind(err, kind, advice)
}

// adviceOnSync returns no kind for an error that has one without it.
func adviceOnSync(err error) (kind, advice string) {
	var refused *sync.ServerError
	var unreachable *sync.UnreachableError
	var ownDatabase *sync.DatabaseError
	switch {
	case errors.Is(err, sync.ErrNotConnected):
		return kindNotConnected, "`knoten connect` connects it"
	case errors.Is(err, sync.ErrAlreadyConnected):
		return kindAlreadyConnected, "`knoten sync status` shows which one, and `knoten disconnect` ends that"
	case errors.Is(err, sync.ErrBadConnection):
		return kindFile, "`knoten disconnect` removes the connection, also a damaged one"
	case errors.Is(err, sync.ErrRoundRunning):
		return kindInUse, "Try again in a moment. A `knoten serve` that runs for this database syncs by itself, and a first sync can take long"
	case errors.Is(err, sync.ErrSameDatabase):
		return kindWrongServer, "Connect an empty database instead: `knoten init --database FILE` makes one"
	case errors.Is(err, sync.ErrOtherServer):
		return kindWrongServer, "If you want to sync with the server that is there now, run `knoten disconnect`, and then `knoten connect` with a new code from it"
	case errors.Is(err, sync.ErrOtherProtocol):
		return kindWrongServer, "After the update, start `knoten serve` or `knoten open` again if it runs"
	case errors.Is(err, sync.ErrRedirected):
		return kindWrongServer, "Open the address in a browser to see where it leads. On the server, make a new code for that address with `knoten device add --public-url URL`, " +
			"and give it to `knoten connect`. If this database is connected already, run `knoten disconnect` before"
	case errors.Is(err, sync.ErrDeviceRemoved):
		return kindUnauthorized, "Run `knoten disconnect`, and then `knoten connect` with a new code"
	case errors.Is(err, sync.ErrCodeRefused):
		return kindUnauthorized, "Make a new one on the server, with `knoten device add` or in the settings of the web pages"
	case errors.As(err, &unreachable):
		return kindUnreachable, fmt.Sprintf("The network says: %v", errors.Unwrap(unreachable))
	case errors.Is(err, sync.ErrUnreachable):
		return kindUnreachable, ""
	case errors.Is(err, sync.ErrBadAnswer):
		return kindOf(err).name, "Perhaps no knoten server is at this address, or the network asks for a login first. Open the address in a browser to see what is there"
	case errors.As(err, &ownDatabase):
		return kindOfDatabase(errors.Unwrap(ownDatabase)), fmt.Sprintf("It says: %v", errors.Unwrap(ownDatabase))
	case errors.As(err, &refused):
		return adviceOnRefusal(refused)
	case errors.Is(err, notes.ErrUnknownPosition), errors.Is(err, notes.ErrMissingParent):
		return kindServerFailed, "The server asks for that again and again. Try again later"
	}
	return "", ""
}

// kindOfDatabase leaves out the kinds that only a server has: they have the exit code 0, which would mean that the command worked.
func kindOfDatabase(cause error) string {
	if kind := kindOf(cause); kind.code != 0 {
		return kind.name
	}
	return kindSystem
}

// adviceOnRefusal keeps the kind of the server only where it says the same here. Its in_use, for example, is about its own database.
func adviceOnRefusal(refused *sync.ServerError) (kind, advice string) {
	switch {
	case errors.Is(refused, access.ErrDeviceNameTaken):
		return kindExists, "The code still works. Give another name with --name"
	case errors.Is(refused, access.ErrBadDeviceName):
		kind = exchange.KindInvalid
		advice = "The code still works. Give another name with --name. "
	case refused.Kind == kindTooManyAttempts, refused.Kind == kindDiskFull:
		kind = refused.Kind
	default:
		kind = kindServerFailed
	}
	switch {
	case refused.Message != "":
		advice += fmt.Sprintf("The server says: %q. ", refused.Message)
	case refused.Kind == "" && slices.Contains([]int{http.StatusNotFound, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}, refused.Status):
		advice += "Perhaps no knoten server is at this address, or it does not run at the moment. "
	}
	if refused.RetryAfter > 0 {
		advice += fmt.Sprintf("It asks to wait for %d seconds", refused.RetryAfter/time.Second)
	}
	return kind, strings.TrimSuffix(advice, ". ")
}
