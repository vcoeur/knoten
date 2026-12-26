package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/notes"
)

type attachmentDocument struct {
	Hash      string `json:"hash"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Link      string `json:"link"` // What to write in a note.
}

func describeAttachment(file notes.Attachment) attachmentDocument {
	return attachmentDocument{file.Hash, file.Name, file.MediaType, file.Size, attachmentLink(file)}
}

var escapeLinkText = strings.NewReplacer(`[`, `\[`, `]`, `\]`)

func attachmentLink(file notes.Attachment) string {
	link := fmt.Sprintf("[%s](attachment:%s)", escapeLinkText.Replace(file.Name), file.Hash)
	if strings.HasPrefix(file.MediaType, "image/") {
		return "!" + link
	}
	return link
}

func (p *program) uploadCommand() *cobra.Command {
	var name string
	command := p.notesCommand("upload FILE", "Store a file, and show the link to write in a note",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			file, err := v.upload(ctx, arguments[0], name)
			if err != nil {
				return result{}, err
			}
			return result{data: describeAttachment(file), text: fmt.Sprintf("Stored %q, %d bytes\n  hash  %s\n  link  %s\n",
				file.Name, file.Size, file.Hash, attachmentLink(file))}, nil
		})
	command.Flags().StringVar(&name, "name", "", "store it under this `NAME`")
	return command
}

func (v *vault) upload(ctx context.Context, path, name string) (notes.Attachment, error) {
	if !isRegularFile(path) { // Reading a pipe could wait forever.
		if _, err := os.Stat(path); err != nil {
			return notes.Attachment{}, &failure{kind: kindFile, cause: err}
		}
		return notes.Attachment{}, failed(kindFile, "%s is not a file", path)
	}
	content, err := os.Open(path)
	if err != nil {
		return notes.Attachment{}, &failure{kind: kindFile, cause: err}
	}
	defer content.Close()
	name = cmp.Or(name, filepath.Base(path))
	return v.notes.AddAttachment(ctx, v.viewer, name, mime.TypeByExtension(filepath.Ext(name)), content)
}

func (p *program) downloadCommand() *cobra.Command {
	var destination string
	command := p.notesCommand("download HASH", "Save an attachment as a new file", func(ctx context.Context, v *vault, arguments []string) (result, error) {
		hash := strings.TrimPrefix(arguments[0], "attachment:")
		file, err := v.notes.Attachment(ctx, v.viewer, hash)
		if err != nil {
			return result{}, err
		}
		if destination == "" {
			if destination = file.Name; !filepath.IsLocal(destination) { // Such as NUL on Windows.
				return result{}, usageError("%q cannot be the name of a file here: use --output", file.Name)
			}
		}
		path, err := filepath.Abs(destination)
		if err != nil {
			return result{}, err
		}
		err = writeWhole(path, false, 0o600, func(target io.Writer) error {
			_, err := v.notes.ReadAttachment(ctx, v.viewer, file.Hash, target)
			return err
		})
		if err != nil {
			return result{}, err
		}
		document := struct {
			attachmentDocument
			Path string `json:"path"`
		}{describeAttachment(file), path}
		return result{data: document, text: fmt.Sprintf("Saved %d bytes in %s\n", file.Size, path)}, nil
	})
	command.Flags().StringVarP(&destination, "output", "o", "", "save it at `PATH` instead of under its own name in this folder")
	return command
}

// writeWhole gives a file its name once it is complete, so that even a killed command leaves no part of it under that name.
func writeWhole(path string, replaces bool, mode os.FileMode, write func(io.Writer) error) error {
	exists := func() error {
		if _, err := os.Lstat(path); err == nil && !replaces {
			return fmt.Errorf("%s: %w", path, fs.ErrExist)
		}
		return nil
	}
	if err := exists(); err != nil {
		return err
	}
	draft, err := os.CreateTemp(filepath.Dir(path), ".knoten-partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(draft.Name())
	if err := errors.Join(write(draft), draft.Chmod(mode), draft.Sync(), draft.Close()); err != nil {
		return err
	}
	if !replaces {
		// A link, unlike a rename, fails if another program has just created the file.
		if err := os.Link(draft.Name(), path); err == nil {
			return nil
		}
		if err := exists(); err != nil {
			return err
		}
		// This disk has no links.
	}
	return os.Rename(draft.Name(), path)
}

// unusedAge spares the file of a note that is still being written.
const unusedAge = 24 * time.Hour

func (p *program) attachmentsCommand() *cobra.Command {
	var isConfirmed bool
	clean := forOwner(p.notesCommand("clean", "Remove the files uploaded more than a day ago that no note and no revision uses",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			if err := p.confirm(ctx, isConfirmed, "Remove every unused file for good?"); err != nil {
				return result{}, err
			}
			removed, err := v.notes.RemoveUnusedAttachments(ctx, v.viewer, p.now().Add(-unusedAge))
			if err != nil {
				return result{}, err
			}
			return result{data: map[string]int{"removed": removed}, text: fmt.Sprintf("%d unused files removed\n", removed)}, nil
		}))
	addConfirmation(&isConfirmed, clean)
	return p.groupCommand("attachments", "Look after the stored files", clean)
}
