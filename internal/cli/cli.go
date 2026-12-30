// Package cli is the command line of knoten. It reads arguments, calls the packages that hold the rules, and prints.
// It adds no rule about notes.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Main runs the command that the arguments of this process name, and returns the exit code.
func Main() int {
	terminated, stopListening := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	ctx, stop := context.WithCancel(terminated)
	defer stop()
	p := newProgram(os.Stdin, os.Stdout, os.Stderr)
	signal.Notify(p.interrupts, os.Interrupt)
	go func() {
		<-p.interrupts
		stop()
	}()
	context.AfterFunc(ctx, func() { // A second Ctrl+C ends the program at once.
		stopListening()
		signal.Stop(p.interrupts)
	})
	return p.run(ctx, os.Args[1:])
}

// program is one run of knoten.
type program struct {
	input          io.Reader
	output, errors io.Writer
	now            func() time.Time
	interrupts     chan os.Signal // Receives Ctrl+C, except while an editor has the terminal.

	// Set by the flags that every command has.
	json                             bool
	database, keyFile, agent, access optional

	arguments    []string
	flagsAreRead bool
	given        *givenText // Nil if there is no text that could be lost.
	outcome      *result    // Nil if only help was printed.
}

func newProgram(input io.Reader, output, errors io.Writer) *program {
	return &program{input: input, output: output, errors: errors, now: time.Now, interrupts: make(chan os.Signal, 1)}
}

func (p *program) run(ctx context.Context, arguments []string) (code int) {
	p.arguments = arguments
	root := p.commands()
	root.SetArgs(arguments)
	root.SetOut(p.output)
	root.SetErr(p.errors)
	err := root.ExecuteContext(ctx)
	if !p.flagsAreRead {
		p.json = asksForJSON(arguments)
	}
	if err != nil {
		return p.reportFailure(ctx, p.keepGivenText(orStopped(ctx, err)))
	}
	if p.outcome == nil {
		return 0
	}
	return p.reportResult(*p.outcome)
}

// asksForJSON looks for --json when the flags could not be read, so that this error is reported as JSON too.
func asksForJSON(arguments []string) bool {
	if end := slices.Index(arguments, "--"); end >= 0 {
		arguments = arguments[:end]
	}
	return slices.ContainsFunc(arguments, func(argument string) bool {
		value, hasValue := strings.CutPrefix(argument, "--json=")
		isTrue, _ := strconv.ParseBool(value)
		return argument == "--json" || hasValue && isTrue
	})
}

// optional is a flag that tells an empty value from none.
type optional struct {
	value string
	isSet bool
}

func (o *optional) Set(value string) error { o.value, o.isSet = value, true; return nil }
func (o *optional) String() string         { return o.value }
func (o *optional) Type() string           { return "text" }

func (o *optional) pointer() *string {
	if !o.isSet {
		return nil
	}
	return &o.value
}

const (
	groupStart    = "start"
	groupRead     = "read"
	groupWrite    = "write"
	groupHistory  = "history"
	groupFiles    = "files"
	groupInbox    = "inbox"
	groupSafety   = "safety"
	groupMarkdown = "markdown"
	groupAgents   = "agents"
	groupServer   = "server"
	groupSync     = "sync"
)

func (p *program) commands() *cobra.Command {
	var asksForVersion bool
	version := p.versionCommand()
	root := &cobra.Command{
		Use:           "knoten",
		Short:         "Keep linked notes in one local database",
		Long:          "knoten keeps linked notes in one local database, which can be encrypted.\n\n" + describeVariables(),
		SilenceErrors: true, SilenceUsage: true,
		SuggestionsMinimumDistance: 2,
		CompletionOptions:          cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.Args = func(_ *cobra.Command, given []string) error {
		p.flagsAreRead = true
		if len(given) == 0 {
			return nil
		}
		return noSuchCommand(root, given[0])
	}
	root.RunE = func(*cobra.Command, []string) error {
		if asksForVersion {
			return version.RunE(version, nil)
		}
		if p.json {
			return usageError("no command was given. `knoten schema --json` lists them")
		}
		return root.Help()
	}
	root.SetFlagErrorFunc(explainFlagError)
	root.SetHelpCommand(p.helpCommand(root))
	root.Flags().BoolVar(&asksForVersion, "version", false, "show the version of knoten") // The flag of the library ignores --json.
	flags := root.PersistentFlags()
	flags.BoolVar(&p.json, "json", false, "print one JSON document")
	flags.Var(&p.database, "database", "use the database at `PATH`")
	flags.Var(&p.keyFile, "key-file", "read the encryption key from the file at `PATH`")
	flags.Var(&p.agent, "agent", "act as the agent with this `NAME`, which never sees hidden notes")
	flags.Var(&p.access, "access", "what the agent may do. `ACCESS` is read, append or write")

	add := func(group, title string, commands ...*cobra.Command) {
		root.AddGroup(&cobra.Group{ID: group, Title: title + ":"})
		for _, command := range commands {
			command.GroupID = group
		}
		root.AddCommand(commands...)
	}
	add(groupStart, "Start", p.initCommand(), p.statusCommand(), version, p.licensesCommand(), p.schemaCommand(root))
	add(groupRead, "Read", p.readCommand(), p.listCommand(), p.searchCommand(), p.linksCommand(), p.backlinksCommand(),
		p.graphCommand(), p.unresolvedCommand(), p.tagsCommand(), p.kindsCommand(), p.duplicatesCommand())
	add(groupWrite, "Write", p.createCommand(), p.editCommand(), p.appendCommand(), p.renameCommand(), p.deleteCommand(),
		p.restoreCommand(), p.trashCommand(), p.purgeCommand(), p.hideCommand(true), p.hideCommand(false))
	add(groupHistory, "History", p.historyCommand(), p.revertCommand())
	add(groupFiles, "Files", p.uploadCommand(), p.downloadCommand(), p.attachmentsCommand())
	add(groupInbox, "Capture", p.inboxCommand())
	add(groupSafety, "Safety", p.backupCommand(), p.checkCommand(), p.repairCommand(), p.compactCommand())
	add(groupMarkdown, "Markdown", p.exportCommand(), p.importCommand())
	add(groupAgents, "Agents", p.skillCommand())
	add(groupServer, "Server", p.serveCommand(), p.openCommand(), p.passwordCommand(), p.tokenCommand(), p.deviceCommand())
	add(groupSync, "Sync with your server", p.connectCommand(), p.syncCommand(), p.disconnectCommand())
	root.AddCommand(leftOutCommands()...)
	return root
}

func noSuchCommand(root *cobra.Command, name string) error {
	if similar := root.SuggestionsFor(name); len(similar) > 0 {
		return usageError("there is no command %q. Close to it: %s", name, strings.Join(similar, ", "))
	}
	return usageError("there is no command %q. `knoten help` lists them", name)
}

// explainFlagError says it in words of knoten: the library quotes functions of Go.
func explainFlagError(command *cobra.Command, err error) error {
	var badValue *pflag.InvalidValueError
	if errors.As(err, &badValue) {
		wanted := map[string]string{"int": "a whole number", "bool": "true or false"}[badValue.GetFlag().Value.Type()]
		return usageError("--%s must be %s, not %q", badValue.GetFlag().Name, wanted, badValue.GetValue())
	}
	var unknown *pflag.NotExistError
	var malformed *pflag.InvalidSyntaxError
	takesArguments := len(strings.Fields(command.Use)) > 1
	if takesArguments && (errors.As(err, &unknown) || errors.As(err, &malformed)) {
		return usageError("%w. If it is a title or a text, put it at the end, after --, as in `%s -- \"-1 degree\"`", err, command.CommandPath())
	}
	return &failure{kind: kindUsage, cause: err}
}

// helpCommand replaces the one of the library, which treats an unknown command as a success.
func (p *program) helpCommand(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use: "help [COMMAND]", Short: "Show how to use a command",
		Args: func(*cobra.Command, []string) error {
			p.flagsAreRead = true
			return nil
		},
		RunE: func(_ *cobra.Command, arguments []string) error {
			wanted, rest, err := root.Find(arguments)
			if err != nil || len(rest) > 0 {
				return noSuchCommand(root, strings.Join(arguments, " "))
			}
			if wanted.Hidden { // It only says what to use instead.
				return wanted.RunE(wanted, nil)
			}
			wanted.InitDefaultHelpFlag()
			return wanted.Help()
		},
	}
}

// Annotations of a command.
const (
	isOwnerOnly = "owner only"
	isGroup     = "group" // It only holds other commands.
)

type action func(ctx context.Context, caller caller, arguments []string) (result, error)

// command returns a command. The words in use after its name are its arguments, and those in brackets can be left out.
func (p *program) command(use, short string, run action) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Annotations: map[string]string{},
		Args: func(command *cobra.Command, given []string) error {
			p.flagsAreRead = true
			return checkArguments(command, given)
		},
		RunE: func(command *cobra.Command, arguments []string) error {
			caller, err := p.identifyCaller()
			if err != nil {
				return err
			}
			if command.Annotations[isOwnerOnly] != "" {
				if err := caller.viewer.RequireOwner(); err != nil {
					return fmt.Errorf("%w: `%s` is for the owner of the notes", err, command.CommandPath())
				}
			}
			outcome, err := run(command.Context(), caller, arguments)
			if err == nil {
				p.outcome = &outcome
			}
			return err
		},
	}
}

func checkArguments(command *cobra.Command, given []string) error {
	wanted := strings.Fields(command.Use)[1:]
	for position, name := range wanted {
		if position >= len(given) && !strings.HasPrefix(name, "[") {
			return usageError("`%s` needs %s", command.CommandPath(), strings.Join(wanted[position:], " "))
		}
	}
	if len(given) > len(wanted) { // Without the text that is too much: it can be a pairing code, or a part of one.
		return usageError("`%s` has too many arguments: %d instead of %d. Put quotes around a title with spaces", command.CommandPath(), len(given), len(wanted))
	}
	return nil
}

func forOwner(command *cobra.Command) *cobra.Command {
	command.Annotations[isOwnerOnly] = "true"
	return command
}

// notesCommand returns a command that works on the notes of the database.
func (p *program) notesCommand(use, short string, run func(context.Context, *vault, []string) (result, error)) *cobra.Command {
	return p.command(use, short, func(ctx context.Context, caller caller, arguments []string) (result, error) {
		return p.withVault(ctx, caller, func(v *vault) (result, error) { return run(ctx, v, arguments) })
	})
}

// withVault opens the database for use. Commands read the text of a note before it, so that no failure loses the text.
func (p *program) withVault(ctx context.Context, caller caller, use func(*vault) (result, error)) (result, error) {
	opened, err := p.open(ctx, caller)
	if err != nil {
		return result{}, err
	}
	// Everything that was saved is already on the disk, so an error here loses nothing.
	defer opened.store.Close()
	return use(opened)
}

// groupCommand returns a command that only holds others.
func (p *program) groupCommand(name, short string, children ...*cobra.Command) *cobra.Command {
	var names []string
	for _, child := range children {
		names = append(names, child.Name())
	}
	group := &cobra.Command{
		Use: name, Short: short, Annotations: map[string]string{isGroup: "true"},
		Args: func(command *cobra.Command, given []string) error {
			p.flagsAreRead = true
			return usageError("`%s` needs one of these commands: %s", command.CommandPath(), strings.Join(names, ", "))
		},
		Run: func(*cobra.Command, []string) {},
	}
	group.AddCommand(children...)
	return group
}

// leftOut says what to do instead of the commands of the Python version that this one does not have.
var leftOut = map[string]string{
	"verify":    "use `knoten check`",
	"reindex":   "use `knoten repair`",
	"reset":     "there is no copy to reset: the database is the only place of your notes",
	"path":      "notes are not files any more: use `knoten read`",
	"config":    "there is no settings file: `knoten help` lists the environment variables",
	"mcp":       "it is not in this version",
	"similar":   "it is not in this version",
	"citekeys":  "it is not in this version",
	"reference": "it is not in this version",
}

func leftOutCommands() []*cobra.Command {
	// Someone who types it to read a hidden note must not make the note visible to agents.
	commands := []*cobra.Command{refusedCommand("show",
		usageError("there is no command \"show\". Use `knoten read` to read a note, and `knoten unhide` to let agents see it"))}
	for name, reason := range leftOut {
		commands = append(commands, refusedCommand(name, failed(kindUnavailable, "`knoten %s` does not exist here: %s", name, reason)))
	}
	return commands
}

func refusedCommand(name string, refusal error) *cobra.Command {
	return &cobra.Command{Use: name, Hidden: true, DisableFlagParsing: true, RunE: func(*cobra.Command, []string) error { return refusal }}
}
