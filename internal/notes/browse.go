package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Filter limits a list or a search. The zero Filter keeps every live note.
type Filter struct {
	// Kind keeps the notes of one kind.
	Kind string
	// Tag keeps the notes that have a tag, written with or without its # sign.
	Tag string
}

// Page chooses a part of a long result. Results have a fixed order, so pages do not overlap while nothing changes.
type Page struct {
	// Offset is the number of results to skip.
	Offset int
	// Limit is the largest number of results to return. Zero or less means 50, and 500 is the most.
	Limit int
}

func (p Page) limitAndOffset() (limit, offset int) {
	const usual, most = 50, 500
	if p.Limit <= 0 {
		p.Limit = usual
	}
	return min(p.Limit, most), max(p.Offset, 0)
}

// NoteList is a page of a list.
type NoteList struct {
	Notes []Summary
	// Total counts every note that matches, on all pages.
	Total int
}

// Get returns a note, in the trash or not.
func (n *Notebook) Get(ctx context.Context, viewer Viewer, id string) (note Note, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		note, _, err = s.load(id)
		return err
	})
	return note, err
}

// Resolve returns the note that [[title]] leads to: the one with that title or, failing that, with that alias.
func (n *Notebook) Resolve(ctx context.Context, viewer Viewer, title string) (found Summary, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		title, err := cleanTitle(title)
		if err != nil {
			return err
		}
		found, err = scanSummary(s.queryRow(`SELECT `+summaryColumns+` FROM notes n WHERE n.number = `+viewer.resolved("?1"),
			titleKey(title)))
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("a note named %q: %w", title, ErrNotFound)
		}
		return err
	})
	return found, err
}

// EqualTitles returns the live notes that share their title with another one, in groups. In each group, links with that
// title lead to the first note. See Create for how this happens. An agent only sees the notes that are not hidden.
func (n *Notebook) EqualTitles(ctx context.Context, viewer Viewer) (groups [][]Summary, err error) {
	groups = [][]Summary{}
	err = n.read(ctx, viewer, func(s *session) error {
		visible := ` FROM notes n WHERE n.deleted_at IS NULL AND ` + viewer.sees("n")
		previous := ""
		_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
			var key string
			found, err := scanSummary(row, &key)
			if len(groups) == 0 || key != previous {
				groups = append(groups, nil)
			}
			previous = key
			groups[len(groups)-1] = append(groups[len(groups)-1], found)
			return none, err
		}, `SELECT `+summaryColumns+`, n.title_key`+visible+`
			AND n.title_key IN (SELECT n.title_key`+visible+` GROUP BY n.title_key HAVING count(*) > 1)
			ORDER BY n.title_key, `+firstByTitle("n"))
		return err
	})
	return groups, err
}

// List returns live notes, last changed first.
func (n *Notebook) List(ctx context.Context, viewer Viewer, filter Filter, page Page) (NoteList, error) {
	return n.list(ctx, viewer, `n.deleted_at IS NULL`, filter, page)
}

// Trash returns the notes in the trash, last deleted first.
func (n *Notebook) Trash(ctx context.Context, viewer Viewer, page Page) (NoteList, error) {
	return n.list(ctx, viewer, `n.deleted_at IS NOT NULL`, Filter{}, page)
}

func (n *Notebook) list(ctx context.Context, viewer Viewer, condition string, filter Filter, page Page) (list NoteList, err error) {
	filterCondition, arguments := filter.condition()
	from := ` FROM notes n WHERE ` + condition + ` AND ` + viewer.sees("n") + filterCondition
	limit, offset := page.limitAndOffset()
	err = n.read(ctx, viewer, func(s *session) error {
		if err := s.queryRow(`SELECT count(*)`+from, arguments...).Scan(&list.Total); err != nil {
			return err
		}
		list.Notes, err = queryAll(s, readSummary, `SELECT `+summaryColumns+from+`
			ORDER BY n.updated_at DESC, n.id DESC LIMIT ? OFFSET ?`, append(arguments, limit, offset)...)
		return err
	})
	return list, err
}

func readSummary(row scanner) (Summary, error) { return scanSummary(row) }

// condition returns SQL that continues a WHERE clause about notes under the alias n, and its arguments.
func (f Filter) condition() (condition string, arguments []any) {
	if f.Kind != "" {
		condition += ` AND n.kind = ?`
		arguments = append(arguments, f.Kind)
	}
	if len(f.Tag) > MaxNameSize+len("#") {
		return ` AND false`, nil
	}
	if f.Tag != "" {
		condition += ` AND n.number IN (SELECT note FROM note_tags WHERE tag = ?)`
		arguments = append(arguments, cleanTag(strings.TrimPrefix(f.Tag, "#")))
	}
	return condition, arguments
}

// Link is a [[Target#Heading|Text]] in a note.
type Link struct {
	Target  string
	Heading string
	Text    string
	// Note is where the link leads now, or nil.
	Note *Summary
}

// Links returns the links in a note, in the order of its text.
func (n *Notebook) Links(ctx context.Context, viewer Viewer, id string) (links []Link, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		_, number, err := s.load(id)
		if err != nil {
			return err
		}
		targets := map[string]*Summary{} // By the key of the title or alias.
		_, err = queryAll(s, func(row scanner) (none struct{}, err error) {
			var key string
			found, err := scanSummary(row, &key)
			targets[key] = &found
			return none, err
		}, `SELECT `+summaryColumns+`, l.target_key FROM (SELECT DISTINCT target_key FROM note_links WHERE note = ?) l
			JOIN notes n ON n.number = `+viewer.resolved("l.target_key"), number)
		if err != nil {
			return err
		}
		links, err = queryAll(s, func(row scanner) (link Link, err error) {
			var key string
			err = row.Scan(&link.Target, &key, &link.Heading, &link.Text)
			link.Note = targets[key]
			return link, err
		}, `SELECT target, target_key, heading, label FROM note_links WHERE note = ? ORDER BY position`, number)
		return err
	})
	return links, err
}

// Backlinks returns the live notes with a link that leads to this note, by title.
func (n *Notebook) Backlinks(ctx context.Context, viewer Viewer, id string) (sources []Summary, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		_, number, err := s.load(id)
		if err != nil {
			return err
		}
		sources, err = queryAll(s, readSummary, `SELECT DISTINCT `+summaryColumns+`
			FROM note_links l JOIN notes n ON n.number = l.note
			WHERE l.target_key IN (
					SELECT title_key FROM notes WHERE number = ?1 UNION SELECT alias_key FROM note_aliases WHERE note = ?1)
				AND n.deleted_at IS NULL AND `+viewer.sees("n")+` AND `+viewer.resolved("l.target_key")+` = ?1
			ORDER BY n.title_key, n.id`, number)
		return err
	})
	return sources, err
}

// UnresolvedLink is a link that leads to no note.
type UnresolvedLink struct {
	Target string
	// From is the note that has the link.
	From Summary
}

// UnresolvedLinks returns the links of live notes that lead nowhere, by target.
func (n *Notebook) UnresolvedLinks(ctx context.Context, viewer Viewer) (links []UnresolvedLink, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		links, err = queryAll(s, func(row scanner) (link UnresolvedLink, err error) {
			link.From, err = scanSummary(row, &link.Target)
			return link, err
		}, `SELECT `+summaryColumns+`, min(l.target)
			FROM note_links l JOIN notes n ON n.number = l.note
			WHERE n.deleted_at IS NULL AND `+viewer.sees("n")+` AND `+viewer.resolved("l.target_key")+` IS NULL
			GROUP BY l.target_key, n.number ORDER BY l.target_key, n.title_key, n.id`)
		return err
	})
	return links, err
}

// TagCount tells how many live notes have a tag.
type TagCount struct {
	Tag   string
	Notes int
}

// Tags returns every tag in use, in alphabetical order.
func (n *Notebook) Tags(ctx context.Context, viewer Viewer) (tags []TagCount, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		tags, err = queryAll(s, func(row scanner) (tag TagCount, err error) {
			err = row.Scan(&tag.Tag, &tag.Notes)
			return tag, err
		}, `SELECT tag, count(*) FROM note_tags
			WHERE note IN (SELECT n.number FROM notes n WHERE n.deleted_at IS NULL AND `+viewer.sees("n")+`)
			GROUP BY tag ORDER BY tag`)
		return err
	})
	return tags, err
}
