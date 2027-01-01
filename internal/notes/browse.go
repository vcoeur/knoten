package notes

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// Filter limits a list or a search. The zero Filter keeps every live note.
type Filter struct {
	// Kind keeps the notes of one kind.
	Kind string
	// Tag keeps the notes that have a tag, written with or without its # sign.
	Tag string
	// Type keeps the notes of one type. It is the same as the property "type" with this value.
	Type string
	// Properties keeps the notes that have all of these, at most MaxFilterProperties.
	Properties []PropertyFilter
}

// PropertyFilter keeps the notes in which a property has a value, alone or in a list. Case and accents do not count.
//
// A link is found by the title and by each alias of the note that it leads to, or by what is written in it if it leads nowhere. Accents
// count there, as in every title. A year or a month also finds the dates in it: 2023 finds 2023-05-14. Of a note with very many values,
// those over MaxPropertyValues and MaxPropertyValuesSize are not found, nor is a value longer than MaxNameSize, except a link.
type PropertyFilter struct{ Name, Value string }

// MaxFilterProperties is the most properties in one Filter. More are refused with ErrTooLong.
const MaxFilterProperties = 20

// Page chooses a part of a long result. Results have a fixed order, so pages do not overlap while nothing changes.
type Page struct {
	// Offset is the number of results to skip.
	Offset int
	// Limit is the largest number of results to return. Zero or less means 50, and 500 is the most.
	Limit int
}

const (
	// UsualPageSize is how many results a Page without a limit has.
	UsualPageSize = 50
	// MaxPageSize is the most results that a page can have.
	MaxPageSize = 500
)

// WholeList is the Page for a program that prints a complete list. It needs memory for all of it, so the server never uses it.
var WholeList = Page{Limit: math.MaxInt}

func (p Page) limitAndOffset() (limit, offset int) {
	if p == WholeList {
		return p.Limit, 0
	}
	if p.Limit <= 0 {
		p.Limit = UsualPageSize
	}
	return min(p.Limit, MaxPageSize), max(p.Offset, 0)
}

// NoteList is a page of a list.
type NoteList struct {
	Notes []Summary
	// Total counts every note that matches, on all pages.
	Total int
}

// PageOf is a page of a list of something other than notes.
type PageOf[T any] struct {
	Items []T
	// Total counts every result, on all pages.
	Total int
}

// queryPage is queryAll for one page. It keeps only the rows of that page and counts the others: agents choose how many there
// are and how long, so all of them could fill the memory.
func queryPage[T any](s *session, page Page, read func(scanner) (T, error), query string, arguments ...any) (PageOf[T], error) {
	limit, offset := page.limitAndOffset()
	found := PageOf[T]{Items: []T{}}
	_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
		found.Total++
		if found.Total > offset && len(found.Items) < limit {
			item, err := read(row)
			found.Items = append(found.Items, item)
			return none, err
		}
		return none, nil
	}, query, arguments...)
	return found, err
}

// Get returns a note, in the trash or not.
func (n *Notebook) Get(ctx context.Context, viewer Viewer, id string) (note Note, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		note, _, err = s.load(id)
		return err
	})
	return note, err
}

// Size returns how many bytes the content of a note has, without reading it. It tells a caller whether to expect a large one.
func (n *Notebook) Size(ctx context.Context, viewer Viewer, id string) (size int64, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		number, err := s.locate(id)
		if err != nil {
			return err
		}
		return s.queryRow(`SELECT octet_length(body) + octet_length(properties) + octet_length(aliases) FROM notes WHERE number = ?`,
			number).Scan(&size)
	})
	return size, err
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
			return fmt.Errorf("a note named %q: %w", Shorten(title), ErrNotFound)
		}
		return err
	})
	return found, err
}

// ResolveTrashed returns the notes in the trash with this title or, failing that, with this alias, last deleted first.
// Several can have the same one, because deleting a note frees its title.
func (n *Notebook) ResolveTrashed(ctx context.Context, viewer Viewer, title string) (found []Summary, err error) {
	err = n.read(ctx, viewer, func(s *session) error {
		title, err := cleanTitle(title)
		if err != nil {
			return err
		}
		for _, condition := range []string{`n.title_key = ?`, `n.number IN (SELECT note FROM note_aliases WHERE alias_key = ?)`} {
			found, err = queryAll(s, readSummary, `SELECT `+summaryColumns+` FROM notes n
				WHERE n.deleted_at IS NOT NULL AND `+viewer.sees("n")+` AND `+condition+` ORDER BY n.deleted_at DESC, n.id DESC`, titleKey(title))
			if err != nil || len(found) > 0 {
				return err
			}
		}
		return nil
	})
	return found, err
}

// CloseTitles returns up to five live notes whose title looks like this one, the closest first. It helps to correct a
// title that Resolve does not find. It can return ErrTooSlow.
func (n *Notebook) CloseTitles(ctx context.Context, viewer Viewer, title string) (closest []Summary, err error) {
	const most, least = 5, 0.4
	type candidate struct {
		note     Summary
		likeness float64
	}
	wanted := fold(title[:min(len(title), MaxNameSize)])
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		var candidates []candidate
		_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
			note, err := scanSummary(row)
			if likeness := likeness(wanted, fold(note.Title)); likeness >= least {
				candidates = append(candidates, candidate{note, likeness})
				slices.SortStableFunc(candidates, func(a, b candidate) int { return cmp.Compare(b.likeness, a.likeness) })
				candidates = candidates[:min(len(candidates), most)] // At once: thousands of long titles can be alike.
			}
			return none, err
		}, `SELECT `+summaryColumns+` FROM notes n WHERE n.deleted_at IS NULL AND `+viewer.sees("n")+` ORDER BY n.title_key, n.id`)
		closest = []Summary{}
		for _, candidate := range candidates {
			closest = append(closest, candidate.note)
		}
		return err
	})
	return closest, err
}

// likeness is the share of pairs of neighbouring characters that two folded texts have in common, from 0 to 1. A text that
// contains the other one counts as at least half like it.
func likeness(a, b string) float64 {
	pairs := func(text string) map[[2]rune]bool {
		found := map[[2]rune]bool{}
		previous := ' '
		for _, r := range text + " " {
			found[[2]rune{previous, r}] = true
			previous = r
		}
		return found
	}
	ofA, ofB := pairs(a), pairs(b)
	shared := 0
	for pair := range ofA {
		if ofB[pair] {
			shared++
		}
	}
	result := 2 * float64(shared) / float64(len(ofA)+len(ofB))
	const shortest = 3 // In bytes. Anything shorter is part of too many titles.
	if min(len(a), len(b)) >= shortest && (strings.Contains(a, b) || strings.Contains(b, a)) {
		result = max(result, 0.5)
	}
	return result
}

// EqualTitles returns the live notes that share their title with another one, in groups. In each group, links with that
// title lead to the first note. See Create for how this happens. An agent only sees the notes that are not hidden. It can
// return ErrTooSlow.
func (n *Notebook) EqualTitles(ctx context.Context, viewer Viewer) (groups [][]Summary, err error) {
	groups = [][]Summary{}
	err = n.readBriefly(ctx, viewer, func(s *session) error {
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

// List returns live notes, last changed first. It can return ErrTooSlow.
func (n *Notebook) List(ctx context.Context, viewer Viewer, filter Filter, page Page) (NoteList, error) {
	found, total, err := listNotes(ctx, n, viewer, lastChanged, `n.deleted_at IS NULL`, filter, page, ``, readSummary)
	return NoteList{found, total}, err
}

// ListByCreation returns live notes, last created first. Of notes with the same date, the one with the highest id comes first. It can
// return ErrTooSlow.
func (n *Notebook) ListByCreation(ctx context.Context, viewer Viewer, filter Filter, page Page) (NoteList, error) {
	found, total, err := listNotes(ctx, n, viewer, lastCreated, `n.deleted_at IS NULL`, filter, page, ``, readSummary)
	return NoteList{found, total}, err
}

// RevisedSummary is a note in a list, with its current revision.
type RevisedSummary struct {
	Summary
	RevisionID string
}

// TrashList is a page of the trash.
type TrashList struct {
	Notes []RevisedSummary
	// Total counts every note in the trash, on all pages.
	Total int
}

// Trash returns the notes in the trash, last deleted first. Purge refuses a note that has changed since, if it gets this revision.
// It can return ErrTooSlow.
func (n *Notebook) Trash(ctx context.Context, viewer Viewer, page Page) (list TrashList, err error) {
	list.Notes, list.Total, err = listNotes(ctx, n, viewer, lastChanged, `n.deleted_at IS NOT NULL`, Filter{}, page, `, n.revision_id`,
		func(row scanner) (note RevisedSummary, err error) {
			note.Summary, err = scanSummary(row, &note.RevisionID)
			return note, err
		})
	return list, err
}

// listOrder is how SQL reads and sorts notes under the alias n.
type listOrder struct{ index, by string }

var (
	lastChanged = listOrder{``, `n.updated_at DESC, n.id DESC`}
	// lastCreated is only for live notes. In the order of the index, SQLite sorts no titles.
	lastCreated = listOrder{` INDEXED BY notes_live_created`, `n.created_at DESC, n.id DESC`}
)

// listNotes reads more columns after those of a summary.
func listNotes[T any](ctx context.Context, n *Notebook, viewer Viewer, order listOrder, condition string, filter Filter, page Page, more string,
	read func(scanner) (T, error)) (found []T, total int, err error) {
	filterCondition, arguments, err := filter.condition(viewer)
	if err != nil {
		return nil, 0, err
	}
	from := ` FROM notes n` + order.index + ` WHERE ` + condition + ` AND ` + viewer.sees("n") + filterCondition
	limit, offset := page.limitAndOffset()
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		if err := s.queryRow(`SELECT count(*)`+from, arguments...).Scan(&total); err != nil {
			return err
		}
		found, err = queryAll(s, read, `SELECT `+summaryColumns+more+from+`
			ORDER BY `+order.by+` LIMIT ? OFFSET ?`, append(arguments, limit, offset)...)
		return err
	})
	return found, total, err
}

func readSummary(row scanner) (Summary, error) { return scanSummary(row) }

// condition returns SQL that continues a WHERE clause about notes under the alias n, and its arguments.
func (f Filter) condition(viewer Viewer) (condition string, arguments []any, err error) {
	if f.Kind != "" {
		condition += ` AND n.kind = ?`
		arguments = append(arguments, f.Kind)
	}
	if len(f.Tag) > MaxNameSize+len("#") {
		return ` AND false`, nil, nil
	}
	if f.Tag != "" {
		condition += ` AND n.number IN (SELECT note FROM note_tags WHERE tag = ?)`
		arguments = append(arguments, cleanTag(strings.TrimPrefix(f.Tag, "#")))
	}
	properties := f.Properties
	if len(properties) > MaxFilterProperties {
		return "", nil, fmt.Errorf("%w: a filter can have at most %d properties", ErrTooLong, MaxFilterProperties)
	}
	if f.Type != "" {
		properties = append([]PropertyFilter{{propertyType, f.Type}}, properties...)
	}
	for _, property := range properties {
		having, more := property.condition(viewer)
		condition += having
		arguments = append(arguments, more...)
	}
	return condition, arguments, nil
}

// condition looks every value up in an index. An agent gets the same for a link to a hidden note as for one that leads nowhere.
func (p PropertyFilter) condition(viewer Viewer) (condition string, arguments []any) {
	value := strings.TrimSpace(p.Value)
	if value == "" || len(value) > MaxNameSize {
		return ` AND false`, nil
	}
	const having = `SELECT note FROM note_properties INDEXED BY note_properties_value WHERE name = ? AND `
	folded, title := fold(value), titleKey(value)
	found := []string{having + `is_link = 0 AND value_key = ?`, having + `is_link = 1 AND value_key = ?`,
		having + `is_link = 1 AND value_key IN (SELECT k.key FROM (
				SELECT number AS note, title_key AS key FROM notes UNION ALL SELECT note, alias_key FROM note_aliases) k
			WHERE k.note IN (SELECT m.number FROM notes m WHERE m.deleted_at IS NULL AND ` + viewer.sees("m") + ` AND m.number IN (
					SELECT number FROM notes WHERE deleted_at IS NULL AND title_key = ? UNION ALL SELECT note FROM note_aliases WHERE alias_key = ?))
				AND ` + viewer.resolved("k.key") + ` = k.note)`}
	arguments = []any{p.Name, folded, p.Name, title, p.Name, title, title}
	if len(value) < len(time.DateOnly) && isDate(value) {
		// After "-" comes ".", so this is the part of the index with the texts that start like this.
		found = append(found, having+`is_link = 0 AND value_key > ? || '-' AND value_key < ? || '.'
			AND (value_key GLOB ? || '-[0-9][0-9]' OR value_key GLOB ? || '-[0-9][0-9]-[0-9][0-9]')`)
		arguments = append(arguments, p.Name, value, value, value, value)
	}
	return ` AND n.number IN (` + strings.Join(found, ` UNION ALL `) + `)`, arguments
}

// Link is a [[Target#Heading|Text]] in a note.
type Link struct {
	Target  string
	Heading string
	Text    string
	// Note is where the link leads now, or nil.
	Note *Summary
}

// Links returns the links in a note, in the order of its text, and then those in its properties, in the order of their keys. It can
// return ErrTooSlow.
func (n *Notebook) Links(ctx context.Context, viewer Viewer, id string) (links []Link, err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		number, err := s.locate(id)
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

// Backlinks returns the live notes with a link that leads to this note, by title. It can return ErrTooSlow.
func (n *Notebook) Backlinks(ctx context.Context, viewer Viewer, id string, page Page) (sources NoteList, err error) {
	limit, offset := page.limitAndOffset()
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		number, err := s.locate(id)
		if err != nil {
			return err
		}
		if err := s.queryRow(`SELECT count(*) FROM notes n WHERE `+viewer.isSource(), number).Scan(&sources.Total); err != nil {
			return err
		}
		from := ` FROM notes n`
		if sources.Total > MaxPageSize { // To sort many long titles, SQLite would need more memory than a connection can use.
			from += ` INDEXED BY notes_live_title`
		}
		sources.Notes, err = queryAll(s, readSummary, `SELECT `+summaryColumns+from+`
			WHERE `+viewer.isSource()+` ORDER BY n.title_key, n.id LIMIT ?2 OFFSET ?3`, number, limit, offset)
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

// UnresolvedLinks returns the links of live notes that lead nowhere, by target, then by the title of the note. It can return
// ErrTooSlow.
//
// It keeps the titles and targets of one page only. Of the rest, it keeps a few numbers for each note, and nothing for each link.
func (n *Notebook) UnresolvedLinks(ctx context.Context, viewer Viewer, page Page) (links PageOf[UnresolvedLink], err error) {
	type place struct {
		key  string
		note int64
	}
	limit, offset := page.limitAndOffset()
	links.Items = []UnresolvedLink{}
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		order, err := s.titleOrder()
		if err != nil {
			return err
		}
		var places []place // Of this page.
		var key string
		var sources []int64 // The notes with a link to this key.
		endKey := func() {
			slices.SortFunc(sources, func(a, b int64) int { return cmp.Compare(order[a], order[b]) })
			for _, note := range sources {
				if links.Total >= offset && len(places) < limit {
					places = append(places, place{key, note})
				}
				links.Total++
			}
			sources = sources[:0]
		}
		_, err = queryAll(s, func(row scanner) (none struct{}, err error) {
			var found place
			err = row.Scan(&found.key, &found.note)
			if found.key != key {
				endKey()
				key = found.key
			}
			if len(sources) == 0 || sources[len(sources)-1] != found.note {
				sources = append(sources, found.note)
			}
			return none, err
		}, `SELECT l.target_key, l.note FROM note_links l INDEXED BY note_links_target CROSS JOIN notes n ON n.number = l.note
			WHERE n.deleted_at IS NULL AND `+viewer.sees("n")+` AND `+viewer.resolved("l.target_key")+` IS NULL
			ORDER BY l.target_key, l.note`)
		if err != nil {
			return err
		}
		endKey()
		// A note can write one target in several ways. The first one in the alphabet is shown.
		load, err := s.transaction.PrepareContext(s.ctx, `SELECT `+summaryColumns+`,
			(SELECT min(target) FROM note_links WHERE target_key = ?1 AND note = ?2) FROM notes n WHERE n.number = ?2`)
		if err != nil {
			return err
		}
		defer load.Close()
		for _, found := range places {
			var link UnresolvedLink
			link.From, err = scanSummary(load.QueryRowContext(s.ctx, found.key, found.note), &link.Target)
			if err != nil {
				return err
			}
			links.Items = append(links.Items, link)
		}
		return nil
	})
	return links, err
}

// titleOrder returns the place of each live note in the order of titles, by the number of the note.
func (s *session) titleOrder() (map[int64]int, error) {
	order := map[int64]int{}
	_, err := queryAll(s, func(row scanner) (none struct{}, err error) {
		number, err := scanNumber(row)
		order[number] = len(order)
		return none, err
	}, `SELECT n.number FROM notes n INDEXED BY notes_live_title WHERE n.deleted_at IS NULL AND `+s.viewer.sees("n")+`
		ORDER BY n.title_key, n.id`)
	return order, err
}

// TagCount tells how many live notes have a tag.
type TagCount struct {
	Tag   string
	Notes int
}

// Tags returns the tags in use, in alphabetical order. It can return ErrTooSlow.
func (n *Notebook) Tags(ctx context.Context, viewer Viewer, page Page) (tags PageOf[TagCount], err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		tags, err = queryPage(s, page, func(row scanner) (tag TagCount, err error) {
			err = row.Scan(&tag.Tag, &tag.Notes)
			return tag, err
		}, `SELECT tag, count(*) FROM note_tags INDEXED BY note_tags_tag -- In its order, SQLite keeps one tag at a time.
			WHERE note IN (SELECT n.number FROM notes n WHERE n.deleted_at IS NULL AND `+viewer.sees("n")+`)
			GROUP BY tag ORDER BY tag`)
		return err
	})
	return tags, err
}

// KindCount tells how many live notes have a kind.
type KindCount struct {
	Kind  string
	Notes int
}

// Kinds returns the kinds in use, in alphabetical order. It can return ErrTooSlow.
func (n *Notebook) Kinds(ctx context.Context, viewer Viewer, page Page) (kinds PageOf[KindCount], err error) {
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		kinds, err = queryPage(s, page, func(row scanner) (kind KindCount, err error) {
			err = row.Scan(&kind.Kind, &kind.Notes)
			return kind, err
		}, `SELECT n.kind, count(*) FROM notes n WHERE n.deleted_at IS NULL AND `+viewer.sees("n")+` GROUP BY n.kind ORDER BY n.kind`)
		return err
	})
	return kinds, err
}
