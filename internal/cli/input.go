package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/pflag"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

// stoppable calls work, which may wait for a person or another program, and returns early if the command is stopped.
func stoppable[T any](ctx context.Context, work func() (T, error)) (T, error) {
	type answer struct {
		value T
		err   error
	}
	answered := make(chan answer, 1)
	go func() {
		value, err := work()
		answered <- answer{value, err}
	}()
	select {
	case given := <-answered:
		return given.value, given.err
	case <-ctx.Done():
		var none T
		return none, ctx.Err()
	}
}

const standardInput = "-"

// readInput reads a file, or what is given on standard input for "-", up to one byte more than limit.
func (p *program) readInput(ctx context.Context, path string, limit int64) ([]byte, error) {
	content, err := stoppable(ctx, func() ([]byte, error) {
		if path == standardInput {
			return io.ReadAll(io.LimitReader(p.input, limit+1))
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(io.LimitReader(file, limit+1))
	})
	if err != nil && ctx.Err() == nil {
		return nil, &failure{kind: kindFile, cause: err}
	}
	return content, err
}

// bodyFlags give the text of a note.
type bodyFlags struct {
	text, file optional
}

func (b *bodyFlags) addTo(flags *pflag.FlagSet) {
	flags.Var(&b.text, "body", "the text, as `TEXT`. A file is safer: shells change some characters")
	flags.Var(&b.file, "body-file", "the text, from the file at `PATH`, or from standard input for -")
}

// read returns nil if no text was given. The size is checked by the notes package.
func (b *bodyFlags) read(ctx context.Context, p *program) (*string, error) {
	if b.text.isSet && b.file.isSet {
		return nil, usageError("--body and --body-file cannot be used together")
	}
	if !b.file.isSet {
		if b.text.isSet {
			p.given = &givenText{text: b.text.value, isElsewhere: true}
		}
		return b.text.pointer(), nil
	}
	text, err := p.readText(ctx, b.file.value, notes.MaxBodySize)
	return &text, err
}

// require is read for a command that needs a text.
func (b *bodyFlags) require(ctx context.Context, p *program) (string, error) {
	text, err := b.read(ctx, p)
	if err != nil {
		return "", err
	}
	if text == nil {
		return "", usageError("a text is needed: use --body-file or --body")
	}
	return *text, nil
}

// isRegularFile tells a file that stays from a pipe, standard input or nothing.
func isRegularFile(path string) bool {
	if path == "" || path == standardInput {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// givenText is a text from the user that is not saved yet.
type givenText struct {
	text string
	file string // The file that holds it, or empty.
	// isElsewhere means that the user still has it, in a file or in the command line. It is then only named after a conflict,
	// when it has to be merged.
	isElsewhere bool
	isCut       bool // It is longer than what was read.
	// isEditorCopy means that knoten made the file for the editor.
	isEditorCopy bool
	isBatch      bool // It is JSON for --batch, and not the text of a note.
}

// readText is readInput for a text that must not be lost if the command fails.
func (p *program) readText(ctx context.Context, path string, limit int64) (string, error) {
	content, err := p.readInput(ctx, path, limit)
	if err != nil {
		return "", err
	}
	p.given = &givenText{text: string(content), isCut: int64(len(content)) > limit}
	if file, isLasting := lastingFile(path); isLasting {
		p.given.file, p.given.isElsewhere = file, true
	}
	return p.given.text, nil
}

// lastingFile tells whether a text will still be in this file later, and returns its full path. A shell can put a deleted file
// behind /dev/stdin, which looks like an ordinary one.
func lastingFile(path string) (string, bool) {
	if !isRegularFile(path) {
		return "", false
	}
	full, err := filepath.Abs(path)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(full)
	isOfSystem := func(path string) bool { return strings.HasPrefix(path, "/dev/") || strings.HasPrefix(path, "/proc/") }
	return full, err == nil && !isOfSystem(full) && !isOfSystem(real)
}

// keepGivenText adds to the error of a failed command where the text of the user is, after writing it to a file if needed.
func (p *program) keepGivenText(err error) error {
	given := p.given
	if given == nil || given.text == "" && given.file == "" || given.isElsewhere && !errors.Is(err, notes.ErrConflict) {
		return err
	}
	remark := ""
	if given.file == "" || given.isEditorCopy {
		remark = ". " + notEncryptedCopy
	}
	if given.file == "" {
		var keepErr error
		name := "note.md"
		if given.isBatch {
			name = "batch.json"
		}
		if given.file, keepErr = keepText(given.text, name); keepErr != nil {
			return extend(err, fmt.Sprintf("Your text could not be kept in a file: %v", keepErr), nil)
		}
	}
	what, details := "Your text", map[string]any{textFile: given.file}
	if given.isBatch {
		what, details = "What you gave for --batch", map[string]any{batchFile: given.file}
	}
	sentence := what + " is in " + given.file
	if given.isCut {
		sentence += ". Only the start of it was read"
		details[textIsCut] = true
	}
	return extend(err, sentence+remark, details)
}

const (
	textFile  = "text_file"
	batchFile = "batch_file"
	textIsCut = "text_is_cut"

	notEncryptedCopy = "This copy is not encrypted. Delete it when you no longer need it"
)

// keepText writes a text to a new private file.
func keepText(text, name string) (path string, err error) {
	folder, err := os.MkdirTemp("", "knoten-text-") // Only its owner can open it.
	if err != nil {
		return "", err
	}
	path = filepath.Join(folder, name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return "", errors.Join(err, os.RemoveAll(folder))
	}
	return path, nil
}

// holdTerminalSignals keeps Ctrl+C and the like from stopping knoten while another program has the terminal. That program
// receives them too, and decides what they mean. Ctrl+Z still stops both, so that the shell can take over.
func (p *program) holdTerminalSignals(ctx context.Context) (release func()) {
	// Not ignored: the other program would inherit that.
	held := make(chan os.Signal, 1)
	signal.Notify(held, os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM)
	signal.Stop(p.interrupts)
	// Closing the window can send several of these, also after the end of the editor. They are held until knoten ends.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGHUP)
	return func() {
		if ctx.Err() == nil {
			signal.Notify(p.interrupts, os.Interrupt)
		}
		signal.Stop(held)
	}
}

// editInEditor lets the user change a text, and returns the file that holds it. After an error, keepGivenText names that file.
func (p *program) editInEditor(ctx context.Context, text string) (edited, path string, err error) {
	editor := strings.Fields(os.Getenv("VISUAL"))
	if len(editor) == 0 {
		editor = strings.Fields(os.Getenv("EDITOR"))
	}
	if len(editor) == 0 {
		return "", "", usageError("no editor is set. Set EDITOR, or give the change with --from and --body-file")
	}
	if path, err = keepText(text, "note.md"); err != nil {
		return "", "", err
	}
	p.given = &givenText{file: path, isEditorCopy: true}
	// Not stopped with the command: the user may be writing in it.
	process := exec.Command(editor[0], append(editor[1:], path)...)
	process.Stdin, process.Stdout, process.Stderr = p.input, p.output, p.errors
	process.Env = slices.DeleteFunc(os.Environ(), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return strings.EqualFold(name, store.KeyVariable) // On Windows, knoten_key is the same variable.
	})
	release := p.holdTerminalSignals(ctx)
	err = process.Run()
	release()
	if _, statErr := os.Stat(path); statErr != nil {
		p.given = nil
		return "", "", failed(kindFile, "the editor %s left no text: %w", editor[0], statErr)
	}
	if err != nil {
		return "", "", failed(kindFile, "the editor %s failed: %w", editor[0], err)
	}
	content, err := p.readInput(ctx, path, notes.MaxBodySize)
	return string(content), path, err
}

// confirm asks before something that cannot be undone. Without a person to ask, --yes is needed.
func (p *program) confirm(ctx context.Context, isConfirmed bool, question string) error {
	if isConfirmed {
		return nil
	}
	if p.json || !isTerminal(p.input) {
		return failed(kindConfirmation, "%s This needs --yes", question)
	}
	fmt.Fprint(p.errors, printable(question+" [y/N] "))
	line, err := stoppable(ctx, func() (string, error) {
		line, err := bufio.NewReader(p.input).ReadString('\n')
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return line, err
	})
	if err != nil {
		return err
	}
	if !strings.HasSuffix(line, "\n") {
		fmt.Fprintln(p.errors)
	}
	if answer := strings.ToLower(strings.TrimSpace(line)); answer != "y" && answer != "yes" {
		return failed(kindConfirmation, "not confirmed, so nothing was changed")
	}
	return nil
}

func isTerminal(input io.Reader) bool {
	file, isFile := input.(*os.File)
	if !isFile {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
