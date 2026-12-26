package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

type initDocument struct {
	Database   string  `json:"database"`
	Encrypted  bool    `json:"encrypted"`
	KeyFile    *string `json:"key_file"` // Nil if there is no key, or if it is in KNOTEN_KEY.
	KeyCreated bool    `json:"key_created"`
}

func (p *program) initCommand() *cobra.Command {
	var isPlain bool
	command := forOwner(p.command("init", "Create the database, encrypted unless --plain is given",
		func(ctx context.Context, _ caller, _ []string) (result, error) { return p.createDatabase(ctx, isPlain) }))
	command.Flags().BoolVar(&isPlain, "plain", false, "do not encrypt the database")
	return command
}

func (p *program) createDatabase(ctx context.Context, isPlain bool) (result, error) {
	path, err := p.databasePath()
	if err != nil {
		return result{}, err
	}
	// Before the key is made, although store.Create checks it again.
	if _, err := os.Lstat(path); err == nil {
		return result{}, failed(kindExists, "there is already a file at %s", path)
	}
	document := initDocument{Database: path, Encrypted: !isPlain}
	var key store.Key
	if !isPlain {
		if key, err = p.keyForNewDatabase(&document); err != nil {
			return result{}, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return result{}, err
	}
	// If this fails, a new key file stays. It is used by the next attempt, and an encrypted database never loses its key.
	database, err := store.Create(ctx, path, key)
	if err != nil {
		return result{}, err
	}
	if err := database.Close(); err != nil {
		return result{}, err
	}
	return result{data: document, text: describeNewDatabase(document)}, nil
}

// keyForNewDatabase uses the key that later commands will find, and makes one only if there is none.
func (p *program) keyForNewDatabase(document *initDocument) (store.Key, error) {
	key, err := store.KeyFromEnvironment()
	if err != nil || !key.IsZero() {
		return key, err
	}
	path, err := p.keyFilePath()
	if err != nil {
		return store.Key{}, err
	}
	document.KeyFile = &path
	key, err = store.ReadKeyFile(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return key, err
	}
	document.KeyCreated = true
	key = store.GenerateKey()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return store.Key{}, err
	}
	return key, store.WriteKeyFile(path, key)
}

func describeNewDatabase(document initDocument) string {
	text := fmt.Sprintf("Created the database %s\n", document.Database)
	switch {
	case !document.Encrypted:
		return text + "It is not encrypted.\n"
	case document.KeyFile == nil:
		return text + fmt.Sprintf("It is encrypted with the key in %s.\nKeep a copy of this key. Without it, the notes are lost.\n", store.KeyVariable)
	case document.KeyCreated:
		text += fmt.Sprintf("It is encrypted with a new key in %s\n", *document.KeyFile)
	default:
		text += fmt.Sprintf("It is encrypted with the key that was already in %s\n", *document.KeyFile)
	}
	return text + "Keep a copy of the key file on another device. Without it, the notes and their backups are lost.\n"
}

type statusDocument struct {
	Database  string  `json:"database"`
	Encrypted bool    `json:"encrypted"`
	Notes     int     `json:"notes"`
	Trash     int     `json:"trash"`
	Inbox     int     `json:"inbox"`
	Agent     *string `json:"agent"` // Nil for the owner.
	Access    string  `json:"access"`
}

func (p *program) statusCommand() *cobra.Command {
	return p.notesCommand("status", "Show which database is used, by whom, and how much is in it",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			live, err := v.notes.List(ctx, v.viewer, notes.Filter{}, notes.Page{Limit: 1})
			if err != nil {
				return result{}, err
			}
			trash, err := v.notes.Trash(ctx, v.viewer, notes.Page{Limit: 1})
			if err != nil {
				return result{}, err
			}
			inbox, err := v.notes.List(ctx, v.viewer, inboxFilter, notes.Page{Limit: 1})
			if err != nil {
				return result{}, err
			}
			isEncrypted, err := store.IsEncrypted(v.path)
			if err != nil {
				return result{}, err
			}
			document := statusDocument{v.path, isEncrypted, live.Total, trash.Total, inbox.Total, nil, v.access}
			who := "the owner"
			if v.agent != "" {
				document.Agent = &v.agent
				who = fmt.Sprintf("the agent %q, with %s access", v.agent, v.access)
			}
			encryption := "not encrypted"
			if isEncrypted {
				encryption = "encrypted"
			}
			return result{data: document, text: fmt.Sprintf("Database  %s (%s)\nNotes     %d\nInbox     %d\nTrash     %d\nYou are   %s\n",
				v.path, encryption, live.Total, inbox.Total, trash.Total, who)}, nil
		})
}

// builtVersion is set by make go-build, because Go cannot find the version in a worktree of git.
var builtVersion string

func programVersion() string {
	if builtVersion != "" {
		return builtVersion
	}
	const unknownToGo = "(devel)"
	if build, ok := debug.ReadBuildInfo(); ok && build.Main.Version != "" && build.Main.Version != unknownToGo {
		return build.Main.Version
	}
	return "unknown"
}

func (p *program) versionCommand() *cobra.Command {
	return p.command("version", "Show the version of knoten", func(context.Context, caller, []string) (result, error) {
		document := struct {
			Version string `json:"version"`
			Go      string `json:"go"`
		}{programVersion(), strings.TrimPrefix(runtime.Version(), "go")}
		return result{data: document, text: fmt.Sprintf("knoten %s, built with Go %s\n", document.Version, document.Go)}, nil
	})
}
