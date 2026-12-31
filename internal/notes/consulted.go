package notes

import "context"

// mostConsulted is how many consulted notes are kept.
const mostConsulted = 200

// Consult puts a note at the start of the list of consulted notes. The note itself does not change, so sync has nothing to do. Only the
// owner may use it.
func (n *Notebook) Consult(ctx context.Context, viewer Viewer, id string) error {
	return n.write(ctx, viewer, owner, func(s *session) error {
		number, err := s.locate(id)
		if err != nil {
			return err
		}
		err = s.execute(`INSERT INTO consulted_notes SELECT ?, coalesce(max(position), 0) + 1 FROM consulted_notes WHERE true
			ON CONFLICT (note) DO UPDATE SET position = excluded.position`, number)
		if err != nil {
			return err
		}
		return s.execute(`DELETE FROM consulted_notes WHERE position <=
			(SELECT position FROM consulted_notes ORDER BY position DESC LIMIT 1 OFFSET ?)`, mostConsulted)
	})
}

// Consulted returns the live notes among those that the owner consulted last, the last one first. Only the owner may use it. It can
// return ErrTooSlow.
func (n *Notebook) Consulted(ctx context.Context, viewer Viewer, page Page) (found PageOf[Summary], err error) {
	if err := viewer.require(owner); err != nil {
		return found, err
	}
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		found, err = queryPage(s, page, readSummary, `SELECT `+summaryColumns+` FROM consulted_notes c CROSS JOIN notes n ON n.number = c.note
			WHERE n.deleted_at IS NULL ORDER BY c.position DESC`)
		return err
	})
	return found, err
}
