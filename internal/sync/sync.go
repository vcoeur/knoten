// Package sync is the side of a device in sync: it pairs a database with a server, and runs the rounds that exchange notes and their
// files with it over HTTP. The rules are in internal/notes, whose sync.go shows the order of one round, and next/api.md has the calls of
// the server. This package adds the network, and what to do after each error. It has no SQL.
//
// The server is not trusted. Every answer has a limit for its size, and whatever it sends goes through the checks of internal/notes.
// Except for those of Status, the errors of this package never hold a title, an id, a token, the name of a device or the address of
// the server, so a caller may log them. What the server said about one note or file is kept apart, for the owner only. Status returns
// the errors of internal/notes as they are, as every command gets them. An error about the file with the connection or with the lock
// names that file, and so the folder of the database.
package sync

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

var (
	// ErrNotConnected means that the database was never paired with a server, or was disconnected.
	ErrNotConnected = errors.New("this database is not connected to a server")
	// ErrAlreadyConnected means that the database must be disconnected before it is paired again.
	ErrAlreadyConnected = errors.New("this database is already connected to a server")
	// ErrBadConnection means that the file with the connection cannot be used as it is.
	ErrBadConnection = errors.New("the file with the connection to the server cannot be used")
	// ErrRoundRunning means that a round of sync, of this program or of another one, holds the lock of the database.
	ErrRoundRunning = errors.New("another sync of this database is running")
	// ErrSameDatabase means that the database is a copy of the one of the server. The two would take each other's changes for their own.
	ErrSameDatabase = errors.New("this database is a copy of the one of the server, so the two cannot sync")
	// ErrCodeRefused means that the server does not accept the pairing code: it is wrong, was used or is too old.
	ErrCodeRefused = errors.New("the server does not accept this pairing code: it is wrong, was used already or is too old")
	// ErrDeviceRemoved means that the server does not know the token of this device any more. It must be paired again.
	ErrDeviceRemoved = errors.New("the server does not accept this device any more: disconnect it and pair it again")
	// ErrOtherServer means that the address now leads to another database than the one that was paired.
	ErrOtherServer = errors.New("the server at this address is not the one that this database was paired with")
	// ErrOtherProtocol means that the server and this program do not have the same version of the calls for sync.
	ErrOtherProtocol = errors.New("the server has another version of sync than this program")
	// ErrUnreachable means that no answer came, or only a part of one. Trying later can help.
	ErrUnreachable = errors.New("the server cannot be reached, or the connection broke")
	// ErrRedirected means that the address sends requests elsewhere. They are never followed: the secrets would go to another place.
	ErrRedirected = errors.New("the address of the server redirects to another one, which is never followed")
	// ErrBadAnswer means that an answer cannot come from a knoten server that works. It is also a notes.ErrBadChanges.
	ErrBadAnswer error = badAnswer{}
)

// badAnswer leaves out the words of notes.ErrBadChanges, which mean nothing to somebody who pairs a device.
type badAnswer struct{}

func (badAnswer) Error() string { return "the answer of the server cannot be used" }

func (badAnswer) Unwrap() error { return notes.ErrBadChanges }

const (
	// mostNotes is how many notes one request names, and how many a page of changes has. The server takes no more.
	mostNotes = 200
	// usualPartSize is about how many bytes of revisions go in one request. The server answers in such parts too.
	usualPartSize = 4 << 20
	// mostFiles is how many files one question names. The server takes twice as many.
	mostFiles = notes.MaxPageSize
	// mostRefusals is how often the server may call a note outdated in one round. Then the note waits for the next one.
	mostRefusals = 3
	// mostPages is how many pages of changes one round reads. A server that works has far fewer.
	mostPages = 10_000
	// usualFreeSpace is what a file from the server must leave free on the disk of the device.
	usualFreeSpace = 256 << 20
	// usualFileTime is after how long a round begins no other file to send, and the same again to fetch. A note that is hidden
	// meanwhile stays readable on the server until the next round.
	usualFileTime = 30 * time.Second
	// refusalLasts is how long a note that one side refuses for good is left alone, unless it changes. Sending it again in every round
	// would move up to 68 MB each time. It is also how often the server is asked about the files of all notes.
	refusalLasts = 24 * time.Hour
)

// Options name the database of a device. The caller opens and closes it.
type Options struct {
	Store *store.Store
	Notes *notes.Notebook
	// Database is the path of the database. The connection and the lock of a round are files beside it.
	Database string
}

// Device is one database that syncs with a server. Keep one for as long as the program runs: it remembers between two rounds what
// need not be asked again. It forgets that when the connection names another device or server, also if another program paired. It is
// safe for concurrent use, because only one round runs at a time.
type Device struct {
	store    *store.Store
	notes    *notes.Notebook
	database string // Without symbolic links, so that two names of one database share the lock.
	client   *http.Client
	now      func() time.Time

	// Tests make these smaller.
	partSize  int64
	silence   time.Duration
	freeSpace uint64
	fileTime  time.Duration

	// working is held together with the lock of the file. Go does not count that one as an order between two goroutines.
	working sync.Mutex
	// following is what Follow last said of itself. No lock guards it, so reading it never waits for a round.
	following atomic.Pointer[Following]

	// What follows is only read and changed by the round that holds the lock.

	// remembered is the pairing that the rest is about.
	remembered pairing
	// filesSentUntil is the change of this device up to which the server has every file, or 0 to ask about the files of all notes.
	filesSentUntil int64
	allFilesAsked  time.Time
	// leftAlone are the notes and files that are not tried again for some time, by what was refused or failed. It is empty after
	// everything was compared.
	leftAlone map[string]leftAlone
	// taken are the files that the server took, with the last time that it did. One that it lacks again within a day is not new, so a
	// server that lies does not keep the device busy. It is emptied together with leftAlone.
	taken map[string]time.Time
	// troubles counts the rounds in a row that have to be tried again later, and comparisons those that had to compare everything.
	troubles, comparisons int
}

// leftAlone is a note or a file that is not tried again for some time.
type leftAlone struct {
	until    time.Time
	failures int     // In a row. A file gets a longer pause each time.
	waiting  Waiting // What the owner reads of it meanwhile.
}

// pairing tells one connection from every other one: the server gives a new device id each time.
type pairing struct{ deviceID, serverID string }

// New returns the device of a database that exists.
func New(options Options) (*Device, error) {
	database, err := filepath.EvalSymlinks(options.Database)
	if err != nil {
		return nil, err
	}
	if database, err = filepath.Abs(database); err != nil {
		return nil, err
	}
	return &Device{store: options.Store, notes: options.Notes, database: database, client: newClient(), now: time.Now,
		partSize: usualPartSize, silence: usualSilence, freeSpace: usualFreeSpace, fileTime: usualFileTime,
		leftAlone: map[string]leftAlone{}, taken: map[string]time.Time{}}, nil
}

// forgetServer drops what the device remembers between two rounds. After a new pairing, it says nothing about the new server.
func (d *Device) forgetServer() {
	d.filesSentUntil, d.allFilesAsked = 0, time.Time{}
	d.troubles, d.comparisons = 0, 0
	clear(d.leftAlone)
	clear(d.taken)
}

// lock makes this the only round on the database, also among other programs, until release is called.
func (d *Device) lock() (release func(), err error) {
	if !d.working.TryLock() {
		return nil, ErrRoundRunning
	}
	file, err := lockFile(d.database + ".syncing")
	if err != nil {
		d.working.Unlock()
		return nil, err
	}
	return func() {
		file.Close()
		d.working.Unlock()
	}, nil
}

// identity returns what tells the database of this device from every other one.
func (d *Device) identity(ctx context.Context) (string, error) {
	return access.New(d.store, access.RecommendedCost).Identity(ctx)
}
