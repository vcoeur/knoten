package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

func (p *program) backupCommand() *cobra.Command {
	command := forOwner(p.notesCommand("backup PATH", "Write a complete copy of the database, with the same key, as a new file",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			path, err := filepath.Abs(arguments[0])
			if err != nil {
				return result{}, err
			}
			if err := v.store.Backup(ctx, path); err != nil {
				return result{}, err
			}
			size, err := fileSize(path)
			if err != nil {
				return result{}, err
			}
			document := struct {
				Backup string `json:"backup"`
				Size   int64  `json:"size"`
			}{path, size}
			return result{data: document, text: fmt.Sprintf("Copied and checked: %s, %d bytes\nIt needs the same key as the database.\n", path, size)}, nil
		}))
	command.AddCommand(p.backupRestoreCommand())
	return command
}

func fileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (p *program) backupRestoreCommand() *cobra.Command {
	var isConfirmed bool
	command := forOwner(p.command("restore PATH", "Replace the database by a backup, and keep the replaced one beside it",
		func(ctx context.Context, _ caller, arguments []string) (result, error) {
			backup, err := filepath.Abs(arguments[0])
			if err != nil {
				return result{}, err
			}
			database, err := p.databasePath()
			if err != nil {
				return result{}, err
			}
			if _, err := store.IsEncrypted(backup); errors.Is(err, store.ErrMissing) {
				return result{}, failed(kindFile, "there is no backup at %s", backup)
			} else if err != nil {
				return result{}, fmt.Errorf("%s: %w", backup, err)
			}
			key, err := p.keyOf(backup)
			if err != nil {
				return result{}, err
			}
			if err := p.confirm(ctx, isConfirmed, fmt.Sprintf("Replace %s by %s?", database, backup)); err != nil {
				return result{}, err
			}
			if err := os.MkdirAll(filepath.Dir(database), 0o700); err != nil {
				return result{}, err
			}
			replaced, err := store.Restore(ctx, backup, database, key)
			if err != nil {
				return result{}, err
			}
			isOtherKey := false
			var doubt error
			if replaced != "" {
				isOtherKey, doubt = hasOtherKey(replaced, key)
			}
			keyChanged := &isOtherKey
			if doubt != nil {
				keyChanged = nil
			}
			document := struct {
				Database   string  `json:"database"`
				Replaced   *string `json:"replaced"` // Nil if there was no database.
				Encrypted  bool    `json:"encrypted"`
				KeyChanged *bool   `json:"key_changed"` // The replaced database had another key, or only one of them has one. Nil if unknown.
			}{database, nilIfEmpty(replaced), !key.IsZero(), keyChanged}
			text := fmt.Sprintf("Restored %s\n", database)
			if !document.Encrypted {
				text += "It is not encrypted.\n"
			} else if isOtherKey {
				text += fmt.Sprintf("It has a key, and the replaced database had none. Give this key from now on, with --key-file or %s.\n", keyFileVariable)
			} else if doubt != nil {
				text += fmt.Sprintf("The replaced database does not open with the key of the backup: it had another key, or it is damaged. If the key was another one, give that of the backup from now on, with --key-file or %s.\n", keyFileVariable)
			}
			if replaced != "" {
				text += fmt.Sprintf("The replaced database is %s\nTo undo this, restore that one. Delete it when you no longer need it.\n", replaced)
			}
			return result{data: document, text: text}, nil
		}))
	addConfirmation(&isConfirmed, command)
	return command
}

// hasOtherKey tells whether a replaced database had another key, or an error if nobody can know: an encrypted database with a damaged
// start looks like one with another key.
func hasOtherKey(database string, key store.Key) (bool, error) {
	err := store.CheckKey(database, key)
	if errors.Is(err, store.ErrWrongKey) || errors.Is(err, store.ErrKeyNeeded) {
		return false, err
	}
	return errors.Is(err, store.ErrNotEncrypted), nil // Any other problem says nothing about the key.
}

type problemDocument struct {
	NoteID     *string `json:"note_id"` // Nil if it belongs to no note.
	Detail     string  `json:"detail"`
	Repairable bool    `json:"repairable"`
}

func (p *program) checkCommand() *cobra.Command {
	return forOwner(p.notesCommand("check", "Read everything and report damage", func(ctx context.Context, v *vault, _ []string) (result, error) {
		problems, err := v.notes.Check(ctx, v.viewer)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		found := listOf(problems, func(problem notes.Problem) problemDocument {
			remedy := "only a backup can bring it back"
			if problem.Repairable {
				remedy = "`knoten repair` corrects it"
			}
			fmt.Fprintf(&text, "%s  %s (%s)\n", problem.NoteID, problem.Detail, remedy)
			return problemDocument{nilIfEmpty(problem.NoteID), problem.Detail, problem.Repairable}
		})
		document := struct {
			OK bool `json:"ok"`
			list[problemDocument]
		}{len(problems) == 0, found}
		if document.OK {
			return result{data: document, text: "No problem was found\n"}, nil
		}
		return result{data: document, text: text.String(), code: exitSystemError}, nil
	}))
}

func (p *program) repairCommand() *cobra.Command {
	return forOwner(p.notesCommand("repair", "Build search, links and tags again from the notes", func(ctx context.Context, v *vault, _ []string) (result, error) {
		if err := v.notes.Repair(ctx, v.viewer); err != nil {
			return result{}, err
		}
		return result{data: map[string]bool{"ok": true}, text: "Search, links and tags are built again. `knoten check` tells whether anything is left\n"}, nil
	}))
}

func (p *program) compactCommand() *cobra.Command {
	return forOwner(p.notesCommand("compact", "Give the space of removed content back to the disk", func(ctx context.Context, v *vault, _ []string) (result, error) {
		before, err := fileSize(v.path)
		if err != nil {
			return result{}, err
		}
		if err := v.store.ReleaseFreeSpace(ctx); err != nil {
			return result{}, err
		}
		after, err := fileSize(v.path)
		if err != nil {
			return result{}, err
		}
		document := struct {
			Before int64 `json:"size_before"`
			After  int64 `json:"size_after"`
		}{before, after}
		return result{data: document, text: fmt.Sprintf("The database had %d bytes and has %d now\n", before, after)}, nil
	}))
}
