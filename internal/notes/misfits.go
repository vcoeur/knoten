package notes

import (
	"context"
	"slices"
)

// Misfit is a note that does not fit the schema.
type Misfit struct {
	Summary
	// Problems are the first of them, each as BrokenRule.Brief gives it, and MoreProblems counts the others.
	Problems     []BrokenRule
	MoreProblems int
}

// mostListed is how many problems of one note a list has. Agents choose how many there are, and a page can have 500 such notes.
const mostListed = 20

// Misfits returns the live notes that do not fit the schema, last created first. Sync brings such notes, and so does a change of the
// schema or of a note to which others link: a literature note is among them as soon as its source is gone, whatever took it away.
//
// An agent gets only the notes that it can see, and a link to a hidden note counts as one that leads nowhere. It can return ErrTooSlow.
func (n *Notebook) Misfits(ctx context.Context, viewer Viewer, page Page) (PageOf[Misfit], error) {
	return n.misfits(ctx, viewer, page, func(s *session) (findProblems, error) {
		schema, err := s.loadSchema()
		now := newJudge(schema, s.linkFinder())
		return func(ctx context.Context, note Summary, properties Properties) ([]BrokenRule, error) {
			return now.problems(ctx, Content{Kind: note.Kind, Properties: properties})
		}, err
	})
}

// NewMisfits returns the notes that get a problem if this schema is saved, each with what it does not have now. Nothing is saved, and
// whether the schema itself is right is for CheckSchema. Otherwise it is like Misfits.
func (n *Notebook) NewMisfits(ctx context.Context, viewer Viewer, schema Schema, page Page) (PageOf[Misfit], error) {
	return n.misfits(ctx, viewer, page, func(s *session) (findProblems, error) {
		saved, err := s.loadSchema()
		if err != nil {
			return nil, err
		}
		now := newJudge(saved, s.linkFinder())
		then := judge{schema, now.find}
		return func(ctx context.Context, note Summary, properties Properties) ([]BrokenRule, error) {
			content := Content{Kind: note.Kind, Properties: properties}
			after, err := then.problems(ctx, content)
			if err != nil || len(after) == 0 {
				return nil, err
			}
			before, err := now.problems(ctx, content)
			return addedProblems(before, after), err
		}, nil
	})
}

// findProblems returns what judge.problems finds in a note, or a part of it.
type findProblems func(context.Context, Summary, Properties) ([]BrokenRule, error)

func (n *Notebook) misfits(ctx context.Context, viewer Viewer, page Page, with func(*session) (findProblems, error)) (found PageOf[Misfit], err error) {
	limit, offset := page.limitAndOffset()
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		found = PageOf[Misfit]{Items: []Misfit{}}
		problemsOf, err := with(s)
		if err != nil {
			return err
		}
		return s.eachRow(func(row scanner) (goOn bool, err error) {
			var properties string
			note, err := scanSummary(row, &properties)
			if err != nil {
				return false, err
			}
			problems, err := problemsOf(s.ctx, note, storedProperties(properties))
			if err != nil || len(problems) == 0 {
				return err == nil, err
			}
			if found.Total++; found.Total > offset && len(found.Items) < limit {
				found.Items = append(found.Items, newMisfit(note, problems))
			}
			return true, nil
		}, `SELECT `+summaryColumns+`, n.properties FROM notes n INDEXED BY notes_live_created
			WHERE n.deleted_at IS NULL AND n.kind NOT IN ('`+KindInbox+`', '`+kindSchema+`') AND `+viewer.sees("n")+`
			ORDER BY `+lastCreated.by)
	})
	return found, err
}

// newMisfit keeps only the problems that it lists in memory.
func newMisfit(note Summary, problems []BrokenRule) Misfit {
	listed := slices.Clone(problems[:min(mostListed, len(problems))])
	for position, problem := range listed {
		listed[position] = problem.Brief()
	}
	return Misfit{note, listed, len(problems) - len(listed)}
}
