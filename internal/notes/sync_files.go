package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"
)

// SharedFile describes an attachment for the other side of a sync, with both of its names. Its content is sent apart.
type SharedFile struct {
	Attachment
	// AgentName and AgentMediaType are what an agent gave with the same content, or both empty. Agents of the other side must see them
	// too, because the name that the owner gave can tell of a hidden note.
	AgentName, AgentMediaType string
}

// refreshAfter is how old the date of a stored file must be before MissingFiles makes it new. It is far below UsualUnusedAge.
const refreshAfter = time.Hour

var contentHashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func requireContentHash(contentHash string) error {
	if !contentHashPattern.MatchString(contentHash) {
		return fmt.Errorf("%w: %q is not the hash of a file", ErrBadAttachment, Shorten(contentHash))
	}
	return nil
}

// SharedFile describes an attachment for the other side. ReadAttachment gives its content. Only the owner may use it.
func (n *Notebook) SharedFile(ctx context.Context, viewer Viewer, contentHash string) (file SharedFile, err error) {
	if err := viewer.require(owner); err != nil {
		return SharedFile{}, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		if file.Attachment, err = s.loadAttachment(contentHash); err != nil {
			return err
		}
		return s.queryRow(`SELECT coalesce(agent_name, ''), coalesce(agent_media_type, '') FROM attachments WHERE hash = ?`, file.Hash).
			Scan(&file.AgentName, &file.AgentMediaType)
	})
	return file, err
}

// ReceiveFile stores a file from the other side, if the content matches the hash and the size. Otherwise nothing is kept. No agent sees
// the file until a note that agents can read refers to it. Only the owner may use it.
//
// A file that is stored already keeps its names. Its content is then read to the end but not looked at.
func (n *Notebook) ReceiveFile(ctx context.Context, viewer Viewer, file SharedFile, content io.Reader) (Attachment, error) {
	if err := viewer.require(owner); err != nil {
		return Attachment{}, err
	}
	if err := file.check(); err != nil {
		return Attachment{}, err
	}
	content = io.LimitReader(content, file.Size+1) // One byte too many shows that it is another file.
	var stored Attachment
	err := n.write(ctx, viewer, owner, func(s *session) (err error) {
		if stored, err = s.loadAttachment(file.Hash); err != nil {
			return err
		}
		// The date is new again, as after any upload, because the note can come later.
		return s.execute(`UPDATE attachments SET uploaded_at = ? WHERE hash = ?`, s.now, file.Hash)
	})
	if errors.Is(err, ErrNotFound) {
		return n.storeContent(ctx, viewer, file, content)
	}
	if err != nil {
		return Attachment{}, err
	}
	if _, err := io.Copy(io.Discard, wholeReader{content}); err != nil {
		return Attachment{}, fmt.Errorf("receive the attachment: %w", err)
	}
	return stored, nil
}

func (f SharedFile) check() error {
	if err := requireContentHash(f.Hash); err != nil {
		return err
	}
	if f.Size < 0 {
		return fmt.Errorf("%w: a file cannot have %d bytes", ErrBadAttachment, f.Size)
	}
	if err := checkFile(f.Name, f.MediaType); err != nil {
		return err
	}
	if f.AgentName == "" && f.AgentMediaType == "" {
		return nil
	}
	return checkFile(f.AgentName, f.AgentMediaType)
}

// MissingFiles returns those of the hashes whose content is not stored here, each once. Those that are stored are safe from
// RemoveUnusedAttachments for almost as long as after an upload, up to refreshAfter less: the device will not send them, and the note can
// come later. Only the owner may use it.
func (n *Notebook) MissingFiles(ctx context.Context, viewer Viewer, hashes []string) (missing []string, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	for _, contentHash := range hashes {
		if err := requireContentHash(contentHash); err != nil {
			return nil, err
		}
	}
	list, err := json.Marshal(append([]string{}, hashes...)) // Never null, which would count as a hash.
	if err != nil {
		return nil, err
	}
	err = n.write(ctx, viewer, owner, func(s *session) error {
		missing, err = queryAll(s, scanText, `SELECT wanted.value FROM json_each(?) wanted
			WHERE NOT EXISTS (SELECT 1 FROM attachments WHERE hash = wanted.value) GROUP BY wanted.value ORDER BY min(wanted.key)`, string(list))
		if err != nil {
			return err
		}
		return s.execute(`UPDATE attachments SET uploaded_at = ? WHERE hash IN (SELECT value FROM json_each(?)) AND uploaded_at < ?`,
			s.now, string(list), s.now-refreshAfter.Milliseconds())
	})
	return missing, err
}

// WantedFiles returns the hashes that notes refer to and whose content is not stored here, in their order, after the one given. A hash
// can stay here for ever, because a text can name a file that nobody has. Only the owner may use it.
func (n *Notebook) WantedFiles(ctx context.Context, viewer Viewer, after string, limit int) ([]string, error) {
	return n.listHashes(ctx, viewer, `SELECT DISTINCT hash FROM revision_attachments u
		WHERE hash > ? AND NOT EXISTS (SELECT 1 FROM attachments WHERE hash = u.hash) ORDER BY hash LIMIT ?`, after, limit)
}

// FilesToSend is a page of the stored files that the server may lack.
type FilesToSend struct {
	Hashes []string // In their order.
	// Newest is the number of the latest change on this device, and only on the first page. Later pages have 0, because a note that
	// changes between two pages can have a file from before the second one.
	Newest int64
}

// FilesToSend returns the files of the notes that changed on this device after the change with this number, and of those that wait to be
// sent. after is the last hash of the page before, or empty.
//
// With 0, these are the files of all notes. A device starts with that, and goes on from Newest once every file of a round is on the
// server. So a note that is confirmed before its files, as every one that hides something, keeps its place here, and a device that was
// stopped forgets nothing. It must go back to 0 after CompareAll and once a day, because the server can lose files, and because a file
// can be stored here after its note was sent. Only the owner may use it.
func (n *Notebook) FilesToSend(ctx context.Context, viewer Viewer, changedAfter int64, after string, limit int) (page FilesToSend, err error) {
	if err := viewer.require(owner); err != nil {
		return FilesToSend{}, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		if after == "" {
			newest, err := s.newestPosition()
			if err != nil {
				return err
			}
			page.Newest = newest.Number
		}
		// SQLite makes the inner list only if it is needed. For all notes it would take longer than everything else.
		page.Hashes, err = queryAll(s, scanText, `SELECT DISTINCT u.hash FROM revision_attachments u JOIN attachments a ON a.hash = u.hash
			WHERE u.hash > ?1 AND (?2 = 0 OR u.revision IN (
				SELECT r.sequence FROM note_sync y JOIN notes n ON n.number = y.note JOIN revisions r ON r.note_id = n.id
				WHERE y.change_number > ?2 OR y.confirmed_id IS NOT n.revision_id))
			ORDER BY u.hash LIMIT ?3`, after, changedAfter, min(max(limit, 1), MaxPageSize))
		return err
	})
	return page, err
}

func (n *Notebook) listHashes(ctx context.Context, viewer Viewer, query, after string, limit int) (hashes []string, err error) {
	if err := viewer.require(owner); err != nil {
		return nil, err
	}
	err = n.read(ctx, viewer, func(s *session) error {
		hashes, err = queryAll(s, scanText, query, after, min(max(limit, 1), MaxPageSize))
		return err
	})
	return hashes, err
}
