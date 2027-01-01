package notes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// state is everything about a note that a revision records.
type state struct {
	Content
	hidden  bool
	deleted bool
}

func (s state) equal(other state) bool {
	return s.Content.equal(other.Content) && s.hidden == other.hidden && s.deleted == other.deleted
}

// revision is a row of the revisions table.
type revision struct {
	sequence       int64
	id             string
	noteID         string
	parentID       string // Empty for the first revision.
	secondParentID string // Empty except for a merge.
	// parentWithheld means that it has a parent that is not named here, because whoever has this database may not know of it.
	parentWithheld bool
	created        int64
	noteCreated    int64
	author         string
	storedHash     []byte
	state
}

// fields are what the hash of a revision covers, in this order. docs/internals.md describes them for other programs.
// The first one names the format, so that another one can be added.
func (r revision) fields() []string {
	return append([]string{
		"knoten revision 1", r.id, r.noteID, r.parentID, r.secondParentID, strconv.FormatBool(r.parentWithheld),
		strconv.FormatInt(r.created, 10), strconv.FormatInt(r.noteCreated, 10), r.author,
		r.Title, r.Kind, r.Body, r.Properties.String(), strconv.FormatBool(r.hidden), strconv.FormatBool(r.deleted),
		strconv.Itoa(len(r.Aliases)),
	}, r.Aliases...)
}

// hash is the SHA-256 of the fields. The length of each comes first, in 8 bytes with the highest first, so two different
// revisions never give the same input.
func (r revision) hash() []byte {
	hash := sha256.New()
	for _, field := range r.fields() {
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		io.WriteString(hash, field)
	}
	return hash.Sum(nil)
}

const revisionColumns = `r.sequence, r.id, r.note_id, r.parent_id, r.second_parent_id, r.parent_withheld, r.created_at,
	r.note_created_at, r.author, r.hash, r.hidden,
	r.deleted, r.title, r.kind, r.aliases, r.properties, r.body`

func scanRevision(row scanner) (revision, error) {
	var found revision
	var parentID, secondParentID sql.NullString
	var aliases, properties string
	err := row.Scan(&found.sequence, &found.id, &found.noteID, &parentID, &secondParentID, &found.parentWithheld,
		&found.created, &found.noteCreated, &found.author, &found.storedHash,
		&found.hidden, &found.deleted, &found.Title, &found.Kind, &aliases, &properties, &found.Body)
	if err != nil {
		return revision{}, err
	}
	found.parentID, found.secondParentID = parentID.String, secondParentID.String
	found.Properties = storedProperties(properties)
	found.Aliases, err = readAliases(aliases, "revision "+found.id)
	return found, err
}

// readAliases reads what this package stored. The owner is named if it is damaged.
func readAliases(stored, owner string) (aliases []string, err error) {
	if err := json.Unmarshal([]byte(stored), &aliases); err != nil {
		return nil, fmt.Errorf("%w: the aliases of %s: %w", store.ErrDamaged, owner, err)
	}
	return aliases, nil
}

// RevisionSummary identifies a revision in the history of a note.
type RevisionSummary struct {
	ID     string
	NoteID string
	// ParentID is the revision that this one replaced, or "". For an agent, revisions made while the note was hidden
	// are left out, and this is the latest one before them.
	ParentID string
	Created  time.Time
	// Author is who made it: "owner", "agent:" and the name of the agent, "import", "sync", "conflict:" and the id of the note
	// that this one keeps a version of, or "withheld". It is empty for every agent, also about its own revisions, so that no agent
	// learns of another.
	Author string
	Title  string
	// Hidden and Deleted tell the state of the note from this revision on.
	Hidden  bool
	Deleted bool
}

// Revision is a past or current state of a note, in full.
type Revision struct {
	RevisionSummary
	Content Content
}

// RevisionList is a page of the history of a note.
type RevisionList struct {
	Revisions []RevisionSummary
	// Total counts every revision that the viewer may see, on all pages.
	Total int
}

// Revisions returns the history of a note, latest first. It can return ErrTooSlow.
func (n *Notebook) Revisions(ctx context.Context, viewer Viewer, id string, page Page) (list RevisionList, err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		if _, err := s.locate(id); err != nil {
			return err
		}
		list, err = s.history(id, page)
		return err
	})
	return list, err
}

func (s *session) history(id string, page Page) (list RevisionList, err error) {
	limit, offset := page.limitAndOffset()
	err = s.queryRow(`SELECT count(*) FROM revisions r WHERE note_id = ? AND `+s.viewer.seesRevision("r"), id).Scan(&list.Total)
	if err != nil {
		return list, err
	}
	list.Revisions, err = queryAll(s, func(row scanner) (RevisionSummary, error) { return s.scanRevisionSummary(row) },
		`SELECT `+s.revisionSummaryColumns()+` FROM revisions r
			WHERE note_id = ? AND `+s.viewer.seesRevision("r")+` ORDER BY sequence DESC LIMIT ? OFFSET ?`, id, limit, offset)
	return list, err
}

// revisionSummaryColumns are what scanRevisionSummary reads, from revisions under the alias r.
func (s *session) revisionSummaryColumns() string {
	author, parent := `r.author`, `r.parent_id`
	if !s.viewer.isOwner() {
		// The id of a parent that is not shown would reveal that something was left out, so it is the latest one that is shown.
		author = `''`
		parent = `(SELECT p.id FROM revisions p WHERE p.note_id = r.note_id AND p.sequence < r.sequence AND ` + s.viewer.seesRevision("p") + `
			ORDER BY p.sequence DESC LIMIT 1)`
	}
	return `r.id, r.note_id, ` + parent + `, r.created_at, ` + author + `, r.title, r.hidden, r.deleted`
}

func (s *session) scanRevisionSummary(row scanner) (found RevisionSummary, err error) {
	var parentID sql.NullString
	var created int64
	err = row.Scan(&found.ID, &found.NoteID, &parentID, &created, &found.Author, &found.Title, &found.Hidden, &found.Deleted)
	found.ParentID, found.Created = parentID.String, timeFrom(created)
	return found, err
}

// Revision returns one revision in full.
func (n *Notebook) Revision(ctx context.Context, viewer Viewer, revisionID string) (found Revision, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		stored, err := s.loadRevision(revisionID)
		if err != nil {
			return err
		}
		found, err = s.describeRevision(stored)
		return err
	})
	return found, err
}

func (s *session) describeRevision(stored revision) (found Revision, err error) {
	found.Content = stored.Content
	found.RevisionSummary, err = s.scanRevisionSummary(s.queryRow(`SELECT `+s.revisionSummaryColumns()+` FROM revisions r WHERE r.id = ?`, stored.id))
	return found, err
}

// RevisionSize is Size for a revision.
func (n *Notebook) RevisionSize(ctx context.Context, viewer Viewer, revisionID string) (size int64, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		err := s.queryRow(`SELECT octet_length(r.body) + octet_length(r.properties) + octet_length(r.aliases)
			FROM revisions r JOIN notes n ON n.id = r.note_id
			WHERE r.id = ? AND `+viewer.seesRevision("r")+` AND `+viewer.sees("n"), revisionID).Scan(&size)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("revision %s: %w", Shorten(revisionID), ErrNotFound)
		}
		return err
	})
	return size, err
}

// loadRevision returns a revision that the viewer may see: neither it nor its note may be hidden from the viewer.
func (s *session) loadRevision(revisionID string) (revision, error) {
	return s.loadRevisionIf(revisionID, s.viewer.seesRevision("r")+` AND `+s.viewer.sees("n"))
}

// loadAnyRevision is for what keeps the database in order, as loadAny is.
func (s *session) loadAnyRevision(revisionID string) (revision, error) {
	return s.loadRevisionIf(revisionID, "true")
}

func (s *session) loadRevisionIf(revisionID, condition string) (revision, error) {
	found, err := scanRevision(s.queryRow(`SELECT `+revisionColumns+` FROM revisions r JOIN notes n ON n.id = r.note_id
		WHERE r.id = ? AND `+condition, revisionID))
	if errors.Is(err, sql.ErrNoRows) {
		return revision{}, fmt.Errorf("revision %s: %w", Shorten(revisionID), ErrNotFound)
	}
	return found, err
}
