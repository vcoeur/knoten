package store

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"
	"github.com/ncruces/go-sqlite3/vfs"
)

const (
	// Every database has pages of this size, the default of SQLite and the block size of the encryption.
	pageSize = 4096
	// plainHeader is the start of every SQLite database, once it is decrypted.
	plainHeader = "SQLite format 3\x00"

	// applicationID marks a file as a knoten database. It reads "knot" in ASCII.
	applicationID = 0x6b6e6f74

	busyTimeout = 10 * time.Second
	// ownWritesTimeout is for changes of this same program. Longer, because one change of the largest note takes seconds.
	ownWritesTimeout = 30 * time.Second

	// mostConnections limits the memory of a server with many visitors: one connection can use up to 256 MB. Others wait for
	// their turn, so nothing may ask for a second connection while it holds one.
	mostConnections = 16
)

// openDatabase returns a pool whose connections all have the settings that knoten relies on.
// SQLite deletes the WAL, and the notes that only it holds, when a connection that cannot decrypt it closes.
// Two guards prevent that: the key is checked before this call, and activateChecksums refuses a wrong key
// before SQLite reaches the WAL.
func openDatabase(path string, key Key) (*sql.DB, error) {
	address := databaseAddress(path, layerFor(key), url.Values{
		"mode":    {"rw"},
		"modeof":  {path}, // The WAL holds note text: give it the permissions of the database.
		"_txlock": {"immediate"},
	})
	connector, err := (&driver.SQLite{}).OpenConnector(address)
	if err != nil {
		return nil, err
	}
	database := sql.OpenDB(guardedConnector{connector, func(connection *sqlite3.Conn) error {
		return configure(connection, key)
	}})
	database.SetMaxOpenConns(mostConnections)
	database.SetMaxIdleConns(mostConnections / 4)
	return database, nil
}

func configure(connection *sqlite3.Conn, key Key) error {
	if err := unlock(connection, key); err != nil {
		return err
	}
	if err := connection.BusyTimeout(busyTimeout); err != nil {
		return err
	}
	if err := activateChecksums(connection); err != nil {
		return err
	}
	// The library's default in WAL mode is synchronous=normal, which can lose confirmed notes in a power cut.
	err := connection.Exec(`PRAGMA synchronous=full; PRAGMA foreign_keys=on; PRAGMA temp_store=memory`)
	if err != nil {
		return fmt.Errorf("configure the connection: %w", err)
	}
	journalMode, err := queryText(connection, `PRAGMA journal_mode=wal`)
	if err != nil {
		return fmt.Errorf("configure the connection: %w", err)
	}
	if journalMode != "wal" {
		return fmt.Errorf("the database cannot use a write-ahead log (journal mode is %q)", journalMode)
	}
	if err := fts5.Register(connection); err != nil {
		return fmt.Errorf("register full-text search: %w", err)
	}
	// Forbids ATTACH and VACUUM INTO, which would open or copy a database outside this package's rules.
	connection.Limit(sqlite3.LIMIT_ATTACHED, 0)
	return nil
}

// unlock gives the key to the connection. A PRAGMA keeps it out of the file address,
// which the rest of the program and error messages can see.
func unlock(connection *sqlite3.Conn, key Key) error {
	if key.IsZero() {
		return nil
	}
	if err := connection.Exec(`PRAGMA hexkey='` + key.hex() + `'`); err != nil {
		return errors.New("the encryption layer refused the key") // The original error may quote the statement.
	}
	return nil
}

// activateChecksums makes sure that the connection verifies and writes page checksums.
// The library decides this when it sees the file header, but it cannot read the header before it has the key.
// If the first page then came from the WAL, the connection would write pages without checksums.
func activateChecksums(connection *sqlite3.Conn) error {
	file, err := mainFile(connection)
	if err != nil {
		return err
	}
	return retry(func() error {
		const headerSize = 100
		if _, err := file.ReadAt(make([]byte, headerSize), 0); err != nil {
			return fmt.Errorf("read the database header: %w", err)
		}
		state, err := queryText(connection, `PRAGMA checksum_verification`)
		if err != nil {
			return fmt.Errorf("read the checksum state: %w", err)
		}
		if state != "1" {
			return fmt.Errorf("%w: it has no page checksums", ErrNotKnoten)
		}
		return nil
	})
}

func mainFile(connection *sqlite3.Conn) (vfs.File, error) {
	pointer, err := connection.FileControl("main", sqlite3.FCNTL_FILE_POINTER)
	if err != nil {
		return nil, fmt.Errorf("find the database file: %w", err)
	}
	file, ok := pointer.(vfs.File)
	if !ok {
		return nil, fmt.Errorf("find the database file: unexpected type %T", pointer)
	}
	return file, nil
}

// retry repeats an unlocked read of the first page: another process may be rewriting that page,
// and a half-written encrypted page looks exactly like a wrong key.
func retry(read func() error) error {
	const attempts = 5
	const pause = 20 * time.Millisecond
	var err error
	for attempt := range attempts {
		if attempt > 0 {
			time.Sleep(pause)
		}
		if err = read(); err == nil {
			return nil
		}
	}
	return err
}

// fileIdentity is what the first page says about a database.
type fileIdentity struct {
	applicationID int
	schemaVersion int
}

// inspect reads the first page of the database file and touches nothing else. It does not ask SQLite about the content: while
// the WAL is moved into the file, page by page, the rest of the file does not fit that page, and SQLite calls it malformed.
// After a crash or on a full disk it stays like that until the WAL is moved again.
func inspect(path string, key Key) (fileIdentity, error) {
	connection, err := openUntouched(path, key)
	if err != nil {
		return fileIdentity{}, err
	}
	defer connection.Close()
	file, err := mainFile(connection)
	if err != nil {
		return fileIdentity{}, err
	}
	page := make([]byte, pageSize)
	_, err = file.ReadAt(page, 0) // Verifies the checksum, if the page has one.
	// Only the text can be compared, as in lockFile. The errors of the operating system have another text.
	if err != nil && err.Error() == sqlite3.IOERR_DATA.Error() {
		return fileIdentity{}, fmt.Errorf("%w: its first page does not match its checksum", ErrDamaged)
	}
	if err != nil {
		return fileIdentity{}, fmt.Errorf("read the first page: %w", err)
	}
	if !bytes.HasPrefix(page, []byte(plainHeader)) {
		return fileIdentity{}, sqlite3.NOTADB
	}
	numberAt := func(offset int) int { return int(int32(binary.BigEndian.Uint32(page[offset:]))) }
	return fileIdentity{applicationID: numberAt(68), schemaVersion: numberAt(60)}, nil // As the SQLite file format says.
}

// openUntouched opens a database file for reading, without its WAL.
// "immutable" makes SQLite ignore the WAL and its index. Plain read-only mode is not enough:
// with a wrong key it can rebuild the index as empty, and a second process could then overwrite the WAL.
func openUntouched(path string, key Key) (*sqlite3.Conn, error) {
	address := databaseAddress(path, layerFor(key), url.Values{"mode": {"ro"}, "immutable": {"1"}})
	connection, err := sqlite3.OpenFlags(address, sqlite3.OPEN_READONLY|sqlite3.OPEN_URI)
	if err != nil {
		return nil, fmt.Errorf("open the database read-only: %w", err)
	}
	if err := unlock(connection, key); err != nil {
		return nil, errors.Join(err, connection.Close())
	}
	return connection, nil
}

// createEmptyDatabase writes a database with page checksums and no content.
func createEmptyDatabase(path string, key Key) (err error) {
	if err := createPrivateFile(path); err != nil {
		return err
	}
	connection, err := sqlite3.OpenFlags(
		databaseAddress(path, layerFor(key), url.Values{"mode": {"rw"}}),
		sqlite3.OPEN_READWRITE|sqlite3.OPEN_URI)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, connection.Close()) }()
	if err := unlock(connection, key); err != nil {
		return err
	}
	// ReleaseFreeSpace needs incremental auto-vacuum, which must be chosen before anything is written.
	err = connection.Exec(fmt.Sprintf(`PRAGMA auto_vacuum=incremental; PRAGMA application_id=%d`, applicationID))
	if err != nil {
		return err
	}
	return connection.EnableChecksums("main")
}

func layerFor(key Key) string {
	if key.IsZero() {
		return plainLayer
	}
	return encryptedLayer
}

// databaseAddress builds the SQLite address of an absolute path, which may hold any character.
func databaseAddress(path, layer string, parameters url.Values) string {
	urlPath := filepath.ToSlash(path)
	start := "file:"
	if strings.HasPrefix(urlPath, "/") {
		start = "file://" // Not before a drive letter of Windows: in file:///C:/notes.db, the library reads the path /C:/notes.db.
	}
	parameters.Set("vfs", layer)
	// SQLite reads "+" as itself, not as a space.
	query := strings.ReplaceAll(parameters.Encode(), "+", "%20")
	return start + (&url.URL{Path: urlPath}).EscapedPath() + "?" + query
}

func queryText(connection *sqlite3.Conn, query string) (string, error) {
	var text string
	err := queryRow(connection, query, func(row *sqlite3.Stmt) { text = row.ColumnText(0) })
	return text, err
}

func queryInt(connection *sqlite3.Conn, query string) (int, error) {
	var number int
	err := queryRow(connection, query, func(row *sqlite3.Stmt) { number = row.ColumnInt(0) })
	return number, err
}

func queryRow(connection *sqlite3.Conn, query string, read func(*sqlite3.Stmt)) error {
	statement, _, err := connection.Prepare(query)
	if err != nil {
		return err
	}
	if statement.Step() {
		read(statement)
	}
	return errors.Join(statement.Err(), statement.Close())
}
