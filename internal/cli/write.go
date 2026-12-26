package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vcoeur/knoten/internal/notes"
)

// propertyFlags change the properties of a note.
type propertyFlags struct {
	file        optional
	texts, json []string
	removed     []string
}

func (f *propertyFlags) addTo(flags *pflag.FlagSet) {
	flags.Var(&f.file, "properties-file", "replace all properties by the JSON object in the file at `PATH`, or on standard input for -")
	flags.StringArrayVar(&f.texts, "set-property", nil, "set one property to a text: `KEY=TEXT`. Can be repeated")
	flags.StringArrayVar(&f.json, "set-property-json", nil, "set one property to a JSON value: `KEY=JSON`. Can be repeated")
}

// change returns nil if no flag was given.
func (f *propertyFlags) change(ctx context.Context, p *program, current notes.Properties) (*notes.Properties, error) {
	if !f.file.isSet && len(f.texts)+len(f.json)+len(f.removed) == 0 {
		return nil, nil
	}
	if f.file.isSet {
		text, err := p.readInput(ctx, f.file.value, notes.MaxDetailsSize)
		if err != nil {
			return nil, err
		}
		if len(text) > notes.MaxDetailsSize {
			return nil, fmt.Errorf("%w: properties can have at most %d bytes", notes.ErrTooLong, notes.MaxDetailsSize)
		}
		if current, err = notes.ParseProperties(text); err != nil {
			return nil, err
		}
	}
	values := map[string]json.RawMessage{}
	for _, given := range f.texts {
		key, text, err := splitProperty("--set-property", given)
		if err != nil {
			return nil, err
		}
		if values[key], err = json.Marshal(text); err != nil {
			return nil, err
		}
	}
	for _, given := range f.json {
		key, text, err := splitProperty("--set-property-json", given)
		if err != nil {
			return nil, err
		}
		values[key] = json.RawMessage(text)
	}
	changed, err := mergeProperties(current, values, f.removed)
	return &changed, err
}

func splitProperty(flag, given string) (key, value string, err error) {
	key, value, hasValue := strings.Cut(given, "=")
	if !hasValue || key == "" {
		return "", "", usageError("%s needs KEY=VALUE, not %q", flag, given)
	}
	if !utf8.ValidString(given) { // The JSON encoder would replace what is wrong without a word.
		return "", "", fmt.Errorf("%s %q: %w", flag, given, notes.ErrBadText)
	}
	return key, value, nil
}

// mergeProperties leaves the other properties as they are written.
func mergeProperties(current notes.Properties, values map[string]json.RawMessage, removed []string) (notes.Properties, error) {
	object := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(current.String()), &object); err != nil {
		return notes.Properties{}, err
	}
	for _, key := range removed {
		delete(object, key)
	}
	for key, value := range values {
		if !json.Valid(value) {
			return notes.Properties{}, fmt.Errorf("%w: the value of %q is not JSON", notes.ErrBadProperties, key)
		}
		object[key] = value
	}
	text, err := json.Marshal(object)
	if err != nil {
		return notes.Properties{}, err
	}
	return notes.ParseProperties(text)
}

func (p *program) createCommand() *cobra.Command {
	var body bodyFlags
	var properties propertyFlags
	var content notes.Content
	var isHidden bool
	var batch optional
	command := p.command("create [TITLE]", "Create a note, or many with --batch", func(ctx context.Context, caller caller, arguments []string) (result, error) {
		if batch.isSet {
			if err := requireOnlyBatch(arguments, body, properties, isHidden, content.Kind != "", content.Aliases != nil); err != nil {
				return result{}, err
			}
			return p.createBatch(ctx, caller, batch.value)
		}
		if len(arguments) == 0 {
			return result{}, usageError("`knoten create` needs TITLE, or --batch")
		}
		if body.file.value == standardInput && properties.file.value == standardInput {
			return result{}, usageError("only one of --body-file and --properties-file can be -")
		}
		content.Title = arguments[0]
		text, err := body.read(ctx, p)
		if err != nil {
			return result{}, err
		}
		if text != nil {
			content.Body = *text
		}
		given, err := properties.change(ctx, p, notes.Properties{})
		if err != nil {
			return result{}, err
		}
		if given != nil {
			content.Properties = *given
		}
		return p.withVault(ctx, caller, func(v *vault) (result, error) {
			note, err := v.notes.Create(ctx, v.viewer, content, isHidden)
			if err != nil {
				return result{}, err
			}
			return saved("Created", note, ""), nil
		})
	})
	flags := command.Flags()
	body.addTo(flags)
	flags.StringVar(&content.Kind, "kind", "", "the `KIND`, such as note, source, person, topic or journal")
	flags.StringArrayVar(&content.Aliases, "alias", nil, "another `TITLE` that links can use. Can be repeated")
	properties.addTo(flags)
	flags.BoolVar(&isHidden, "hidden", false, "hide the note from agents")
	flags.Var(&batch, "batch", "create the notes in the JSON list at `PATH`, or on standard input for -")
	return command
}

func requireOnlyBatch(arguments []string, body bodyFlags, properties propertyFlags, others ...bool) error {
	isMixed := len(arguments) > 0 || body.text.isSet || body.file.isSet || properties.file.isSet ||
		len(properties.texts)+len(properties.json)+len(properties.removed) > 0
	for _, isGiven := range others {
		isMixed = isMixed || isGiven
	}
	if isMixed {
		return usageError("--batch cannot be used with a title or with flags for one note")
	}
	return nil
}

func (p *program) editCommand() *cobra.Command {
	var body bodyFlags
	var properties propertyFlags
	var title, kind, batch optional
	var aliases []string
	var hasNoAliases bool
	var from string
	command := p.command("edit [NOTE]", "Change a note, in $EDITOR or with --from and flags, or many with --batch",
		func(ctx context.Context, caller caller, arguments []string) (result, error) {
			isChanged := title.isSet || kind.isSet || aliases != nil || hasNoAliases || body.text.isSet || body.file.isSet ||
				properties.file.isSet || len(properties.texts)+len(properties.json)+len(properties.removed) > 0
			if batch.isSet {
				if err := requireOnlyBatch(arguments, body, properties, isChanged, from != ""); err != nil {
					return result{}, err
				}
				return p.editBatch(ctx, caller, batch.value)
			}
			switch {
			case len(arguments) == 0:
				return result{}, usageError("`knoten edit` needs NOTE, or --batch")
			case from == "" && (isChanged || p.json):
				return result{}, usageError("--from is needed: the revision that `knoten read` showed. Otherwise the change of someone else could be lost")
			case from != "" && !isChanged:
				return result{}, usageError("nothing to change was given")
			case aliases != nil && hasNoAliases:
				return result{}, usageError("--alias and --no-aliases cannot be used together")
			case body.file.value == standardInput && properties.file.value == standardInput:
				return result{}, usageError("only one of --body-file and --properties-file can be -")
			}
			if !isChanged {
				return p.withVault(ctx, caller, func(v *vault) (result, error) { return v.editByHand(ctx, arguments[0]) })
			}
			change := notes.Change{Title: title.pointer(), Kind: kind.pointer()}
			if aliases != nil || hasNoAliases {
				change.Aliases = &aliases
			}
			var err error
			if change.Body, err = body.read(ctx, p); err != nil {
				return result{}, err
			}
			return p.withVault(ctx, caller, func(v *vault) (result, error) {
				note, err := v.find(ctx, arguments[0])
				if err != nil {
					return result{}, err
				}
				// If the note has changed since --from, these are the wrong properties to start from, but then nothing is saved.
				if change.Properties, err = properties.change(ctx, p, note.Properties); err != nil {
					return result{}, err
				}
				note, err = v.notes.Edit(ctx, v.viewer, note.ID, from, change)
				if err != nil {
					return result{}, err
				}
				return saved("Saved", note, from), nil
			})
		})
	flags := command.Flags()
	flags.StringVar(&from, "from", "", "the `REVISION` that the change starts from, as shown by read")
	body.addTo(flags)
	flags.Var(&title, "title", "the new `TITLE`. The old one becomes an alias")
	flags.Var(&kind, "kind", "the new `KIND`")
	flags.StringArrayVar(&aliases, "alias", nil, "replace all aliases by this `TITLE`. Can be repeated")
	flags.BoolVar(&hasNoAliases, "no-aliases", false, "remove all aliases")
	properties.addTo(flags)
	flags.StringArrayVar(&properties.removed, "unset-property", nil, "remove the property `KEY`. Can be repeated")
	flags.Var(&batch, "batch", "make the changes in the JSON list at `PATH`, or on standard input for -")
	return command
}

func (v *vault) editByHand(ctx context.Context, name string) (result, error) {
	note, err := v.find(ctx, name)
	if err != nil {
		return result{}, err
	}
	if note.InTrash() {
		return result{}, fmt.Errorf("note %s: %w", note.ID, notes.ErrInTrash)
	}
	edited, path, err := v.program.editInEditor(ctx, note.Body)
	if err != nil {
		return result{}, err
	}
	if edited == note.Body { // The file stays: the editor may still be open, and will save to it later.
		unchanged := saved("Saved", note, note.RevisionID)
		unchanged.text += fmt.Sprintf(`The text stays in %s
%s
If your editor is still open, tell it to wait, for example with EDITOR="code --wait". To save what you write there now:
  knoten edit %s --from %s --body-file "%s"
`, path, notEncryptedCopy, note.ID, note.RevisionID, path)
		return unchanged, nil
	}
	changed, err := v.notes.Edit(ctx, v.viewer, note.ID, note.RevisionID, notes.Change{Body: &edited})
	if err != nil {
		return result{}, err
	}
	os.RemoveAll(filepath.Dir(path))
	return saved("Saved", changed, note.RevisionID), nil
}

func (p *program) appendCommand() *cobra.Command {
	var body bodyFlags
	command := p.command("append NOTE", "Add text at the end of a note, on a new line", func(ctx context.Context, caller caller, arguments []string) (result, error) {
		text, err := body.require(ctx, p)
		if err != nil {
			return result{}, err
		}
		return p.withVault(ctx, caller, func(v *vault) (result, error) {
			note, err := v.find(ctx, arguments[0])
			if err != nil {
				return result{}, err
			}
			changed, err := v.notes.Append(ctx, v.viewer, note.ID, text)
			if err != nil {
				return result{}, err
			}
			return saved("Added to", changed, note.RevisionID), nil
		})
	})
	body.addTo(command.Flags())
	return command
}

// changeCommand returns a command that changes a note as it is now, or as it was at --from.
func (p *program) changeCommand(use, short, done string, find func(*vault, context.Context, string) (notes.Note, error),
	change func(ctx context.Context, v *vault, note notes.Note, from string, arguments []string) (notes.Note, error)) *cobra.Command {
	var from string
	command := p.notesCommand(use, short, func(ctx context.Context, v *vault, arguments []string) (result, error) {
		note, err := find(v, ctx, arguments[0])
		if err != nil {
			return result{}, err
		}
		changed, err := change(ctx, v, note, cmp.Or(from, note.RevisionID), arguments)
		if err != nil {
			return result{}, err
		}
		return saved(done, changed, note.RevisionID), nil
	})
	command.Flags().StringVar(&from, "from", "", "refuse if the note has another `REVISION` by now")
	return command
}

func (p *program) renameCommand() *cobra.Command {
	return p.changeCommand("rename NOTE TITLE", "Give a note another title. The old one becomes an alias, so links keep working", "Renamed to",
		(*vault).find, func(ctx context.Context, v *vault, note notes.Note, from string, arguments []string) (notes.Note, error) {
			return v.notes.Edit(ctx, v.viewer, note.ID, from, notes.Change{Title: &arguments[1]})
		})
}

func (p *program) deleteCommand() *cobra.Command {
	return p.changeCommand("delete NOTE", "Move a note to the trash", "Moved to the trash:",
		(*vault).find, func(ctx context.Context, v *vault, note notes.Note, from string, _ []string) (notes.Note, error) {
			return v.notes.Delete(ctx, v.viewer, note.ID, from)
		})
}

func (p *program) restoreCommand() *cobra.Command {
	var title string
	command := p.changeCommand("restore NOTE", "Take a note out of the trash", "Restored",
		(*vault).findInTrash, func(ctx context.Context, v *vault, note notes.Note, from string, _ []string) (notes.Note, error) {
			return v.notes.Restore(ctx, v.viewer, note.ID, from, title)
		})
	command.Flags().StringVar(&title, "title", "", "restore it under this `TITLE`, if another note has taken its own")
	return command
}

func (p *program) hideCommand(isHidden bool) *cobra.Command {
	use, short, done := "unhide NOTE", "Let agents see a hidden note again", "Agents can see"
	if isHidden {
		use, short, done = "hide NOTE", "Hide a note from agents", "Hidden from agents:"
	}
	return forOwner(p.changeCommand(use, short, done,
		(*vault).find, func(ctx context.Context, v *vault, note notes.Note, from string, _ []string) (notes.Note, error) {
			return v.notes.Edit(ctx, v.viewer, note.ID, from, notes.Change{Hidden: &isHidden})
		}))
}

func (p *program) trashCommand() *cobra.Command {
	var pages pageFlags
	command := p.notesCommand("trash", "List the notes in the trash, the last deleted first", func(ctx context.Context, v *vault, _ []string) (result, error) {
		return v.listPage(pages, func(page notes.Page) (notes.NoteList, error) { return v.notes.Trash(ctx, v.viewer, page) })
	})
	pages.addTo(command.Flags())
	return command
}

func (p *program) purgeCommand() *cobra.Command {
	var isConfirmed bool
	command := forOwner(p.notesCommand("purge NOTE", "Remove a note in the trash for good, with its history", func(ctx context.Context, v *vault, arguments []string) (result, error) {
		note, err := v.findInTrash(ctx, arguments[0])
		if err != nil {
			return result{}, err
		}
		if !note.InTrash() {
			return result{}, fmt.Errorf("note %s: %w", note.ID, notes.ErrNotInTrash)
		}
		if err := p.confirm(ctx, isConfirmed, fmt.Sprintf("Remove %q and its whole history for good?", note.Title)); err != nil {
			return result{}, err
		}
		if err := v.notes.Purge(ctx, v.viewer, note.ID, note.RevisionID); err != nil {
			return result{}, err
		}
		return result{data: map[string]string{"purged_id": note.ID}, text: fmt.Sprintf("Removed %q for good\n", note.Title)}, nil
	}))
	addConfirmation(&isConfirmed, command)
	return command
}

func addConfirmation(isConfirmed *bool, command *cobra.Command) {
	command.Flags().BoolVar(isConfirmed, "yes", false, "do not ask for confirmation")
}
