package exchange

// Connection is the server that a database syncs with, and the device that it is there. It never has the token.
type Connection struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	DeviceID string `json:"device_id"`
}

// SyncStatus is what a device knows about its sync without asking the server.
type SyncStatus struct {
	Connection     *Connection   `json:"connection"` // Nil if there is none.
	HasSynced      bool          `json:"has_synced"` // False also when everything must be compared again.
	NotesToSend    int           `json:"notes_to_send"`
	NotesToHide    int           `json:"notes_to_hide"` // Hidden here, and agents can perhaps still read them on the server.
	NotesToReceive int           `json:"notes_to_receive"`
	FilesToReceive int           `json:"files_to_receive"`
	Problems       []SyncProblem `json:"problems"`
	MoreProblems   int           `json:"more_problems"` // How many the list leaves out.
}

// SyncProblem is a note that the last try left with a problem.
type SyncProblem struct {
	ID       string `json:"id"`
	ToServer bool   `json:"to_server"`
	Message  string `json:"message"`
}

// SyncWaiting is a note or a file that waits, and why.
type SyncWaiting struct {
	ID         *string `json:"id"`   // Of the note, or nil.
	File       *string `json:"file"` // The hash of the file, or nil.
	ToServer   bool    `json:"to_server"`
	Error      *string `json:"error"` // Nil if the reason has no kind.
	Message    string  `json:"message"`
	NeedsOwner bool    `json:"needs_owner"`
}

// SyncState is how a server syncs its own database with another server.
type SyncState struct {
	// State is not_connected, bad_connection, or a State of internal/sync.
	State string `json:"state"`
	// Error is the kind of what went wrong. It is nil if nothing did, or if that has no kind.
	Error       *string       `json:"error"`
	Message     string        `json:"message"`
	LastSuccess *Moment       `json:"last_success"` // When the last sync that worked ended. Nil if none has since the server started.
	Syncing     bool          `json:"syncing"`      // A sync runs, or was asked for and has not begun.
	Waiting     []SyncWaiting `json:"waiting"`      // After that sync.
	MoreWaiting int           `json:"more_waiting"`
	NeedOwner   int           `json:"need_owner"` // Of all that wait.
	SyncStatus
}

// NewSyncState returns the state of a database without a connection that can be used.
func NewSyncState(state, message string) SyncState {
	return SyncState{State: state, Message: message, Waiting: []SyncWaiting{}, SyncStatus: SyncStatus{Problems: []SyncProblem{}}}
}

// NotConnected is the state of a database that syncs with no server.
func NotConnected() SyncState {
	return NewSyncState(KindNotConnected, "this database is not connected to a server")
}
