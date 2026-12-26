// Package vault writes notes as a folder of Markdown files, keeps such a folder up to date, and imports a folder of Markdown
// files. It is a library for the command line, and next/markdown.md describes what users see of it.
//
// It adds no rule about notes: it reads and changes them through internal/notes. Three rules are its own:
// a file that knoten did not write is never changed or deleted, a folder that is imported is never changed, and what cannot
// be kept as it was is in the report.
package vault

import (
	"errors"

	"github.com/vcoeur/knoten/internal/notes"
)

// Errors that the user can do something about. IsUserError tells them from failures of the system.
var (
	// ErrNotExport means that the folder has files and is not an earlier export.
	ErrNotExport = errors.New("the folder is not empty, and it is not an earlier export of knoten")
	// ErrNotFolder means that there is no folder to import at this path, or that the path to export to is something else.
	ErrNotFolder = errors.New("this is not a folder")
	// ErrInUse means that another program is exporting to the folder.
	ErrInUse = errors.New("another program is writing to this folder")
	// ErrBadList means that the list of the files that knoten wrote is damaged, or comes from a later version.
	ErrBadList = errors.New("the list of exported files cannot be used")
)

// errRestless means that the notes changed each time while they were listed.
var errRestless = errors.New("the notes change too fast to be listed: try again")

// IsUserError tells whether an error of this package comes from what the user asked, and not from the system.
func IsUserError(err error) bool {
	for _, mistake := range []error{ErrNotExport, ErrNotFolder, ErrInUse, ErrBadList, ErrChangedMeanwhile, ErrOtherIndex, notes.ErrForbidden, notes.ErrNoViewer} {
		if errors.Is(err, mistake) {
			return true
		}
	}
	return false
}

// Progress says how far a long action is.
type Progress struct {
	// Stage is one of the Stage constants.
	Stage string `json:"stage"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// The stages of an export and of an import.
const (
	StageExport      = "export"
	StageAttachments = "attachments"
	StageRead        = "read"
	StageCompare     = "compare"
	StageWrite       = "write"
	StageVerify      = "verify"
)

// ProgressFunc is called often, from the goroutine that does the work.
type ProgressFunc func(Progress)

func (report ProgressFunc) tell(stage string, done, total int) {
	if report != nil {
		report(Progress{stage, done, total})
	}
}
