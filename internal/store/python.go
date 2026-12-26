package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
)

var (
	// ErrNotPythonIndex means that a file is not the index of the Python version of knoten.
	ErrNotPythonIndex = errors.New("the file is not an index of the Python version of knoten")
	// ErrPythonIndexVersion means that it is an index of a version that this program does not know.
	ErrPythonIndexVersion = errors.New("this version of the Python index is not supported")
)

// The versions of the index in which the tables below have the same columns.
const oldestPythonIndex, latestPythonIndex = 7, 13

// PythonIndex is what the index of the Python version knows about a vault. The program that wrote the file is not trusted:
// ids, paths and names can be any text.
type PythonIndex struct {
	Notes       []PythonNote // By path.
	Attachments []PythonAttachment
}

// PythonNote is a note in the index, also if its file is missing. A date that cannot be read is the zero time.
type PythonNote struct {
	ID string
	// Path is where its file is in the vault, with slashes: in .trash for a deleted note.
	Path string
	// FileName is the true title, without ".md". It can have a slash, which Path cannot show.
	FileName string
	// Frontmatter is the JSON text of the properties as it was written. It is not checked.
	Frontmatter string
	// TextHash is the SHA-256 of the text without the properties, in hexadecimal. It is empty for a placeholder.
	TextHash    string
	Permissions string // Such as ALL or LIST.
	Created     time.Time
	Updated     time.Time
	// IsPlaceholder means that the server never gave the text of the note. The index forgets it when the note is deleted.
	IsPlaceholder bool
	// IsUnsent means that the server does not have the last change, which for a deleted note is the deletion. In a vault without a
	// server, this is so for every live note. An index before version 10, or 11 for a deleted note, does not tell.
	IsUnsent   bool
	IsRejected bool // The server refused the last change. A deleted note does not tell.
	IsDeleted  bool
	Deleted    time.Time
}

// PythonAttachment is a file in the folder .attachments of the vault.
type PythonAttachment struct {
	StoredName   string
	OriginalName string
	MediaType    string // Can be empty.
}

// ReadPythonIndex reads the index of the Python version of knoten, index.sqlite. It changes nothing there and creates nothing beside
// it: it works on a private copy, because reading changes that are still in the write-ahead log makes SQLite write files.
// It returns ErrMissing, ErrNotPythonIndex, ErrPythonIndexVersion, or ErrInUse if the file changes meanwhile.
func ReadPythonIndex(ctx context.Context, path string) (index PythonIndex, err error) {
	defer func() {
		if err != nil {
			index, err = PythonIndex{}, fmt.Errorf("read %s: %w", path, err)
		}
	}()
	path, err = realPath(path)
	if err != nil {
		return index, err
	}
	isOther, err := IsEncrypted(path)
	if isOther || errors.Is(err, ErrNotKnoten) {
		return index, ErrNotPythonIndex
	}
	if err != nil {
		return index, err
	}
	// The Python version always uses a write-ahead log. A rollback journal can name other files, which SQLite would then delete.
	if hasJournal, err := fileExists(path + "-journal"); err != nil || hasJournal {
		return index, errors.Join(err, fmt.Errorf("%w: it has a -journal file", ErrNotPythonIndex))
	}
	folder, err := os.MkdirTemp("", "knoten-index-")
	if err != nil {
		return index, err
	}
	defer os.RemoveAll(folder)
	copied := filepath.Join(folder, "index.sqlite")
	if err := copyUnchanged(ctx, path, copied); err != nil {
		return index, err
	}
	reader := &pythonReader{budget: largestPythonIndex}
	err = catch(func() error { return reader.read(ctx, copied) })
	if ctx.Err() != nil {
		return index, ctx.Err()
	}
	if err != nil && !errors.Is(err, ErrPythonIndexVersion) {
		return index, fmt.Errorf("%w: %w", ErrNotPythonIndex, err)
	}
	// Not by SQLite, which would first read all of an endless table.
	slices.SortFunc(reader.index.Notes, func(a, b PythonNote) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(reader.index.Attachments, func(a, b PythonAttachment) int { return strings.Compare(a.StoredName, b.StoredName) })
	return reader.index, err
}

// copyUnchanged copies a database with its write-ahead log, and fails if either changes meanwhile.
func copyUnchanged(ctx context.Context, source, target string) error {
	suffixes := []string{"", "-wal"}
	state := func() (found [2]string, err error) {
		for position, suffix := range suffixes {
			info, err := os.Stat(source + suffix)
			if errors.Is(err, os.ErrNotExist) && suffix != "" {
				continue
			}
			if err != nil {
				return found, err
			}
			if !info.Mode().IsRegular() {
				return found, ErrNotPythonIndex
			}
			found[position] = fmt.Sprint(info.Size(), info.ModTime().UnixNano())
		}
		return found, nil
	}
	before, err := state()
	if err != nil {
		return err
	}
	for position, suffix := range suffixes {
		if before[position] == "" {
			continue
		}
		if err := copyFile(ctx, source+suffix, target+suffix); err != nil {
			return err
		}
	}
	after, err := state()
	if err == nil && after != before {
		err = ErrInUse
	}
	return err
}

// largestPythonIndex is how many bytes the result can have. A damaged or hostile file can otherwise give rows without end.
const largestPythonIndex = 128 << 20

type pythonReader struct {
	connection *sqlite3.Conn
	index      PythonIndex
	budget     int
}

func (r *pythonReader) read(ctx context.Context, path string) (err error) {
	address := databaseAddress(path, plainLayer, url.Values{"mode": {"rw"}})
	if r.connection, err = sqlite3.OpenFlags(address, sqlite3.OPEN_READWRITE|sqlite3.OPEN_URI); err != nil {
		return err
	}
	defer func() { catch(r.connection.Close) }() // The copy is thrown away.
	r.connection.SetInterrupt(ctx)
	r.connection.Limit(sqlite3.LIMIT_ATTACHED, 0)
	if err := r.connection.Exec(`PRAGMA trusted_schema=off; PRAGMA cell_size_check=on; PRAGMA query_only=on; PRAGMA temp_store=memory`); err != nil {
		return err
	}
	if err := r.checkVersion(); err != nil {
		return err
	}
	if err := r.readNotes("notes", "path", "restricted", "synced = 0", "push_rejected_at IS NOT NULL", "''"); err != nil {
		return err
	}
	if err := r.readNotes("trashed_notes", "trash_path", "0", "pending_remote_delete = 1", "0", "deleted_at"); err != nil {
		return err
	}
	return r.each(`SELECT storage_key, original_name, coalesce(content_type, '') FROM attachments`, func(text []string) {
		r.index.Attachments = append(r.index.Attachments, PythonAttachment{text[0], text[1], text[2]})
	})
}

// readNotes reads a table of notes. The other arguments are the SQL for what its columns are called differently.
func (r *pythonReader) readNotes(table, path, isPlaceholder, isUnsent, isRejected, deleted string) error {
	columns := map[string]bool{}
	if err := r.each(`SELECT name FROM pragma_table_info('`+table+`')`, func(text []string) { columns[text[0]] = true }); err != nil {
		return err
	}
	permissions := "permissions"
	if !columns[permissions] {
		permissions = "mcp_permissions" // The name before version 8, or 9 for deleted notes.
	}
	if !columns["synced"] && !columns["pending_remote_delete"] {
		isUnsent = "0"
	}
	if !columns["push_rejected_at"] {
		isRejected = "0"
	}
	query := fmt.Sprintf(`SELECT id, %s, filename, frontmatter_json, body_sha256, %s, created_at, updated_at, %s, %s, %s, %s FROM %s`,
		path, permissions, isPlaceholder, isUnsent, isRejected, deleted, table)
	return r.each(query, func(text []string) {
		r.index.Notes = append(r.index.Notes, PythonNote{
			ID: text[0], Path: text[1], FileName: text[2], Frontmatter: text[3], TextHash: text[4], Permissions: text[5],
			Created: pythonDate(text[6]), Updated: pythonDate(text[7]),
			IsPlaceholder: text[8] == "1", IsUnsent: text[9] == "1", IsRejected: text[10] == "1",
			IsDeleted: table == "trashed_notes", Deleted: pythonDate(text[11]),
		})
	})
}

func (r *pythonReader) checkVersion() error {
	var written string
	if err := r.each(`SELECT value FROM sync_meta WHERE key = 'schema_version'`, func(text []string) { written = text[0] }); err != nil {
		return err
	}
	version, err := strconv.Atoi(written)
	if err != nil {
		return errors.New("it has no version number")
	}
	if version < oldestPythonIndex {
		return fmt.Errorf("%w: it has version %d. Run any command of the latest Python version once, which updates it", ErrPythonIndexVersion, version)
	}
	if version > latestPythonIndex {
		return fmt.Errorf("%w: it has version %d, and this program knows %d to %d", ErrPythonIndexVersion, version, oldestPythonIndex, latestPythonIndex)
	}
	return nil
}

// each calls use with the columns of every row, as text.
func (r *pythonReader) each(query string, use func([]string)) error {
	statement, _, err := r.connection.Prepare(query)
	if err != nil {
		return err
	}
	defer statement.Close()
	for statement.Step() {
		const sizeOfRow = 200 // About what a row needs in memory besides its text.
		r.budget -= sizeOfRow
		text := make([]string, statement.ColumnCount())
		for column := range text {
			text[column] = statement.ColumnText(column)
			r.budget -= len(text[column])
		}
		if r.budget < 0 {
			return errors.New("it holds too much")
		}
		use(text)
	}
	return statement.Err()
}

func pythonDate(text string) time.Time {
	date, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}
	}
	return date
}
