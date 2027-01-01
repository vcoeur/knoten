package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

func readSchema(q *request) (any, error) {
	schema, revisionID, err := q.notes().Schema(q.Context(), q.visitor.viewer)
	if err != nil {
		return nil, err
	}
	counts, err := q.notes().CountBySchema(q.Context(), q.visitor.viewer)
	return exchange.NewCountedSchema(schema, revisionID, counts, err)
}

type checkSchemaRequest struct {
	Schema *sentSchema `json:"schema"`
}

// sentSchema tells a "today" that is null from one that was left out.
type sentSchema struct {
	exchange.Schema
	Today sentText `json:"today"`
}

type sentText struct {
	isSent bool
	text   *string
}

func (t *sentText) UnmarshalJSON(encoded []byte) error {
	t.isSent = true
	return json.Unmarshal(encoded, &t.text)
}

type saveSchemaRequest struct {
	From string `json:"from"`
	checkSchemaRequest
}

var errNoSchemaRevision = failed(exchange.KindUsage, `"from" is needed: the revision of the schema that you read. Otherwise the change of someone else could be lost`)

// rules refuses a schema without one of its parts, which would remove everything in that part, or switch off the note of the day.
func (r checkSchemaRequest) rules() (schema notes.Schema, problems []notes.BrokenRule, err error) {
	if r.Schema == nil || r.Schema.Kinds == nil || r.Schema.Properties == nil || !r.Schema.Today.isSent {
		return schema, nil, failed(exchange.KindUsage, `"schema" is needed, with all of its "kinds" and "properties", because what is left out is removed, `+
			`and with "today", which is null if no type is for the note of the day`)
	}
	sent := r.Schema.Schema
	sent.Today = r.Schema.Today.text
	schema, problems = sent.Rules()
	return schema, problems, nil
}

func checkSchema(q *request, body checkSchemaRequest) (any, error) {
	schema, problems, err := body.rules()
	if err != nil {
		return nil, err
	}
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	return inTurn(func(q *request) (any, error) {
		others, more, err := q.notes().CheckSchema(q.Context(), q.visitor.viewer, schema)
		if err != nil {
			return nil, err
		}
		misfits, err := q.notes().NewMisfits(q.Context(), q.visitor.viewer, schema, page)
		return exchange.NewSchemaCheck(append(problems, others...), more, misfits), err
	})(q)
}

func saveSchema(q *request, body saveSchemaRequest) (any, error) {
	if body.From == "" {
		return nil, errNoSchemaRevision
	}
	schema, problems, err := body.rules()
	if err != nil {
		return nil, err
	}
	if len(problems) > 0 { // SaveSchema cannot know these, so what it would refuse is added here.
		others, _, err := q.notes().CheckSchema(q.Context(), q.visitor.viewer, schema)
		if err != nil {
			return nil, err
		}
		problems = append(problems, others...)
		return nil, &notes.BrokenRulesError{Problems: problems[:min(exchange.MostProblems, len(problems))]}
	}
	revisionID, err := q.notes().SaveSchema(q.Context(), q.visitor.viewer, body.From, schema)
	return exchange.SavedSchema{Revision: revisionID, Changed: revisionID != body.From}, err
}

type renameRequest struct {
	From    string `json:"from"`
	Name    string `json:"name"`
	NewName string `json:"new_name"`
}

// renameInSchema takes RenameType or RenameProperty.
func renameInSchema(rename func(n *notes.Notebook, ctx context.Context, viewer notes.Viewer, from, name, newName string) (string, int, error)) func(*request, renameRequest) (any, error) {
	return func(q *request, body renameRequest) (any, error) {
		if body.From == "" {
			return nil, errNoSchemaRevision
		}
		revisionID, changed, err := rename(q.notes(), q.Context(), q.visitor.viewer, body.From, body.Name, body.NewName)
		return exchange.RenamedInSchema{SavedSchema: exchange.SavedSchema{Revision: revisionID, Changed: revisionID != body.From}, Notes: changed}, err
	}
}

func listSchemaRevisions(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().SchemaRevisions(q.Context(), q.visitor.viewer, page)
	return exchange.NewHistory(found), err
}

func readSchemaRevision(q *request) (any, error) {
	revision, schema, err := q.notes().SchemaRevision(q.Context(), q.visitor.viewer, q.revision())
	return exchange.NewSchemaRevision(revision, schema), err
}

func listProblems(q *request) (any, error) {
	page, err := q.page()
	if err != nil {
		return nil, err
	}
	found, err := q.notes().Misfits(q.Context(), q.visitor.viewer, page)
	return exchange.PageOf(found, exchange.NewMisfit), err
}

type todayRequest struct {
	Day string `json:"day"`
}

// openToday takes the day from the visitor, because the server can be in another time zone.
func openToday(q *request, body todayRequest) (any, error) {
	day, err := time.Parse(time.DateOnly, body.Day)
	if err != nil {
		return nil, failed(exchange.KindUsage, `"day" is needed: the date where you are, such as 2027-01-31`)
	}
	note, isNew, err := q.notes().Today(q.Context(), q.visitor.viewer, day)
	before := ""
	if !isNew {
		before = note.RevisionID
	}
	return saved(note, err)(before)
}
