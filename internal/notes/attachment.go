package notes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vcoeur/knoten/internal/store"
)

// ErrBadAttachment means that the name or the type of an attachment cannot be used.
var ErrBadAttachment = errors.New("not a valid attachment")

// ErrIncomplete means that the content of an attachment stopped before its end, so nothing was stored.
var ErrIncomplete = errors.New("the attachment is not complete")

// ErrContentMissing means that a note refers to an attachment whose content is not here: another device has not sent it yet, or
// nobody ever stored it. It is also an ErrNotFound. Nothing is damaged.
var ErrContentMissing = fmt.Errorf("%w: a note refers to this attachment, but its content is not here. It can still come from another device", ErrNotFound)

// UsualUnusedAge is a good age for RemoveUnusedAttachments: it spares the file of a note that is still being written.
const UsualUnusedAge = 24 * time.Hour

// pieceSize is how much of an attachment is in memory at a time.
const pieceSize = 256 << 10

// Attachment describes a file kept with the notes. A note refers to it by writing attachment:<hash> anywhere in its
// body or its properties, usually as [text](attachment:<hash>) or ![text](attachment:<hash>).
type Attachment struct {
	// Hash is the SHA-256 of the content, in hexadecimal. It is the identity of the attachment.
	Hash string
	// Name is a file name to offer when the attachment is saved elsewhere.
	Name      string
	MediaType string
	// Size is in bytes.
	Size int64
}

// AddAttachment stores everything that content gives. The same content is stored once: adding it again keeps the name of the
// attachment that is already there, and repairs it if it was damaged. An empty media type means that it is unknown. A name or
// a media type of more than MaxNameSize bytes is refused.
//
// Other programs can work meanwhile, because the content is saved in several transactions. The attachment
// exists only after the last one.
func (n *Notebook) AddAttachment(ctx context.Context, viewer Viewer, name, mediaType string, content io.Reader) (Attachment, error) {
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	if err := viewer.require(agentAppending); err != nil {
		return Attachment{}, err
	}
	if err := checkFile(name, mediaType); err != nil {
		return Attachment{}, err
	}
	return n.storeContent(ctx, viewer, SharedFile{Attachment: Attachment{Name: name, MediaType: mediaType}}, content)
}

// storeContent stores a file whose names are checked. If the file has a hash, the content must match it and the size.
func (n *Notebook) storeContent(ctx context.Context, viewer Viewer, file SharedFile, content io.Reader) (stored Attachment, err error) {
	var number int64
	err = n.write(ctx, viewer, agentAppending, func(s *session) error {
		return s.queryRow(`INSERT INTO attachments (size, uploaded_at, name, media_type, agent_name, agent_media_type)
			VALUES (0, ?, ?, ?, nullif(?, ''), nullif(?, '')) RETURNING number`,
			s.now, file.Name, file.MediaType, file.AgentName, file.AgentMediaType).Scan(&number)
	})
	if err != nil {
		return Attachment{}, err
	}
	defer func() {
		if err != nil { // RemoveUnusedAttachments does this for an upload that was killed.
			removeErr := n.write(context.WithoutCancel(ctx), viewer, agentAppending, func(s *session) error {
				return s.execute(`DELETE FROM attachments WHERE number = ? AND hash IS NULL`, number)
			})
			err = errors.Join(err, removeErr)
		}
	}()
	contentHash, size, err := n.savePieces(ctx, viewer, number, content)
	if err != nil {
		return Attachment{}, fmt.Errorf("save the attachment: %w", err)
	}
	if file.Hash != "" && (contentHash != file.Hash || size != file.Size) {
		return Attachment{}, fmt.Errorf("%w: the content does not match its hash or its size", ErrBadAttachment)
	}
	err = n.write(ctx, viewer, agentAppending, func(s *session) error {
		stored, err = s.finishAttachment(number, contentHash, size)
		return err
	})
	return stored, err
}

func checkFile(name, mediaType string) error {
	if longest := max(len(name), len(mediaType)); longest > MaxNameSize {
		return fmt.Errorf("%w: the name or the media type of the attachment has %d bytes, and the most is %d", ErrTooLong, longest, MaxNameSize)
	}
	isForbidden := func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune(`/\`, r) }
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || strings.ContainsFunc(name, isForbidden) {
		return fmt.Errorf("%w: %q is not a file name", ErrBadAttachment, Shorten(name))
	}
	if _, _, err := mime.ParseMediaType(mediaType); err != nil {
		return fmt.Errorf("%w: %q is not a media type", ErrBadAttachment, Shorten(mediaType))
	}
	return nil
}

func (n *Notebook) savePieces(ctx context.Context, viewer Viewer, number int64, content io.Reader) (contentHash string, size int64, err error) {
	hash := sha256.New()
	piece := make([]byte, pieceSize)
	whole := wholeReader{content}
	for position := 0; ; position++ {
		length, readErr := io.ReadFull(whole, piece)
		isLast := readErr == io.EOF || readErr == io.ErrUnexpectedEOF
		if readErr != nil && !isLast {
			return "", 0, readErr
		}
		if length > 0 {
			hash.Write(piece[:length])
			size += int64(length)
			err := n.write(ctx, viewer, agentAppending, func(s *session) error {
				return s.execute(`INSERT INTO attachment_pieces VALUES (?, ?, ?)`, number, position, piece[:length])
			})
			if err != nil {
				return "", 0, err
			}
		}
		if isLast {
			return hex.EncodeToString(hash.Sum(nil)), size, nil
		}
	}
}

// wholeReader keeps an upload that was cut from looking complete: a network connection reports that with the error that
// io.ReadFull also uses for a last piece that is short.
type wholeReader struct{ source io.Reader }

func (r wholeReader) Read(buffer []byte) (int, error) {
	length, err := r.source.Read(buffer)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = fmt.Errorf("%w: it ended too early", ErrIncomplete)
	}
	return length, err
}

// finishAttachment gives the uploaded row its hash. If the content is already stored, the new pieces replace the old ones,
// which may be damaged, and the rest of the old row is kept.
func (s *session) finishAttachment(number int64, contentHash string, size int64) (Attachment, error) {
	var name, mediaType string
	if err := s.queryRow(`SELECT name, media_type FROM attachments WHERE number = ?`, number).Scan(&name, &mediaType); err != nil {
		return Attachment{}, fmt.Errorf("the upload was removed before its end: %w", err)
	}
	var exists, isVisible bool
	err := s.queryRow(`SELECT true, `+visibleToAgents+` FROM attachments WHERE hash = ?`, contentHash).Scan(&exists, &isVisible)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, err
	}
	if exists {
		err := s.execute(`UPDATE attachments SET (name, media_type, agent_name, agent_media_type, agent_uploaded_at) =
			(SELECT name, media_type, agent_name, agent_media_type, agent_uploaded_at FROM attachments WHERE hash = ?) WHERE number = ?`,
			contentHash, number)
		if err != nil {
			return Attachment{}, err
		}
		if err := s.execute(`DELETE FROM attachments WHERE hash = ?`, contentHash); err != nil {
			return Attachment{}, err
		}
	}
	// The date is new again for RemoveUnusedAttachments: the note that will refer to it may not be saved yet.
	err = s.execute(`UPDATE attachments SET hash = ?, size = ?, uploaded_at = ? WHERE number = ?`, contentHash, size, s.now, number)
	if err != nil {
		return Attachment{}, err
	}
	if !s.viewer.isOwner() {
		if !isVisible {
			// The agent gets the name that it gave, not the one from a hidden note, which would reveal that note.
			err := s.execute(`UPDATE attachments SET agent_name = ?, agent_media_type = ? WHERE number = ?`, name, mediaType, number)
			if err != nil {
				return Attachment{}, err
			}
		}
		if err := s.execute(`UPDATE attachments SET agent_uploaded_at = ? WHERE number = ?`, s.now, number); err != nil {
			return Attachment{}, err
		}
	}
	return s.loadAttachment(contentHash)
}

// Attachment describes an attachment. An agent sees those that an agent uploaded, and those that a revision which it may
// see refers to.
func (n *Notebook) Attachment(ctx context.Context, viewer Viewer, contentHash string) (found Attachment, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		found, err = s.loadAttachment(contentHash)
		return err
	})
	return found, err
}

// visibleToAgents is the SQL condition that agents may know of an attachment.
const visibleToAgents = `(agent_uploaded_at IS NOT NULL OR ` + usedVisibly + `)`

// usedVisibly is the SQL condition that a revision which agents can see refers to an attachment.
const usedVisibly = `EXISTS (SELECT 1 FROM revision_attachments u JOIN revisions r ON r.sequence = u.revision JOIN notes n ON n.id = r.note_id
	WHERE u.hash = attachments.hash AND r.hidden = 0 AND n.hidden = 0)`

func (s *session) loadAttachment(contentHash string) (found Attachment, err error) {
	columns, condition, isUsed := `name, media_type`, `true`, `EXISTS (SELECT 1 FROM revision_attachments WHERE hash = attachments.hash)`
	if !s.viewer.isOwner() {
		columns = `coalesce(agent_name, name), coalesce(agent_media_type, media_type)`
		condition, isUsed = visibleToAgents, usedVisibly
	}
	contentHash = strings.ToLower(contentHash)
	err = s.queryRow(`SELECT hash, size, `+columns+` FROM attachments WHERE hash = ? AND `+condition,
		contentHash).Scan(&found.Hash, &found.Size, &found.Name, &found.MediaType)
	if !errors.Is(err, sql.ErrNoRows) {
		return found, err
	}
	// The question is the same whether or not a hidden note has the file, so the answer tells an agent nothing.
	var isNamed bool
	if err := s.queryRow(`SELECT `+isUsed+` FROM (SELECT ? AS hash) attachments`, contentHash).Scan(&isNamed); err != nil {
		return Attachment{}, err
	}
	if isNamed {
		return Attachment{}, fmt.Errorf("attachment %s: %w", Shorten(contentHash), ErrContentMissing)
	}
	return Attachment{}, fmt.Errorf("attachment %s: %w", Shorten(contentHash), ErrNotFound)
}

// ReadAttachment writes the content of an attachment to destination. The hash can only be compared after the last
// byte: if it is wrong, the error matches store.ErrDamaged and what was written must not be used.
func (n *Notebook) ReadAttachment(ctx context.Context, viewer Viewer, contentHash string, destination io.Writer) (Attachment, error) {
	var found Attachment
	err := n.read(ctx, viewer, func(s *session) (err error) {
		found, err = s.loadAttachment(contentHash)
		return err
	})
	if err != nil {
		return Attachment{}, err
	}
	content := newAttachmentCheck(found.Hash, found.Size)
	for position := 0; content.isIncomplete(); position++ {
		// One transaction for each piece. A single one would keep the database from tidying up behind a slow reader.
		var piece []byte
		err := n.read(ctx, viewer, func(s *session) (err error) {
			piece, err = s.loadPiece(found.Hash, position)
			return err
		})
		if err != nil {
			return Attachment{}, fmt.Errorf("attachment %s: %w", contentHash, err)
		}
		content.add(piece)
		if _, err := destination.Write(piece); err != nil {
			return Attachment{}, err
		}
	}
	if err := content.result(); err != nil {
		return Attachment{}, fmt.Errorf("attachment %s: %w", contentHash, err)
	}
	return found, nil
}

// loadPiece looks the attachment up by its hash each time, because an upload of the same content replaces all the pieces.
func (s *session) loadPiece(contentHash string, position int) (piece []byte, err error) {
	err = s.queryRow(`SELECT bytes FROM attachment_pieces
		WHERE attachment = (SELECT number FROM attachments WHERE hash = ?) AND position = ?`, contentHash, position).Scan(&piece)
	if errors.Is(err, sql.ErrNoRows) || err == nil && len(piece) == 0 {
		return nil, fmt.Errorf("%w: a part of the attachment is missing", store.ErrDamaged)
	}
	return piece, err
}

// attachmentCheck compares the pieces of an attachment with its hash and size.
type attachmentCheck struct {
	hash       hash.Hash
	wantedHash string
	left       int64
}

func newAttachmentCheck(wantedHash string, size int64) *attachmentCheck {
	return &attachmentCheck{sha256.New(), wantedHash, size}
}

func (c *attachmentCheck) isIncomplete() bool { return c.left > 0 }

func (c *attachmentCheck) add(piece []byte) {
	c.hash.Write(piece)
	c.left -= int64(len(piece))
}

func (c *attachmentCheck) result() error {
	if c.left != 0 || hex.EncodeToString(c.hash.Sum(nil)) != c.wantedHash {
		return fmt.Errorf("%w: the content does not match its hash", store.ErrDamaged)
	}
	return nil
}

// checkNewAttachments keeps an agent from referring to an attachment that it cannot see. Otherwise it could learn
// that a hidden note has a file, by writing the hash of that file in a note of its own.
func (s *session) checkNewAttachments(content Content, noteID string) error {
	if s.viewer.isOwner() {
		return nil
	}
	hashes := s.readingOf(content).attachments
	if len(hashes) == 0 {
		return nil
	}
	list, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	// The history comes last, and only for a file that is not stored any more: a note can have thousands of files in each of
	// thousands of revisions, and the owner waits meanwhile.
	var unknown string
	err = s.queryRow(`SELECT wanted.value FROM json_each(?1) wanted WHERE NOT (
			EXISTS (SELECT 1 FROM attachments WHERE hash = wanted.value AND `+visibleToAgents+`)
			OR EXISTS (SELECT 1 FROM revision_attachments u INDEXED BY revision_attachments_hash CROSS JOIN revisions r ON r.sequence = u.revision
				WHERE u.hash = wanted.value AND r.note_id = ?2 AND `+s.viewer.seesRevision("r")+`))
		LIMIT 1`, string(list), noteID).Scan(&unknown)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("attachment %s: %w", unknown, ErrNotFound)
}

// forgetAgentUploads hides the attachments of a note together with the note, even those that an agent uploaded. The name
// that the agent gave stays: if another visible note has the attachment, agents must not see the owner's name for it.
// Revisions that were already hidden do not count, or the agent could tell which files the note had meanwhile.
func (s *session) forgetAgentUploads(noteID string) error {
	return s.execute(`UPDATE attachments SET agent_uploaded_at = NULL WHERE hash IN (
		SELECT u.hash FROM revision_attachments u JOIN revisions r ON r.sequence = u.revision WHERE r.note_id = ? AND r.hidden = 0)`, noteID)
}

// RemoveUnusedAttachments removes the attachments that no note and no kept revision refers to, and what killed
// uploads left. It returns their number. Only the owner may do it.
//
// It spares what was uploaded at or after uploadedBefore. Leave some hours, or it removes the attachment of a note that
// is still being written.
//
// An agent that uploaded a file loses sight of it at the same time if only hidden notes refer to it. Otherwise the
// agent could tell that such a note exists, because its file was not removed.
func (n *Notebook) RemoveUnusedAttachments(ctx context.Context, viewer Viewer, uploadedBefore time.Time) (removed int, err error) {
	if err := viewer.require(owner); err != nil {
		return 0, err
	}
	candidates, err := n.findUnusedAttachments(ctx, uploadedBefore)
	if err != nil {
		return 0, err
	}
	return n.removeIfStillUnused(ctx, candidates, uploadedBefore)
}

// isUnused is the SQL condition that an attachment is old enough and, as far as the derived table knows, not in use.
const isUnused = `uploaded_at < ? AND (hash IS NULL OR hash NOT IN (SELECT hash FROM revision_attachments))`

// findUnusedAttachments returns numbers of attachments. It reads the text of every revision, because the table of
// attachments in use is only derived from it, and an error there must not remove a file. This takes long, so it is done
// without the write lock.
func (n *Notebook) findUnusedAttachments(ctx context.Context, uploadedBefore time.Time) (numbers []int64, err error) {
	err = n.read(ctx, Owner(), func(s *session) error {
		candidates := map[string]int64{} // By hash.
		_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
			var number int64
			var contentHash sql.NullString
			err = row.Scan(&number, &contentHash)
			if contentHash.Valid {
				candidates[contentHash.String] = number
			} else {
				numbers = append(numbers, number)
			}
			return none, err
		}, `SELECT number, hash FROM attachments WHERE `+isUnused, uploadedBefore.UnixMilli())
		if err != nil || len(candidates) == 0 {
			return err
		}
		// The files of a note can arrive long before the last of its revisions.
		_, err = queryAll(s, func(row scanner) (none struct{}, err error) {
			found, err := scanRevision(row)
			for _, contentHash := range attachmentHashes(found.Content) {
				delete(candidates, contentHash)
			}
			return none, err
		}, `SELECT `+revisionColumns+` FROM revisions r UNION ALL SELECT `+waitingColumns+` FROM waiting_revisions r`)
		for _, number := range candidates {
			numbers = append(numbers, number)
		}
		return err
	})
	return numbers, err
}

// removeIfStillUnused spares what a note saved in the meantime refers to.
func (n *Notebook) removeIfStillUnused(ctx context.Context, numbers []int64, uploadedBefore time.Time) (removed int, err error) {
	err = n.write(ctx, Owner(), owner, func(s *session) error {
		for _, number := range numbers {
			result, err := s.transaction.ExecContext(ctx, `DELETE FROM attachments WHERE number = ? AND `+isUnused,
				number, uploadedBefore.UnixMilli())
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			removed += int(count)
		}
		return s.execute(`UPDATE attachments SET agent_uploaded_at = NULL WHERE agent_uploaded_at < ? AND NOT `+usedVisibly,
			uploadedBefore.UnixMilli())
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}
