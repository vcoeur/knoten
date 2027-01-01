package vault

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

// identify gives each note its final id, dates, kind, title and aliases.
func (i *importer) identify() error {
	i.files = slices.DeleteFunc(i.files, func(file *sourceFile) bool { return file.plan == planNothing })
	// If two notes want one title or id, the live one gets it, and then the one that is less deep in the folder.
	slices.SortStableFunc(i.files, func(a, b *sourceFile) int {
		if a.note.inTrash != b.note.inTrash {
			if b.note.inTrash {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(strings.Count(a.path, "/"), strings.Count(b.path, "/")), strings.Compare(a.path, b.path))
	})
	for _, file := range i.files {
		file.note.Content.Kind = cmp.Or(file.note.Content.Kind, notes.KindInbox)
		i.chooseDates(file)
		i.chooseID(file)
		i.ids[file.note.ID] = true
	}
	for _, file := range i.files {
		if err := i.chooseTitle(file); err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
		if err := i.cleanAliases(file); err != nil {
			return fmt.Errorf("%s: %w", file.path, err)
		}
		if !file.note.inTrash {
			for _, alias := range file.note.Content.Aliases {
				i.aliases[foldTitle(alias)] = file
			}
		}
	}
	return nil
}

// fit puts the notes that break a rule of the schema in the inbox, where the owner can sort them.
func (i *importer) fit() error {
	planned := []notes.Imported{}
	for _, file := range i.files {
		note := file.note.Imported
		note.ID = file.storedID()
		planned = append(planned, note)
	}
	misfits, err := i.notebook.MisfitImports(i.ctx, notes.Owner(), planned)
	if err != nil {
		return err
	}
	for _, file := range i.files {
		if problems := misfits[file.storedID()]; problems != nil {
			reasons := []string{}
			for _, problem := range problems[:min(len(problems), 5)] { // Enough to know what to correct first.
				reasons = append(reasons, problem.String())
			}
			i.change(file, FindingInbox, fmt.Sprintf("its kind %q became %q: %s", notes.Shorten(file.note.Content.Kind), notes.KindInbox, strings.Join(reasons, "; ")))
			if file.note, err = file.note.inInbox(); err != nil {
				return fmt.Errorf("%s: %w", file.path, err)
			}
		}
		i.report.Kinds[file.note.Content.Kind]++
	}
	return nil
}

// inInbox returns the note as an import leaves it if it does not fit the schema.
func (f noteFile) inInbox() (noteFile, error) {
	properties, err := f.Content.Properties.WithOldKind(f.Content.Kind)
	f.Content.Kind, f.Content.Properties = notes.KindInbox, properties
	return f, err
}

// clockDifference is how far the clock of another computer can be ahead. internal/notes accepts 5 minutes.
const clockDifference = 4 * time.Minute

func (i *importer) chooseDates(file *sourceFile) {
	note := &file.note
	note.hasDates = !note.Created.IsZero() && !note.Updated.IsZero()
	if note.Updated.IsZero() {
		note.Updated = file.modified
	}
	if note.Created.IsZero() {
		note.Created = note.Updated
	}
	now := time.Now()
	if note.Updated.After(now.Add(clockDifference)) {
		i.change(file, FindingDate, "the last change is in the future: "+note.Updated.Format(time.RFC3339)+" became now")
		note.Updated, note.hasDates = now, false
	}
	if note.Updated.Before(note.Created) {
		i.change(file, FindingDate, "it was changed before it was created: "+note.Created.Format(time.RFC3339)+" became "+note.Updated.Format(time.RFC3339))
		note.Created = note.Updated
	}
	if note.inTrash { // No file tells when its note was deleted.
		note.Deleted = now
		if now.Before(note.Updated) {
			note.Deleted = note.Updated
		}
	}
}

func (i *importer) chooseID(file *sourceFile) {
	if file.hasOwnID {
		if uuid.MatchString(file.note.ID) && !i.ids[file.note.ID] {
			return
		}
		i.change(file, FindingID, fmt.Sprintf("its id %q is not a UUID in lowercase, or another file has it, so it gets a new one", file.note.ID))
		file.hasOwnID = false
	}
	file.note.ID = derivedID(i.place, file.path)
}

// derivedID always gives the same id to the same file, so that a second import finds the note again.
func derivedID(seed, name string) string {
	id := sha256.Sum256([]byte("knoten import\x00" + seed + "\x00" + name))
	id[6] = 0x80 | id[6]&0x0f // Version 8 is for ids made in a way of one's own.
	id[8] = 0x80 | id[8]&0x3f
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

// chooseTitle gives a note its title, and the title that it had in the folder as an alias if the two differ.
func (i *importer) chooseTitle(file *sourceFile) error {
	content := &file.note.Content
	wanted := content.Title
	if !file.isExact {
		wanted = file.name
	}
	reasons := []string{}
	content.Title = strings.TrimSpace(wanted)
	if content.Title != wanted {
		reasons = append(reasons, "spaces around a title are removed")
	}
	if err := i.checkTitle(content.Title); isRefusal(err) {
		reasons = append(reasons, err.Error())
		content.Title = repairTitle(content.Title)
	} else if err != nil {
		return err
	}
	accepted := content.Title
	if !file.note.inTrash { // The trash can hold several notes with one title.
		if err := i.chooseFreeTitle(file); err != nil {
			return err
		}
	}
	if content.Title == wanted {
		return nil
	}
	if content.Title != accepted {
		reasons = append(reasons, "another note has it")
	}
	i.change(file, FindingTitle, fmt.Sprintf("%q became %q: %s", wanted, content.Title, strings.Join(reasons, ", and ")))
	if foldTitle(wanted) != foldTitle(content.Title) && i.checkTitle(wanted) == nil {
		content.Aliases = append(content.Aliases, strings.TrimSpace(wanted))
	}
	return nil
}

// chooseFreeTitle adds the folder or the id to a title that another live note has. If the notebook has the same note under
// another id, it finds that one instead.
func (i *importer) chooseFreeTitle(file *sourceFile) error {
	content := &file.note.Content
	title := content.Title
	place := cut(repairTitle(cmp.Or(strings.Trim(path.Dir(file.path), "."), file.note.ID[:8])), 100)
	candidates := []string{title, withSuffix(title, place), withSuffix(title, file.note.ID)}
	stored, err := i.stored(file.storedID())
	if err != nil {
		return err
	}
	if stored != nil {
		// It keeps the title that an earlier import gave it, even if the reason for that is gone.
		if slices.Contains(candidates, stored.Title) {
			content.Title = stored.Title
		}
		if !stored.InTrash() {
			i.titles[foldTitle(stored.Title)] = file
		}
		return nil
	}
	for _, content.Title = range candidates {
		if i.titles[foldTitle(content.Title)] != nil {
			continue
		}
		holder, err := i.holderOf(content.Title)
		if err != nil {
			return err
		}
		if holder == nil {
			break
		}
		isSame, err := i.isSameNote(file, *holder)
		if err != nil {
			return err
		}
		if isSame {
			file.presentID, i.ids[holder.ID] = holder.ID, true
			break
		}
	}
	i.titles[foldTitle(content.Title)] = file
	return nil
}

// stored returns a note of the notebook, or nil.
func (i *importer) stored(id string) (*notes.Note, error) {
	note, err := i.notebook.Get(i.ctx, notes.Owner(), id)
	if errors.Is(err, notes.ErrNotFound) {
		return nil, nil
	}
	return &note, err
}

// holderOf returns the live note of the notebook that has a title, or nil.
func (i *importer) holderOf(title string) (*notes.Summary, error) {
	found, err := i.notebook.Resolve(i.ctx, notes.Owner(), title)
	if errors.Is(err, notes.ErrNotFound) || err == nil && foldTitle(found.Title) != foldTitle(title) { // It has it as an alias only.
		return nil, nil
	}
	return &found, err
}

// isSameNote tells whether a note with the title of a file is the one in the file, imported from another place. Then nothing is
// added, and whatever else differs is reported.
func (i *importer) isSameNote(file *sourceFile, holder notes.Summary) (bool, error) {
	if file.hasOwnID || i.ids[holder.ID] {
		return false, nil
	}
	stored, err := i.stored(holder.ID)
	if err != nil || stored == nil {
		return false, err
	}
	wanted, err := i.load(file)
	return stored.Body == wanted.Content.Body, err
}

// checkTitle tells whether internal/notes accepts a title.
func (i *importer) checkTitle(title string) error {
	_, err := i.notebook.Resolve(i.ctx, notes.Owner(), title)
	if errors.Is(err, notes.ErrNotFound) {
		return nil
	}
	return err
}

// cleanAliases leaves the aliases as internal/notes will store them.
func (i *importer) cleanAliases(file *sourceFile) error {
	seen := map[string]bool{foldTitle(file.note.Content.Title): true}
	kept := []string{}
	for _, alias := range file.note.Content.Aliases {
		alias = strings.TrimSpace(alias)
		if err := i.checkTitle(alias); isRefusal(err) {
			i.change(file, FindingAlias, fmt.Sprintf("the alias %q cannot be used: %v", alias, err))
			continue
		} else if err != nil {
			return err
		}
		if key := foldTitle(alias); !seen[key] {
			seen[key] = true
			kept = append(kept, alias)
		}
	}
	file.note.Content.Aliases = kept
	return nil
}
