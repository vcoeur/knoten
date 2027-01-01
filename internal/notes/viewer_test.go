package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

// example names what the calls below ask about. The hidden things exist in one of two databases only.
type example struct {
	visible, trashed, linking Note
	visibleFile               string
	hidden, hiddenInTrash     Note
	hiddenFile                string
	source                    Note // Its only literature note is hidden.
}

const hiddenContent = "content of a file that only a hidden note has"

type step struct {
	method string
	call   func(context.Context, *Notebook, Viewer, example) (any, error)
}

// steps calls every method of Notebook, about visible and hidden things. TestEveryExportedCallIsCovered fails if one is
// missing here. They run in this order, each on what the ones before it left.
var steps = []step{
	{"Get", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Get(ctx, v, e.visible.ID)
	}},
	{"Get", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Get(ctx, v, e.hidden.ID)
	}},
	{"Get", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Get(ctx, v, e.hiddenInTrash.ID)
	}},
	{"Resolve", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Resolve(ctx, v, "secret PLAN")
	}},
	{"Resolve", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Resolve(ctx, v, "shared alias")
	}},
	{"ResolveTrashed", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.ResolveTrashed(ctx, v, "hidden in TRASH")
	}},
	{"ResolveTrashed", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.ResolveTrashed(ctx, v, "trashed")
	}},
	{"CloseTitles", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.CloseTitles(ctx, v, "secret plans")
	}},
	{"EqualTitles", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { return n.EqualTitles(ctx, v) }},
	{"List", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.List(ctx, v, Filter{}, Page{Limit: 2})
	}},
	{"List", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.List(ctx, v, Filter{Tag: "secret"}, Page{})
	}},
	{"List", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.List(ctx, v, Filter{Kind: KindEntity}, Page{})
	}},
	{"ListByCreation", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.ListByCreation(ctx, v, Filter{}, Page{Limit: 2})
	}},
	{"ListByCreation", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.ListByCreation(ctx, v, Filter{Tag: "secret"}, Page{})
	}},
	{"Trash", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Trash(ctx, v, Page{})
	}},
	{"Consult", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.Consult(ctx, v, e.visible.ID)
	}},
	{"Consult", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.Consult(ctx, v, e.hidden.ID)
	}},
	{"Consulted", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Consulted(ctx, v, Page{})
	}},
	{"OpenConflicts", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.OpenConflicts(ctx, v, "", Page{})
	}},
	{"OpenConflicts", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.OpenConflicts(ctx, v, e.visible.ID, Page{})
	}},
	{"Search", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Search(ctx, v, "alpha", Filter{}, Page{Limit: 3})
	}},
	{"Search", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Search(ctx, v, "alpha beta", Filter{Tag: "common"}, Page{})
	}},
	{"Search", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Search(ctx, v, "secret", Filter{}, Page{})
	}},
	{"Links", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Links(ctx, v, e.linking.ID)
	}},
	{"Links", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Links(ctx, v, e.hidden.ID)
	}},
	{"Backlinks", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Backlinks(ctx, v, e.visible.ID, WholeList)
	}},
	{"Backlinks", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Backlinks(ctx, v, e.hidden.ID, WholeList)
	}},
	{"UnresolvedLinks", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.UnresolvedLinks(ctx, v, WholeList)
	}},
	{"Size", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Size(ctx, v, e.visible.ID)
	}},
	{"Size", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Size(ctx, v, e.hidden.ID)
	}},
	{"RevisionSize", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.RevisionSize(ctx, v, e.visible.RevisionID)
	}},
	{"RevisionSize", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.RevisionSize(ctx, v, e.hidden.RevisionID)
	}},
	{"Graph", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Graph(ctx, v, e.linking.ID, 3, BothDirections)
	}},
	{"Graph", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Graph(ctx, v, e.hidden.ID, 1, OutOfNotes)
	}},
	{"Kinds", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Kinds(ctx, v, WholeList)
	}},
	{"Tags", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Tags(ctx, v, WholeList)
	}},

	// Filters by properties. Does a hidden note have this value, or does a link lead to one?
	filteredList(Filter{Type: "thing"}),
	filteredList(Filter{Type: "person"}),
	filteredList(havingPlan("Open plan")),
	filteredList(havingPlan("Secret plan")),
	filteredList(havingPlan("Shared alias")),
	filteredList(havingPlan("Secret alias")),
	filteredList(havingPlan("Secret alias", "Open plan")),
	filteredSearch(Filter{Type: "person"}),
	filteredSearch(havingPlan("Shared alias")),
	filteredSearch(havingPlan("Secret alias")),
	{"ListByCreation", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.ListByCreation(ctx, v, havingPlan("Secret alias"), Page{})
	}},

	{"Misfits", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // For the owner, its source exists.
		return n.Misfits(ctx, v, Page{})
	}},
	{"NewMisfits", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		schema, _, err := schemaWithout(ctx, n, v, "thing")
		if err != nil {
			return nil, err
		}
		schema.Types["web"] = TypeRule{Kind: KindSource, Requires: []string{"date"}}
		schema.Properties["plans"] = PropertyRule{Form: FormLink, Several: true, To: &Destination{Kind: KindSource}}
		return n.NewMisfits(ctx, v, schema, Page{})
	}},
	{"CountBySchema", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.CountBySchema(ctx, v)
	}},
	{"Revisions", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Revisions(ctx, v, e.visible.ID, Page{Limit: 2})
	}},
	{"Revisions", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Revisions(ctx, v, e.hidden.ID, Page{})
	}},
	{"Revision", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Revision(ctx, v, e.visible.RevisionID)
	}},
	{"Revision", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Revision(ctx, v, e.hidden.RevisionID)
	}},
	{"Attachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Attachment(ctx, v, e.visibleFile)
	}},
	{"Attachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Attachment(ctx, v, e.hiddenFile)
	}},
	{"ReadAttachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		var content bytes.Buffer
		found, err := n.ReadAttachment(ctx, v, e.visibleFile, &content)
		return []any{found, content.String()}, err
	}},
	{"ReadAttachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		var content bytes.Buffer
		found, err := n.ReadAttachment(ctx, v, e.hiddenFile, &content)
		return []any{found, content.String()}, err
	}},

	// Sync is only for the owner's devices.
	{"Changes", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Changes(ctx, v, Position{}, Position{}, MaxPageSize)
	}},
	{"RevisionsAfter", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.RevisionsAfter(ctx, v, e.hidden.ID, nil, "", Position{}, 1<<20)
	}},
	{"Unsent", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Unsent(ctx, v, true, 0, MaxPageSize)
	}},
	{"Unsynced", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Unsynced(ctx, v, 10)
	}},
	{"SyncState", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.SyncState(ctx, v)
	}},
	{"TakeChanges", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.TakeChanges(ctx, v, Position{}, ChangeList{Notes: []ChangedNote{{e.hidden.ID, e.hidden.RevisionID, 1}},
			Last: Position{1, "0123456789abcdef"}, Newest: Position{1, "0123456789abcdef"}})
	}},
	{"Wanted", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Wanted(ctx, v, 0, MaxPageSize)
	}},
	{"SetProblem", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.SetProblem(ctx, v, WantedNote{NoteID: e.hidden.ID}, ErrNotFound, Position{1, "0123456789abcdef"})
	}},
	{"SetSendProblem", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.SetSendProblem(ctx, v, e.hidden.ID, ErrNotFound)
	}},
	{"Receive", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Receive(ctx, v, "laptop", []SharedRevision{{NoteID: e.hidden.ID}}, Position{})
	}},
	{"Accept", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Accept(ctx, v, "laptop", e.hidden.ID, e.hidden.RevisionID, Position{})
	}},
	{"Merge", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Merge(ctx, v, WantedNote{NoteID: e.hidden.ID}, e.hidden.RevisionID, "laptop", Position{})
	}},
	{"Confirm", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.Confirm(ctx, v, e.hidden.ID, e.hidden.RevisionID, Position{})
	}},
	{"CompareAll", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.CompareAll(ctx, v)
	}},
	{"SharedFile", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.SharedFile(ctx, v, e.hiddenFile)
	}},
	{"MissingFiles", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.MissingFiles(ctx, v, []string{e.hiddenFile})
	}},
	{"WantedFiles", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.WantedFiles(ctx, v, "", MaxPageSize)
	}},
	{"FilesToSend", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.FilesToSend(ctx, v, 0, "", MaxPageSize)
	}},
	{"ReceiveFile", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.ReceiveFile(ctx, v, SharedFile{Attachment: Attachment{e.hiddenFile, "mine.txt", "text/plain", int64(len(hiddenContent))}}, strings.NewReader(hiddenContent))
	}},

	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Edit(ctx, v, e.hidden.ID, e.hidden.RevisionID, Change{Body: pointer("taken over")})
	}},
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Edit(ctx, v, e.hidden.ID, "old", Change{Body: pointer("taken over")})
	}},
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Is that file here?
		return n.Edit(ctx, v, e.visible.ID, e.visible.RevisionID, Change{Body: pointer("attachment:" + e.hiddenFile)})
	}},
	{"Attachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Has the edit opened it?
		return n.Attachment(ctx, v, e.hiddenFile)
	}},
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Edit(ctx, v, e.hidden.ID, e.hidden.RevisionID, Change{Hidden: pointer(false)})
	}},
	{"Append", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Append(ctx, v, e.hidden.ID, "x")
	}},
	{"Append", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Append(ctx, v, e.linking.ID, "more alpha")
	}},
	{"Delete", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Delete(ctx, v, e.hidden.ID, e.hidden.RevisionID)
	}},
	{"Restore", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Restore(ctx, v, e.hiddenInTrash.ID, e.hiddenInTrash.RevisionID, "")
	}},
	{"Revert", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Revert(ctx, v, e.hidden.ID, e.hidden.RevisionID, e.hidden.RevisionID)
	}},
	{"Revert", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Revert(ctx, v, e.visible.ID, e.visible.RevisionID, e.hidden.RevisionID)
	}},
	{"Import", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Import(ctx, v, Imported{ID: "00000000-0000-4000-8000-000000000001", Created: time.UnixMilli(1), Updated: time.UnixMilli(2),
			Content: Content{Title: "Secret plan"}})
	}},
	{"CheckImport", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.CheckImport(ctx, v, Imported{ID: e.hidden.ID, Created: time.UnixMilli(1), Updated: time.UnixMilli(2), Content: Content{Title: "Secret plan"}})
	}},
	{"Purge", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return nil, n.Purge(ctx, v, e.hiddenInTrash.ID, e.hiddenInTrash.RevisionID)
	}},
	{"RemoveUnusedAttachments", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.RemoveUnusedAttachments(ctx, v, time.UnixMilli(1<<50))
	}},
	{"Check", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { return n.Check(ctx, v) }},
	{"Repair", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { return nil, n.Repair(ctx, v) }},

	// The agent takes the titles and the file of hidden notes without noticing.
	{"Restore", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Its title is now that of a hidden note.
		return n.Restore(ctx, v, e.trashed.ID, e.trashed.RevisionID, "")
	}},
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Edit(ctx, v, e.visible.ID, e.visible.RevisionID, Change{Title: pointer("Hidden twin")})
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Create(ctx, v, Content{Title: "Secret plan", Body: "alpha attachment:" + e.hiddenFile}, false)
	}},
	{"Capture", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Capture(ctx, v, "Secret plan", "alpha")
	}},
	{"AddAttachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.AddAttachment(ctx, v, "mine.txt", "text/plain", strings.NewReader(hiddenContent))
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Create(ctx, v, Content{Title: "Secret plan", Body: "alpha attachment:" + e.hiddenFile}, false)
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Create(ctx, v, Content{Title: "secret plan"}, false)
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Create(ctx, v, Content{Title: "New"}, true)
	}},
	{"Resolve", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Resolve(ctx, v, "Secret plan")
	}},
	{"Attachment", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Attachment(ctx, v, e.hiddenFile)
	}},
	{"EqualTitles", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { return n.EqualTitles(ctx, v) }},
	{"Search", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Search(ctx, v, "alpha", Filter{}, Page{})
	}},
	{"Links", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Links(ctx, v, e.linking.ID)
	}},
	filteredList(havingPlan("Secret plan")), // Now an agent sees a note with this title.

	// The rules of the schema.
	{"Schema", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		schema, revisionID, err := n.Schema(ctx, v)
		return []any{schema, revisionID}, err
	}},
	{"SchemaRevisions", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.SchemaRevisions(ctx, v, Page{})
	}},
	{"SchemaRevision", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		revision, schema, err := n.SchemaRevision(ctx, v, startSchemaRevision)
		return []any{revision, schema}, err
	}},
	{"SchemaRevision", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Is there such a revision of a note?
		revision, schema, err := n.SchemaRevision(ctx, v, e.hidden.RevisionID)
		return []any{revision, schema}, err
	}},
	{"CheckSchema", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Does a note have this type?
		schema, _, err := schemaWithout(ctx, n, v, "thing")
		if err != nil {
			return nil, err
		}
		problems, _, err := n.CheckSchema(ctx, v, schema)
		return problems, err
	}},
	{"SaveSchema", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		schema, revisionID, err := schemaWithout(ctx, n, v, "thing")
		if err != nil {
			return nil, err
		}
		return n.SaveSchema(ctx, v, revisionID, schema)
	}},
	{"MisfitImports", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.MisfitImports(ctx, v, []Imported{{ID: "00000000-0000-4000-8000-000000000002", Content: linkingTo(KindLiterature, "source", "Secret source")}})
	}},
	{"Today", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, isNew, err := n.Today(ctx, v, hiddenDay)
		return []any{note, isNew}, err
	}},
	{"Today", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, isNew, err := n.Today(ctx, v, hiddenDay)
		return []any{note, isNew}, err
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Is there such a source?
		return n.Create(ctx, v, linkingTo(KindLiterature, "source", "Secret source"), false)
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Or a note of another kind?
		return n.Create(ctx, v, linkingTo(KindLiterature, "source", "Secret thing"), false)
	}},
	{"Create", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Or of another type?
		return n.Create(ctx, v, linkingTo(KindEntity, "authors", "Secret thing"), false)
	}},
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, err := n.Get(ctx, v, e.linking.ID)
		if err != nil {
			return nil, err
		}
		content := linkingTo(KindEntity, "authors", "Secret source")
		return n.Edit(ctx, v, note.ID, note.RevisionID, Change{Kind: &content.Kind, Properties: &content.Properties})
	}},
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { // Has the source literature notes?
		return n.Edit(ctx, v, e.source.ID, e.source.RevisionID, Change{Kind: pointer(KindInbox)})
	}},
	{"Revert", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, err := n.Get(ctx, v, e.source.ID)
		if err != nil {
			return nil, err
		}
		return n.Revert(ctx, v, note.ID, note.RevisionID, e.source.RevisionID)
	}},
	{"Delete", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, err := n.Get(ctx, v, e.source.ID)
		if err != nil {
			return nil, err
		}
		return n.Delete(ctx, v, note.ID, note.RevisionID)
	}},
	{"Misfits", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Misfits(ctx, v, Page{})
	}},
	{"RenameType", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		_, revisionID, err := n.Schema(ctx, v)
		if err != nil {
			return nil, err
		}
		_, notes, err := n.RenameType(ctx, v, revisionID, "thing", "object")
		return notes, err
	}},
	{"RenameProperty", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		_, revisionID, err := n.Schema(ctx, v)
		if err != nil {
			return nil, err
		}
		_, notes, err := n.RenameProperty(ctx, v, revisionID, "authors", "writers")
		return notes, err
	}},
	{"PlanConversion", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.PlanConversion(ctx, v)
	}},
	{"Convert", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) { return n.Convert(ctx, v) }},

	// Last, because for the owner they can make what has the id of the hidden note or of its revision. Is this id taken?
	{"Edit", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, err := n.Get(ctx, v, e.linking.ID)
		if err != nil {
			return nil, err
		}
		return n.Edit(ctx, v, note.ID, note.RevisionID, Change{RevisionID: &e.hidden.RevisionID})
	}},
	{"CaptureAs", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		note, isNew, err := n.CaptureAs(ctx, v, e.hidden.ID, "alpha", "alpha")
		return []any{note, isNew}, err
	}},
}

func filteredList(filter Filter) step {
	return step{"List", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.List(ctx, v, filter, Page{})
	}}
}

func filteredSearch(filter Filter) step {
	return step{"Search", func(ctx context.Context, n *Notebook, v Viewer, e example) (any, error) {
		return n.Search(ctx, v, "alpha", filter, Page{})
	}}
}

func havingPlan(titles ...string) (filter Filter) {
	for _, title := range titles {
		filter.Properties = append(filter.Properties, PropertyFilter{"plans", title})
	}
	return filter
}

var hiddenDay = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)

// linkingTo is a note with one link in a property. An entity of the type topic needs nothing else.
func linkingTo(kind, property, title string) Content {
	properties, err := Properties{}.With(map[string]json.RawMessage{property: jsonText("[[" + title + "]]")}, nil)
	if err == nil && kind == KindEntity {
		properties, err = properties.With(map[string]json.RawMessage{propertyType: jsonText("topic")}, nil)
	}
	if err != nil {
		panic(err)
	}
	return Content{Title: "To " + title, Kind: kind, Properties: properties}
}

func schemaWithout(ctx context.Context, n *Notebook, v Viewer, typeName string) (Schema, string, error) {
	schema, revisionID, err := n.Schema(ctx, v)
	delete(schema.Types, typeName)
	return schema, revisionID, err
}

// Functions and methods that need no viewer, because they give access to no notes by themselves.
var withoutNotes = map[string]bool{
	"New": true, "Owner": true, "Access.String": true, "AccessNamed": true, "Agent": true, "IsAgentName": true, "Viewer.RequireOwner": true, "CheckObject": true, "ParseProperties": true, "Shorten": true, "WebAddressSubject": true, "LooksLikeWebAddress": true, "Properties.With": true, "Properties.WithOldKind": true, "Properties.String": true, "Properties.LinkTargets": true, "Properties.MarshalJSON": true,
	"Properties.UnmarshalJSON": true, "Note.InTrash": true, "ConflictError.Error": true, "ConflictError.Unwrap": true,
	"TitleTakenError.Error": true, "TitleTakenError.Unwrap": true, "BrokenRulesError.Error": true, "BrokenRulesError.Unwrap": true, "BrokenRule.String": true, "BrokenRule.Brief": true,
	"FixedProperties": true, "Schema.Property": true, "Schema.Suggested": true, "RequiredOfKind": true,
}

func TestEveryExportedCallIsCovered(t *testing.T) {
	covered := map[string]bool{}
	for _, step := range steps {
		covered["Notebook."+step.method] = true
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			function, isFunction := declaration.(*ast.FuncDecl)
			if !isFunction || !function.Name.IsExported() {
				continue
			}
			full := function.Name.Name
			if function.Recv != nil {
				receiver := function.Recv.List[0].Type
				if star, isPointer := receiver.(*ast.StarExpr); isPointer {
					receiver = star.X
				}
				if !receiver.(*ast.Ident).IsExported() {
					continue
				}
				full = receiver.(*ast.Ident).Name + "." + full
			}
			found++
			if !covered[full] && !withoutNotes[full] {
				t.Errorf("%s is exported, but no test proves that it keeps hidden notes from agents: add it to steps", full)
			}
		}
	}
	if methods := reflect.TypeFor[*Notebook]().NumMethod(); found < methods {
		t.Errorf("found %d exported functions, but Notebook alone has %d methods", found, methods)
	}
}

// twoNotebooks returns the same notes twice. Only the second one has hidden notes and files as well.
func twoNotebooks(t *testing.T) (without, with *Notebook, e example) {
	t.Helper()
	folder, key := t.TempDir(), store.GenerateKey()
	clock := func() time.Time { return time.UnixMilli(1_800_000_000_000) }
	without = openNotebook(t, filepath.Join(folder, "without.db"), key, store.Create)
	without.now = clock
	addFile := func(notebook *Notebook, name, content string) string {
		added, err := notebook.AddAttachment(t.Context(), Owner(), name, "", strings.NewReader(content))
		return must(t, added, err).Hash
	}
	e.visibleFile = addFile(without, "open.txt", "content of an open file")
	e.visible = createAs(t, without, Owner(), Content{Title: "Open plan", Aliases: []string{"Shared alias"},
		Body: "alpha beta #common attachment:" + e.visibleFile}, false)
	properties, err := ParseProperties([]byte(`{"plans": ["[[Open plan]]", "[[Secret plan]]", "[[Hidden twin]]"]}`))
	must(t, properties, err)
	e.linking = createAs(t, without, Owner(), Content{Title: "Linking", Properties: properties,
		Body: "[[Open plan]] [[Secret plan]] [[Shared alias]] [[Hidden twin]] alpha #common"}, false)
	for number := range 4 {
		createNote(t, without, fmt.Sprint("Filler ", number), strings.Repeat("alpha ", number)+strings.Repeat("gamma ", number*number*3))
	}
	e.source = createAs(t, without, Owner(), Content{Title: "Open source", Kind: KindSource, Properties: propertiesOf(t, `{"type":"web","url":"https://example.org"}`)}, false)
	orphan := linkingTo(KindLiterature, "source", "Secret source")
	orphan.Title = "Old literature"
	imported, err := without.Import(t.Context(), Owner(), Imported{ID: "00000000-0000-4000-8000-000000000003", Created: time.UnixMilli(1), Updated: time.UnixMilli(2), Content: orphan})
	must(t, imported, err)
	e.trashed = deleteNote(t, without, createNote(t, without, "Trashed", "alpha").ID)

	copied := filepath.Join(folder, "with.db")
	if err := without.store.Backup(t.Context(), copied); err != nil {
		t.Fatal(err)
	}
	with = openNotebook(t, copied, key, store.Open)
	with.now = clock
	e.hiddenFile = addFile(with, "secret.pdf", hiddenContent)
	addFile(with, "unused.txt", "content that no note refers to")
	ofPerson, err := properties.With(map[string]json.RawMessage{propertyType: jsonText("person")}, nil)
	e.hidden = createAs(t, with, Owner(), Content{Title: "Secret plan", Kind: KindEntity, Aliases: []string{"Shared alias", "Secret alias"}, Properties: must(t, ofPerson, err),
		Body: "alpha beta secret #secret #common [[Open plan]] [[Nowhere]] attachment:" + e.hiddenFile}, true)
	createAs(t, with, Owner(), Content{Title: "Hidden twin"}, true)
	createAs(t, with, Owner(), Content{Title: "Secret source", Kind: KindSource, Properties: e.source.Properties}, true)
	createAs(t, with, Owner(), Content{Title: "Secret thing", Kind: KindEntity, Properties: propertiesOf(t, `{"type":"thing"}`)}, true)
	createAs(t, with, Owner(), Content{Title: hiddenDay.Format(time.DateOnly), Body: "secret"}, true)
	createAs(t, with, Owner(), linkingTo(KindLiterature, "source", "Open source"), true)
	createAs(t, with, Owner(), Content{Title: "Trashed"}, true)
	createConflictNote(t, with, e.visible.ID, Content{Title: "Open plan (conflict, 2026-12-26, laptop)", Body: "alpha #common"}, true)
	for number := range 12 { // Enough to change what is a rare word and a long note.
		createAs(t, with, Owner(), Content{Title: fmt.Sprint("Hidden filler ", number), Body: strings.Repeat("alpha gamma ", 200)}, true)
	}
	e.hiddenInTrash = deleteNote(t, with, createAs(t, with, Owner(), Content{Title: "Hidden in trash"}, true).ID)
	return without, with, e
}

var identifier = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f-]{27}|\b[A-Z2-7]{26}\b`)

// answer writes everything that a call returned. The ids that the call made are random, so they are replaced.
func answer(t *testing.T, notebook *Notebook, viewer Viewer, asked step, e example, known string) string {
	t.Helper()
	result, err := asked.call(t.Context(), notebook, viewer, e)
	encoded, encodeErr := json.MarshalIndent(result, "", " ")
	if encodeErr != nil {
		t.Fatal(encodeErr)
	}
	return identifier.ReplaceAllStringFunc(fmt.Sprintf("%s\nerror: %v", encoded, err), func(id string) string {
		if strings.Contains(known, id) {
			return id
		}
		return "(new)"
	})
}

func TestAgentsNeverLearnOfHiddenNotes(t *testing.T) {
	for _, access := range []Access{ReadAccess, AppendAccess, WriteAccess} {
		without, with, e := twoNotebooks(t)
		known := fmt.Sprintf("%+v", e)
		started := without.now()
		for position, asked := range steps {
			// Notes with equal dates are ordered by their ids, which are random.
			clock := func() time.Time { return started.Add(time.Duration(position+1) * time.Second) }
			without.now, with.now = clock, clock
			want := answer(t, without, Agent("robot", access), asked, e, known)
			got := answer(t, with, Agent("robot", access), asked, e, known)
			if got != want {
				t.Errorf("access %d, step %d, %s: with hidden notes:\n%s\nwithout:\n%s", access, position, asked.method, got, want)
			}
		}
		if note, err := with.Get(t.Context(), Owner(), e.hidden.ID); !reflect.DeepEqual(must(t, note, err), e.hidden) {
			t.Errorf("access %d: an agent changed a hidden note", access)
		}
		requireHealthy(t, without)
		requireHealthy(t, with)
	}
}

// Proves that the comparison above can fail: the owner's answers do differ.
func TestOwnersSeeHiddenNotes(t *testing.T) {
	without, with, e := twoNotebooks(t)
	known := fmt.Sprintf("%+v", e)
	differs := map[string]bool{}
	for _, asked := range steps {
		if answer(t, without, Owner(), asked, e, known) != answer(t, with, Owner(), asked, e, known) {
			differs[asked.method] = true
		}
	}
	// TestAgentTakesTheTitleOfAHiddenNote covers EqualTitles: the owner cannot make two notes with one title here.
	same := []string{"Check", "Repair", "AddAttachment", "EqualTitles", "CheckImport", "Capture", "Schema", "SchemaRevisions", "SchemaRevision",
		"SyncState", "TakeChanges", "Wanted", "SetProblem", "SetSendProblem", "Receive", "Confirm", "CompareAll", "WantedFiles"}
	for _, asked := range steps {
		if !differs[asked.method] && !slices.Contains(same, asked.method) {
			t.Errorf("%s: the owner's answers do not depend on the hidden notes, so the test for agents proves nothing", asked.method)
		}
	}
}

func TestNothingWorksWithoutAViewer(t *testing.T) {
	_, notebook, e := twoNotebooks(t)
	for _, viewer := range []Viewer{{}, Agent("robot", 0), Agent("robot", 99), Agent("", WriteAccess), Agent("two\nlines", WriteAccess)} {
		for _, asked := range steps {
			result, err := asked.call(t.Context(), notebook, viewer, e)
			requireError(t, asked.method, err, ErrNoViewer)
			encoded, _ := json.Marshal(result)
			for _, content := range []string{"plan", "alpha", "content of"} {
				if strings.Contains(string(encoded), content) {
					t.Errorf("%s returned %s", asked.method, encoded)
				}
			}
		}
	}
}

func TestAccessLevels(t *testing.T) {
	_, notebook, e := twoNotebooks(t)
	needs := map[string]role{"Consult": owner, "Consulted": owner, "Append": agentAppending, "Create": agentAppending, "Capture": agentAppending, "AddAttachment": agentAppending,
		"Edit": agentWriting, "Delete": agentWriting, "Restore": agentWriting, "Revert": agentWriting,
		"OpenConflicts": owner, "SchemaRevisions": owner, "SchemaRevision": owner, "Purge": owner, "RemoveUnusedAttachments": owner, "Check": owner, "Repair": owner, "Import": owner, "CheckImport": owner, "MisfitImports": owner, "SaveSchema": owner, "RenameType": owner, "RenameProperty": owner, "PlanConversion": owner, "Convert": owner, "Today": agentAppending, "CaptureAs": owner, "Changes": owner, "RevisionsAfter": owner, "Unsent": owner, "SyncState": owner, "TakeChanges": owner, "Wanted": owner, "SetProblem": owner, "SetSendProblem": owner, "Receive": owner,
		"Accept": owner, "Merge": owner, "Confirm": owner, "CompareAll": owner,
		"SharedFile": owner, "MissingFiles": owner, "WantedFiles": owner, "FilesToSend": owner, "ReceiveFile": owner}
	for _, access := range []Access{ReadAccess, AppendAccess, WriteAccess} {
		viewer := Agent("robot", access)
		for _, asked := range steps {
			_, err := asked.call(t.Context(), notebook, viewer, e)
			if viewer.role < needs[asked.method] {
				requireError(t, fmt.Sprint(asked.method, " with access ", access), err, ErrForbidden)
			}
		}
		_, err := notebook.Edit(t.Context(), viewer, e.linking.ID, e.linking.RevisionID, Change{Hidden: pointer(true)})
		requireError(t, "hiding a note", err, ErrForbidden)
		_, err = notebook.Create(t.Context(), viewer, Content{Title: "New"}, true)
		requireError(t, "creating a hidden note", err, ErrForbidden)
	}
}

// What happened while a note was hidden stays the owner's when the note is shown again.
func TestHiddenHistory(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	file, err := notebook.AddAttachment(t.Context(), agent, "a.txt", "", strings.NewReader("content"))
	must(t, file, err)
	note := createAs(t, notebook, agent, Content{Title: "Diary", Body: "before attachment:" + file.Hash}, false)
	hidden := edit(t, notebook, note.ID, Change{Hidden: pointer(true)})
	_, err = notebook.Get(t.Context(), agent, note.ID)
	requireError(t, "a note hidden by now", err, ErrNotFound)
	_, err = notebook.Edit(t.Context(), agent, note.ID, note.RevisionID, Change{Body: pointer("x")})
	requireError(t, "editing a note hidden by now", err, ErrNotFound)
	_, err = notebook.Attachment(t.Context(), agent, file.Hash)
	requireError(t, "the attachment of a note hidden by now", err, ErrNotFound)

	secretFile, err := notebook.AddAttachment(t.Context(), Owner(), "b.txt", "", strings.NewReader("secret"))
	must(t, secretFile, err)
	secret := edit(t, notebook, note.ID, Change{Body: pointer("secret attachment:" + secretFile.Hash)})
	edit(t, notebook, note.ID, Change{Body: pointer("after")})
	shown := edit(t, notebook, note.ID, Change{Hidden: pointer(false)})

	history := historyOf(t, notebook, agent, note.ID)
	if len(history) != 2 || history[0].ID != shown.RevisionID || history[0].ParentID != note.RevisionID ||
		history[1].ID != note.RevisionID || history[1].ParentID != "" {
		t.Errorf("an agent sees this history: %+v", history)
	}
	for position := range history { // The parent is on the next page.
		page, err := notebook.Revisions(t.Context(), agent, note.ID, Page{Offset: position, Limit: 1})
		if must(t, page, err); page.Total != 2 || len(page.Revisions) != 1 || page.Revisions[0] != history[position] {
			t.Errorf("page %d of the history is %+v", position+1, page)
		}
	}
	if one, err := notebook.Revision(t.Context(), agent, shown.RevisionID); must(t, one, err).ParentID != note.RevisionID {
		t.Errorf("an agent sees parent %s", one.ParentID)
	}
	for _, id := range []string{hidden.RevisionID, secret.RevisionID} {
		_, err := notebook.Revision(t.Context(), agent, id)
		requireError(t, "a revision made while hidden", err, ErrNotFound)
		_, err = notebook.Revert(t.Context(), agent, note.ID, shown.RevisionID, id)
		requireError(t, "bringing back a revision made while hidden", err, ErrNotFound)
	}
	_, err = notebook.Attachment(t.Context(), agent, secretFile.Hash)
	requireError(t, "an attachment of the hidden time", err, ErrNotFound)
	if _, err := notebook.Attachment(t.Context(), agent, file.Hash); err != nil {
		t.Errorf("an attachment of a visible revision: %v", err)
	}
	if owned := historyOf(t, notebook, Owner(), note.ID); len(owned) != 5 {
		t.Errorf("the owner sees %d revisions, want 5", len(owned))
	}

	// Bringing back an old revision never shows a hidden note.
	hidden = edit(t, notebook, note.ID, Change{Hidden: pointer(true)})
	reverted, err := notebook.Revert(t.Context(), Owner(), note.ID, hidden.RevisionID, note.RevisionID)
	if !must(t, reverted, err).Hidden || reverted.Body != note.Body {
		t.Errorf("got %+v", reverted)
	}
	requireHealthy(t, notebook)
}

// An agent that takes the title of a hidden note is not told. The owner's links keep leading to the hidden note, and the
// owner can list the notes that share a title.
func TestAgentTakesTheTitleOfAHiddenNote(t *testing.T) {
	notebook := newNotebook(t)
	clock := time.UnixMilli(1_800_000_000_000)
	notebook.now = func() time.Time { return clock }
	agent := Agent("robot", WriteAccess)
	// Usually the id also tells which note is older. An imported one can have any id.
	older, err := notebook.Import(t.Context(), Owner(), Imported{ID: "ffffffff-0000-4000-8000-000000000000", Created: time.UnixMilli(1),
		Updated: clock, Content: Content{Title: "Other"}})
	must(t, older, err)
	taken := createAs(t, notebook, agent, Content{Title: "Draft"}, false)
	clock = clock.Add(time.Hour)
	hidden := createAs(t, notebook, Owner(), Content{Title: "Budget"}, true)
	createNote(t, notebook, "Links", "[[Budget]]")
	taken, err = notebook.Edit(t.Context(), agent, taken.ID, taken.RevisionID, Change{Title: pointer("budget")})
	must(t, taken, err)
	leadsTo := func(viewer Viewer, want string) {
		t.Helper()
		if found, err := notebook.Resolve(t.Context(), viewer, "Budget"); must(t, found, err).ID != want {
			t.Errorf("%+v: the title leads to %+v", viewer, found)
		}
	}
	equal := func(viewer Viewer) (ids [][]string) {
		t.Helper()
		groups, err := notebook.EqualTitles(t.Context(), viewer)
		for _, group := range must(t, groups, err) {
			ids = append(ids, []string{})
			for _, note := range group {
				ids[len(ids)-1] = append(ids[len(ids)-1], note.ID)
			}
		}
		return ids
	}
	leadsTo(Owner(), hidden.ID)
	leadsTo(agent, taken.ID)
	if got := equal(Owner()); !reflect.DeepEqual(got, [][]string{{hidden.ID, taken.ID}}) {
		t.Errorf("the owner sees these equal titles: %v", got)
	}
	if got := equal(agent); len(got) != 0 {
		t.Errorf("an agent sees these equal titles: %v", got)
	}

	_, err = notebook.Create(t.Context(), Owner(), Content{Title: "BUDGET"}, false)
	requireError(t, "a third note", err, ErrTitleTaken)
	_, err = notebook.Edit(t.Context(), Owner(), older.ID, older.RevisionID, Change{Title: pointer("BUDGET")})
	requireError(t, "renaming to an equal title", err, ErrTitleTaken)
	_, err = notebook.Import(t.Context(), Owner(), Imported{ID: older.ID[:35] + "1", Created: clock, Updated: clock, Content: Content{Title: "BUDGET"}})
	requireError(t, "importing an equal title", err, ErrTitleTaken)
	edit(t, notebook, taken.ID, Change{Body: pointer("still editable")})

	// The owner may show the hidden note. The older note wins from then on, for everyone.
	edit(t, notebook, hidden.ID, Change{Hidden: pointer(false)})
	leadsTo(Owner(), taken.ID)
	leadsTo(agent, taken.ID)
	executeSQL(t, notebook, `UPDATE notes SET title = 'Budget', title_key = 'budget' WHERE id = ?`, older.ID) // As sync could do.
	leadsTo(Owner(), older.ID)
	if got := equal(agent); len(got) != 1 || len(got[0]) != 3 || got[0][0] != older.ID {
		t.Errorf("an agent sees these equal titles: %v", got)
	}
}

// The rule is that agents are never told who made a revision.
func TestAuthors(t *testing.T) {
	notebook := newNotebook(t)
	scribe, helper := Agent("scribe", WriteAccess), Agent("helper é", AppendAccess)
	note := createAs(t, notebook, scribe, Content{Title: "Log"}, false)
	_, err := notebook.Append(t.Context(), helper, note.ID, "x")
	must(t, note, err)
	last := edit(t, notebook, note.ID, Change{Body: pointer("y")})
	imported, err := notebook.Import(t.Context(), Owner(), Imported{ID: "00000000-0000-4000-8000-000000000001", Created: time.UnixMilli(1),
		Updated: time.UnixMilli(2), Content: Content{Title: "Imported"}})
	must(t, imported, err)
	for viewer, want := range map[Viewer][]string{
		Owner(): {"import", "owner", "agent:helper é", "agent:scribe"}, scribe: {"", "", "", ""}, helper: {"", "", "", ""},
	} {
		got := []string{}
		for _, id := range []string{imported.ID, note.ID} {
			for _, revision := range historyOf(t, notebook, viewer, id) {
				got = append(got, revision.Author)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%+v sees the authors %q, want %q", viewer, got, want)
		}
	}
	one, err := notebook.Revision(t.Context(), helper, last.RevisionID)
	ownOne, ownErr := notebook.Revision(t.Context(), Owner(), last.RevisionID)
	if must(t, one, err).Author != "" || must(t, ownOne, ownErr).Author != "owner" {
		t.Errorf("the agent sees author %q and the owner %q", one.Author, ownOne.Author)
	}
	requireHealthy(t, notebook)
}
