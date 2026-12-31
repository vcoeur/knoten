// Package exchange is what knoten and other programs give each other: the JSON of notes, lists and errors. The command line
// and the server both use these types, so that their JSON is the same. It holds no rule about notes.
package exchange

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/notes"
)

// Moment is a date in JSON: RFC 3339, UTC, always with milliseconds.
type Moment time.Time

// MarshalJSON writes the date as a text.
func (m Moment) MarshalJSON() ([]byte, error) {
	return []byte(time.Time(m).UTC().Format(`"2006-01-02T15:04:05.000Z"`)), nil
}

// UnmarshalJSON reads what MarshalJSON writes, for a device that reads an answer of the server.
func (m *Moment) UnmarshalJSON(text []byte) error {
	if string(text) == "null" {
		return nil
	}
	date, err := time.Parse(`"`+time.RFC3339Nano+`"`, string(text))
	if err != nil {
		return fmt.Errorf("a date must be written like 2006-01-02T15:04:05.000Z")
	}
	*m = Moment(date.UTC())
	return nil
}

func momentOrNil(date time.Time) *Moment {
	if date.IsZero() {
		return nil
	}
	moment := Moment(date)
	return &moment
}

// NilIfEmpty makes an empty text null in JSON.
func NilIfEmpty(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

// List is a list, or a page of one.
type List[T any] struct {
	Data  []T `json:"data"`
	Total int `json:"total"` // On all pages.
}

// ListOf describes every item of a complete list.
func ListOf[From, To any](items []From, describe func(From) To) List[To] {
	described := make([]To, 0, len(items))
	for _, item := range items {
		described = append(described, describe(item))
	}
	return List[To]{described, len(described)}
}

// PageOf describes every item of a page.
func PageOf[From, To any](found notes.PageOf[From], describe func(From) To) List[To] {
	list := ListOf(found.Items, describe)
	list.Total = found.Total
	return list
}

// Summary is a note in a list.
type Summary struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Kind    string  `json:"kind"`
	Hidden  bool    `json:"hidden"`
	Created Moment  `json:"created"`
	Updated Moment  `json:"updated"`
	Deleted *Moment `json:"deleted"`
}

// NewSummary describes a note for a list.
func NewSummary(note notes.Summary) Summary {
	return Summary{note.ID, note.Title, note.Kind, note.Hidden, Moment(note.Created), Moment(note.Updated), momentOrNil(note.Deleted)}
}

// RevisedSummary is a note without its content, and its revision.
type RevisedSummary struct {
	Summary
	Revision string `json:"revision"`
}

// NewTrash describes a page of the trash.
func NewTrash(found notes.TrashList) List[RevisedSummary] {
	list := ListOf(found.Notes, func(note notes.RevisedSummary) RevisedSummary {
		return RevisedSummary{NewSummary(note.Summary), note.RevisionID}
	})
	list.Total = found.Total
	return list
}

// OpenConflict is a note that keeps a version which sync could not merge, and the note that it is a version of.
type OpenConflict struct {
	Conflict Summary  `json:"conflict"`
	First    *Summary `json:"first"` // Nil if it was removed for good.
}

// NewOpenConflict describes a conflict.
func NewOpenConflict(open notes.OpenConflict) OpenConflict {
	described := OpenConflict{Conflict: NewSummary(open.Conflict)}
	if open.First != nil {
		first := NewSummary(*open.First)
		described.First = &first
	}
	return described
}

// Saved answers a change. It leaves out the body, which the caller has just written.
type Saved struct {
	RevisedSummary
	Changed bool `json:"changed"` // False if the note was already like that, so nothing was saved.
}

// NewSaved describes a note after a change. It had the revision before, or none if it is new.
func NewSaved(note notes.Note, before string) Saved {
	return Saved{RevisedSummary{NewSummary(note.Summary), note.RevisionID}, note.RevisionID != before}
}

// Content is what the user wrote in a note, without its title and kind.
type Content struct {
	Body       string           `json:"body"`
	Aliases    []string         `json:"aliases"`
	Properties notes.Properties `json:"properties"`
}

// Note is a note in full.
type Note struct {
	RevisedSummary
	Content
}

// NewNote describes a note in full.
func NewNote(note notes.Note) Note {
	return Note{RevisedSummary{NewSummary(note.Summary), note.RevisionID}, Content{note.Body, note.Aliases, note.Properties}}
}

// SearchResult is a note that matches a search.
type SearchResult struct {
	Summary
	Excerpt string `json:"excerpt"`
}

// NewSearchResults describes a page of a search.
func NewSearchResults(found notes.SearchResults) List[SearchResult] {
	list := ListOf(found.Results, func(match notes.SearchResult) SearchResult {
		return SearchResult{NewSummary(match.Summary), match.Excerpt}
	})
	list.Total = found.Total
	return list
}

// NewPage describes a page of notes.
func NewPage(found []notes.Summary, total int) List[Summary] {
	list := ListOf(found, NewSummary)
	list.Total = total
	return list
}

// Link is a link in a note.
type Link struct {
	Target  string   `json:"target"`
	Heading string   `json:"heading"`
	Text    string   `json:"text"`
	Note    *Summary `json:"note"` // Nil if it leads nowhere.
}

// NewLink describes a link.
func NewLink(link notes.Link) Link {
	described := Link{link.Target, link.Heading, link.Text, nil}
	if link.Note != nil {
		target := NewSummary(*link.Note)
		described.Note = &target
	}
	return described
}

// Resolved tells where a title leads.
type Resolved struct {
	Note *Summary `json:"note"` // Nil if it leads nowhere.
}

// UnresolvedLink is a link that leads to no note.
type UnresolvedLink struct {
	Target string  `json:"target"`
	From   Summary `json:"from"`
}

// NewUnresolvedLink describes a link that leads nowhere.
func NewUnresolvedLink(link notes.UnresolvedLink) UnresolvedLink {
	return UnresolvedLink{link.Target, NewSummary(link.From)}
}

// TagCount is a tag, and how many notes have it.
type TagCount struct {
	Tag   string `json:"tag"`
	Notes int    `json:"notes"`
}

// NewTagCount describes a tag.
func NewTagCount(tag notes.TagCount) TagCount { return TagCount(tag) }

// KindCount is a kind, and how many notes have it.
type KindCount struct {
	Kind  string `json:"kind"`
	Notes int    `json:"notes"`
}

// NewKindCount describes a kind.
func NewKindCount(kind notes.KindCount) KindCount { return KindCount(kind) }

// Duplicate is a group of notes with one title.
type Duplicate struct {
	Notes []Summary `json:"notes"`
}

// NewDuplicate describes a group of notes with one title.
func NewDuplicate(group []notes.Summary) Duplicate { return Duplicate{ListOf(group, NewSummary).Data} }

// Graph is the notes around a note, and the links between them.
type Graph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
	// They tell that a limit has kept notes out, or links between these notes.
	MoreNodes bool `json:"more_nodes"`
	MoreEdges bool `json:"more_edges"`
}

// GraphNode is a note in a graph.
type GraphNode struct {
	Summary
	Distance int `json:"distance"`
}

// GraphEdge leads from a note to another one, by their ids.
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// NewGraph describes a graph.
func NewGraph(graph notes.Graph) Graph {
	return Graph{
		Nodes: ListOf(graph.Nodes, func(node notes.GraphNode) GraphNode { return GraphNode{NewSummary(node.Summary), node.Distance} }).Data,
		Edges: ListOf(graph.Edges, func(edge notes.GraphEdge) GraphEdge { return GraphEdge(edge) }).Data,

		MoreNodes: graph.MoreNodes, MoreEdges: graph.MoreEdges,
	}
}

// RevisionSummary is a revision in a history.
type RevisionSummary struct {
	ID       string  `json:"id"` // Of the note, as everywhere.
	Revision string  `json:"revision"`
	Parent   *string `json:"parent"` // Nil for the first revision.
	Created  Moment  `json:"created"`
	Author   *string `json:"author"` // Nil for an agent, which is never told.
	Title    string  `json:"title"`
	Hidden   bool    `json:"hidden"`
	Deleted  bool    `json:"deleted"`
}

// NewRevisionSummary describes a revision for a history.
func NewRevisionSummary(revision notes.RevisionSummary) RevisionSummary {
	return RevisionSummary{revision.NoteID, revision.ID, NilIfEmpty(revision.ParentID), Moment(revision.Created),
		NilIfEmpty(revision.Author), revision.Title, revision.Hidden, revision.Deleted}
}

// NewHistory describes a page of a history.
func NewHistory(found notes.RevisionList) List[RevisionSummary] {
	list := ListOf(found.Revisions, NewRevisionSummary)
	list.Total = found.Total
	return list
}

// Revision is a note as it was.
type Revision struct {
	RevisionSummary
	Kind string `json:"kind"`
	Content
}

// NewRevision describes a note as it was.
func NewRevision(revision notes.Revision) Revision {
	content := revision.Content
	return Revision{NewRevisionSummary(revision.RevisionSummary), content.Kind, Content{content.Body, content.Aliases, content.Properties}}
}

// Attachment is a stored file.
type Attachment struct {
	Hash      string `json:"hash"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Link      string `json:"link"` // What to write in a note.
}

// NewAttachment describes a stored file.
func NewAttachment(file notes.Attachment) Attachment {
	return Attachment{file.Hash, file.Name, file.MediaType, file.Size, attachmentLink(file)}
}

var escapeLinkText = strings.NewReplacer(`[`, `\[`, `]`, `\]`)

func attachmentLink(file notes.Attachment) string {
	link := fmt.Sprintf("[%s](attachment:%s)", escapeLinkText.Replace(file.Name), file.Hash)
	if strings.HasPrefix(file.MediaType, "image/") {
		return "!" + link
	}
	return link
}

// Removed tells how many things were removed.
type Removed struct {
	Removed int `json:"removed"`
}

// Purged names a note that is gone.
type Purged struct {
	ID string `json:"purged_id"`
}

// Consulted tells that a note is in the list of those that the owner consulted last.
type Consulted struct {
	Consulted bool `json:"consulted"`
}

// Problem is something wrong with the database.
type Problem struct {
	NoteID     *string `json:"note_id"` // Nil if it belongs to no note.
	Detail     string  `json:"detail"`
	Repairable bool    `json:"repairable"`
}

// Health is the result of a check.
type Health struct {
	OK bool `json:"ok"`
	List[Problem]
}

// NewHealth describes the result of a check.
func NewHealth(problems []notes.Problem) Health {
	return Health{len(problems) == 0, ListOf(problems, func(problem notes.Problem) Problem {
		return Problem{NilIfEmpty(problem.NoteID), problem.Detail, problem.Repairable}
	})}
}

// Status tells what is in the database, and who is asking.
type Status struct {
	Database  string  `json:"database"`
	Encrypted bool    `json:"encrypted"`
	Notes     int     `json:"notes"`
	Trash     int     `json:"trash"`
	Inbox     int     `json:"inbox"`
	Agent     *string `json:"agent"` // Nil for the owner.
	Access    string  `json:"access"`
}

// Count fills in how many notes the viewer can see.
func (s *Status) Count(ctx context.Context, notebook *notes.Notebook, viewer notes.Viewer) error {
	onlyTotal := notes.Page{Limit: 1}
	live, err := notebook.List(ctx, viewer, notes.Filter{}, onlyTotal)
	if err != nil {
		return err
	}
	trash, err := notebook.Trash(ctx, viewer, onlyTotal)
	if err != nil {
		return err
	}
	inbox, err := notebook.List(ctx, viewer, notes.Inbox, onlyTotal)
	s.Notes, s.Trash, s.Inbox = live.Total, trash.Total, inbox.Total
	return err
}

// Limits returns the limits of notes, by name.
func Limits() map[string]int {
	return map[string]int{
		"body_bytes": notes.MaxBodySize, "body_lines": notes.MaxLines, "body_words": notes.MaxTotalWords, "body_different_words": notes.MaxWords,
		"name_bytes": notes.MaxNameSize, "title_aliases_properties_bytes": notes.MaxDetailsSize,
		"links_tags_aliases_attachments": notes.MaxEntries, "page_results": notes.MaxPageSize,
	}
}

// Session is a login of the owner.
type Session struct {
	ID      string `json:"id"`
	Login   string `json:"login"` // "password" or "link".
	Created Moment `json:"created"`
	Expires Moment `json:"expires"`
	Current bool   `json:"current"` // Of the one who asks.
}

// NewSession describes a login.
func NewSession(session access.Session, currentID string) Session {
	return Session{session.ID, session.Login, Moment(session.Created), Moment(session.Expires), session.ID == currentID}
}

// Token is a token of an agent, without its secret.
type Token struct {
	Name     string  `json:"name"`
	Access   string  `json:"access"`
	Created  Moment  `json:"created"`
	Expires  *Moment `json:"expires"`   // Nil if it has no end.
	Revoked  *Moment `json:"revoked"`   // Nil if it is not revoked.
	LastUsed *Moment `json:"last_used"` // Nil if it was never used. Only kept to the hour.
}

// NewToken describes a token.
func NewToken(token access.Token) Token {
	return Token{token.Name, token.Access.String(), Moment(token.Created), momentOrNil(token.Expires), momentOrNil(token.Revoked), momentOrNil(token.LastUsed)}
}

// CreatedToken is a new token with its secret, which is only shown once.
type CreatedToken struct {
	Token
	Secret string `json:"token"`
}

// Device is a device of the owner, without its token.
type Device struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Created  Moment  `json:"created"`
	Removed  *Moment `json:"removed"`   // Nil if it may still sync.
	LastUsed *Moment `json:"last_used"` // Nil if it was never used. Only kept to the hour.
}

// NewDevice describes a device.
func NewDevice(device access.Device) Device {
	return Device{device.ID, device.Name, Moment(device.Created), momentOrNil(device.Removed), momentOrNil(device.LastUsed)}
}

// PairingCode is a code with which one device can be paired, which is only shown once.
type PairingCode struct {
	Code    string `json:"code"`
	Expires Moment `json:"expires"`
}

// PairedDevice is what a new device gets for its code. The token is only shown once.
type PairedDevice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Token    string `json:"token"`
	ServerID string `json:"server_id"`
}

// Candidate is a note that the caller may have meant.
type Candidate struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// NewCandidate describes a note that the caller may have meant.
func NewCandidate(note notes.Summary) Candidate { return Candidate{note.ID, note.Title} }
