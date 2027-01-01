package notes

import (
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrNoViewer means that a call did not say who is asking. Nothing is shown or changed.
	ErrNoViewer = errors.New("no viewer was given")
	// ErrForbidden means that the viewer may not do this, whatever the note.
	ErrForbidden = errors.New("this viewer is not allowed to do that")
)

// Viewer is who asks for something: the owner of the notes, or an agent. Every call needs one.
// The zero Viewer is refused everywhere.
type Viewer struct {
	role role
	name string // Of the agent.
}

// role is ordered: each role may do everything that the ones before it may do.
type role int

const (
	nobody role = iota
	agentReading
	agentAppending
	agentWriting
	owner
)

// Access is what an agent may do. No access shows an agent that a hidden note exists.
type Access int

const (
	// ReadAccess allows reading only.
	ReadAccess Access = iota + 1
	// AppendAccess also allows new notes, new attachments, and text added at the end of a note.
	AppendAccess
	// WriteAccess also allows every other change, except those reserved for the owner.
	WriteAccess
)

// accessNames are in the order of the constants above, which start at 1.
var accessNames = []string{"read", "append", "write"}

// String returns "read", "append" or "write", and nothing for an unknown access.
func (a Access) String() string {
	if a < ReadAccess || a > WriteAccess {
		return ""
	}
	return accessNames[a-ReadAccess]
}

// AccessNamed returns the access with this name, or false.
func AccessNamed(name string) (Access, bool) {
	position := slices.Index(accessNames, name)
	if position < 0 {
		return 0, false
	}
	return ReadAccess + Access(position), true
}

// Owner returns the viewer that sees and may do everything.
func Owner() Viewer { return Viewer{role: owner} }

// Agent returns the viewer for an agent. The history tells the owner which agent made a change, by this name. An unknown
// access or a bad name, see IsAgentName, gives the zero Viewer, which is refused everywhere.
func Agent(name string, access Access) Viewer {
	if !IsAgentName(name) {
		return Viewer{}
	}
	switch access {
	case ReadAccess:
		return Viewer{agentReading, name}
	case AppendAccess:
		return Viewer{agentAppending, name}
	case WriteAccess:
		return Viewer{agentWriting, name}
	}
	return Viewer{}
}

// IsAgentName tells whether an agent can have this name: 1 to 100 bytes on one line, without spaces around it.
func IsAgentName(name string) bool {
	const longest = 100
	return name != "" && len(name) <= longest && utf8.ValidString(name) && name == strings.TrimSpace(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

const (
	authorOwner  = "owner"
	authorImport = "import"
	agentPrefix  = "agent:"
	// authorWithheld is for a device that may not learn who made a revision.
	authorWithheld = "withheld"
	// authorSync is for what no person or agent did: a merge, and the hiding of a conflict note with its origin.
	authorSync = "sync"
	// conflictPrefix comes before the id of a note, in the first revision of a note that keeps a version of it. No agent can
	// change or learn that.
	conflictPrefix = "conflict:"
)

// author is what a revision made by this viewer says about who made it.
func (v Viewer) author() string {
	if v.isOwner() {
		return authorOwner
	}
	return agentPrefix + v.name
}

func isAuthor(author string) bool {
	name, isAgent := strings.CutPrefix(author, agentPrefix)
	origin, isConflict := strings.CutPrefix(author, conflictPrefix)
	return author == authorOwner || author == authorImport || author == authorWithheld || author == authorSync ||
		isAgent && IsAgentName(name) || isConflict && idPattern.MatchString(origin)
}

func (v Viewer) require(needed role) error {
	if v.role == nobody {
		return ErrNoViewer
	}
	if v.role < needed {
		return ErrForbidden
	}
	return nil
}

// RequireOwner returns ErrForbidden for an agent. It is for what concerns the whole database rather than notes, such as
// copying or replacing it.
func (v Viewer) RequireOwner() error { return v.require(owner) }

func (v Viewer) isOwner() bool { return v.role == owner }

// sees returns the SQL condition that a row of notes, under this alias, may be shown to the viewer. The note with the schema is shown to
// nobody, not even to the owner: only the calls for the schema, sync, Check and Repair use it.
func (v Viewer) sees(alias string) string {
	isNoSchema := alias + `.number IS NOT (SELECT number FROM notes WHERE id = '` + SchemaID + `')` // The number is in every index.
	if v.isOwner() {
		return isNoSchema
	}
	return alias + ".hidden = 0 AND " + isNoSchema
}

// seesRevision is sees for a row of revisions. It says nothing about the note of the revision.
func (v Viewer) seesRevision(alias string) string {
	if v.isOwner() {
		return "true"
	}
	return alias + ".hidden = 0"
}
