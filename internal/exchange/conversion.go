package exchange

import "github.com/vcoeur/knoten/internal/notes"

// Conversion is what `knoten convert` has done, or would do with --dry-run.
type Conversion struct {
	Complete bool `json:"complete"` // False if a note could not be converted.
	DryRun   bool `json:"dry_run"`
	// Notes counts the notes that change. Hidden, InTrash and OldValues are among them.
	Notes        int              `json:"notes"`
	Hidden       int              `json:"hidden"`
	InTrash      int              `json:"in_trash"`
	OldValues    int              `json:"old_values"` // Their own type or date is kept as old-type or old-date.
	Changes      []ConvertedNotes `json:"changes"`
	MissingTypes []string         `json:"missing_types"` // The schema does not have them any more, so their notes go to the inbox.
	NotConverted []NotConverted   `json:"not_converted"`
	ToRepair     List[Misfit]     `json:"to_repair"` // All live notes that do not fit the schema afterwards.
}

// ConvertedNotes counts the notes of one old kind that become the same.
type ConvertedNotes struct {
	OldKind string  `json:"old_kind"`
	Kind    string  `json:"kind"`
	Type    *string `json:"type"` // Nil in the inbox.
	Notes   int     `json:"notes"`
}

// NotConverted is a note that stays as it was.
type NotConverted struct {
	Summary
	Reason string `json:"reason"`
}

// NewConversion describes a conversion.
func NewConversion(done notes.Conversion, isDryRun bool) Conversion {
	described := Conversion{Complete: len(done.Refused) == 0, DryRun: isDryRun, Notes: done.Notes, Hidden: done.Hidden, InTrash: done.InTrash,
		OldValues: done.OldValues, Changes: []ConvertedNotes{}, MissingTypes: done.MissingTypes, NotConverted: []NotConverted{}, ToRepair: PageOf(done.ToRepair, NewMisfit)}
	for _, change := range done.Changes {
		described.Changes = append(described.Changes, ConvertedNotes{change.OldKind, change.Kind, NilIfEmpty(change.Type), change.Notes})
	}
	for _, refused := range done.Refused {
		described.NotConverted = append(described.NotConverted, NotConverted{NewSummary(refused.Summary), refused.Reason})
	}
	return described
}
