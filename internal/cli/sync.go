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

// device is the database as one that syncs with a server. Several can exist: the lock of a round is a file.
func (v *vault) device() (*sync.Device, error) {
	return sync.New(sync.Options{Store: v.store, Notes: v.notes, Database: v.path})
}

// runServer answers requests until ctx is cancelled, and meanwhile syncs the database if it is connected to a server. When it
// returns, nothing of both runs any more, so the database can be closed.
func (v *vault) runServer(ctx context.Context, running *server.Server) error {
	device, err := v.device()
	if err != nil {
		stopUnused(ctx, running)
		return err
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

// connectionDocument never has the token.
type connectionDocument struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	DeviceID string `json:"device_id"`
}

func newConnectionDocument(connection sync.Connection) connectionDocument {
	return connectionDocument{connection.Address, connection.Name, connection.DeviceID}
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
				if deviceName, err = os.Hostname(); err != nil {
					return result{}, usageError("this computer has no name. Give one with --name: %w", err)
				}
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

// waitingDocument is a note or a file that waits, and why.
type waitingDocument struct {
	ID         *string `json:"id"`   // Of the note, or nil.
	File       *string `json:"file"` // The hash of the file, or nil.
	ToServer   bool    `json:"to_server"`
	Error      *string `json:"error"` // Nil if the reason has no kind.
	Message    string  `json:"message"`
	NeedsOwner bool    `json:"needs_owner"`
}

func newWaitingDocument(waiting sync.Waiting) waitingDocument {
	return waitingDocument{exchange.NilIfEmpty(waiting.NoteID), exchange.NilIfEmpty(waiting.FileHash), waiting.ToServer,
		exchange.NilIfEmpty(waiting.Kind), waiting.Reason, waiting.NeedsOwner}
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
	NotesSent     int               `json:"notes_sent"`
	NotesReceived int               `json:"notes_received"`
	FilesSent     int               `json:"files_sent"`
	FilesReceived int               `json:"files_received"`
	ComparedAll   bool              `json:"compared_all"` // The server was restored from a backup, or does not know this device's changes.
	Waiting       []waitingDocument `json:"waiting"`
	MoreWaiting   int               `json:"more_waiting"` // How many the list leaves out.
	Again         bool              `json:"again"`        // Another sync at once can do more.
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

// syncResult has the exit code 1 if something waits for the owner, as a batch has it for an item that failed.
func syncResult(done sync.Result) result {
	document := syncDocument{done.NotesSent, done.NotesReceived, done.FilesSent, done.FilesReceived, done.ComparedAll, []waitingDocument{}, done.MoreWaiting, done.Again}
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

type syncStatusDocument struct {
	Connection     *connectionDocument `json:"connection"` // Nil if there is none.
	HasSynced      bool                `json:"has_synced"` // False also when everything must be compared again.
	NotesToSend    int                 `json:"notes_to_send"`
	NotesToHide    int                 `json:"notes_to_hide"` // Of those to send: agents can still read them on the server.
	NotesToReceive int                 `json:"notes_to_receive"`
	FilesToReceive int                 `json:"files_to_receive"`
	Problems       []problemDocument   `json:"problems"`
	MoreProblems   int                 `json:"more_problems"` // How many the list leaves out.
}

type problemDocument struct {
	ID       string `json:"id"`
	ToServer bool   `json:"to_server"`
	Message  string `json:"message"`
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
			document := syncStatusDocument{nil, status.HasSynced, status.NotesToSend, status.NotesToHide, status.NotesToReceive, status.FilesToReceive,
				[]problemDocument{}, status.MoreProblems}
			for _, problem := range status.Problems {
				document.Problems = append(document.Problems, problemDocument{problem.NoteID, problem.ToServer, problem.Reason})
			}
			if status.Connection == nil {
				return result{data: document, text: "This database is not connected to a server. `knoten connect` does that\n"}, nil
			}
			connection := newConnectionDocument(*status.Connection)
			document.Connection = &connection
			return result{data: document, text: describeSyncStatus(status)}, nil
		}))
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
		fmt.Fprintf(&text, "%d OF THE NOTES TO SEND ARE HIDDEN HERE AND NOT YET ON THE SERVER, so agents can still read them there if they were sent before\n", status.NotesToHide)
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
	return forOwner(p.notesCommand("disconnect", "Forget the server of this database. Every note stays here",
		func(_ context.Context, v *vault, _ []string) (result, error) {
			device, err := v.device()
			if err != nil {
				return result{}, err
			}
			removed, err := device.Disconnect()
			if errors.Is(err, sync.ErrRoundRunning) { // Waiting would not help: a first sync can take hours, perhaps with the wrong server.
				return result{}, withKind(err, kindInUse, "Stop `knoten serve`, `knoten open` or `knoten sync` with Ctrl+C where it runs, and then run `knoten disconnect` again")
			}
			if err != nil {
				return result{}, syncFailure(err)
			}
			document := struct {
				Disconnected bool                `json:"disconnected"`
				Connection   *connectionDocument `json:"connection"` // Nil if it could not be read.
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
