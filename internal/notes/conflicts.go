package notes

import (
	"context"
	"database/sql"
	"errors"
)

// OpenConflict is a conflict note that the owner has not settled yet.
type OpenConflict struct {
	Conflict Summary
	// First is the note whose version it keeps, in the trash or not. It is nil if that one was purged, or if it is the note with the
	// schema, which no call can read.
	First *Summary
}

// OpenConflicts returns the conflicts that are not settled, the last received first. A conflict is open as long as its note is not in the
// trash and has the title that sync gave it. So nothing is stored about it, and the server and all devices agree. With noteID, only
// those are returned in which this note is the conflict note, which comes first, or the first note. Only the owner may use it. It can return ErrTooSlow.
func (n *Notebook) OpenConflicts(ctx context.Context, viewer Viewer, noteID string, page Page) (found PageOf[OpenConflict], err error) {
	if err := viewer.require(owner); err != nil {
		return found, err
	}
	type pair struct{ conflictID, firstID string }
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		// Titles are only read for this page: SQLite would have to sort them.
		pairs, err := queryPage(s, page, func(row scanner) (ids pair, err error) {
			err = row.Scan(&ids.conflictID, &ids.firstID)
			return ids, err
		}, `SELECT n.id, substr(f.author, 10) FROM revisions f INDEXED BY revisions_conflict CROSS JOIN notes n ON n.id = f.note_id
			WHERE `+isConflictNote+` AND n.deleted_at IS NULL AND n.title = f.title AND (?1 = '' OR n.id = ?1 OR f.author = ?2)
			ORDER BY n.id = ?1 DESC, f.sequence DESC`, noteID, conflictPrefix+noteID)
		if err != nil {
			return err
		}
		found = PageOf[OpenConflict]{Items: []OpenConflict{}, Total: pairs.Total}
		load := func(id string) (Summary, error) {
			return scanSummary(s.queryRow(`SELECT `+summaryColumns+` FROM notes n WHERE n.id = ? AND `+viewer.sees("n"), id))
		}
		for _, ids := range pairs.Items {
			var open OpenConflict
			if open.Conflict, err = load(ids.conflictID); err != nil {
				return err
			}
			first, err := load(ids.firstID)
			if err == nil {
				open.First = &first
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			found.Items = append(found.Items, open)
		}
		return nil
	})
	return found, err
}
