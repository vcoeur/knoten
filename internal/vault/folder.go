package vault

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
)

// What knoten needs for itself is in one folder inside the export.
const (
	ownFolder         = ".knoten"
	listName          = ownFolder + "/files.json"
	journalName       = ownFolder + "/journal"
	lockName          = ownFolder + "/lock"
	unfinishedPrefix  = "unfinished-"
	attachmentsFolder = "attachments"
	listFormat        = 1
)

// listedFile is a file that knoten wrote in an export.
type listedFile struct {
	Path string `json:"path"`
	// SHA256 is that of the content that knoten wrote. For an attachment, it is also its hash.
	SHA256 string `json:"sha256"`
	// Size and Modified, in nanoseconds, tell without reading the file that it is still the same.
	Size     int64 `json:"size"`
	Modified int64 `json:"modified"`

	// Note is the id of a note. It is empty for an attachment.
	Note        string    `json:"note,omitempty"`
	Updated     time.Time `json:"updated,omitzero"`
	Attachments []string  `json:"attachments,omitempty"`

	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type,omitempty"`
}

type fileList struct {
	Comment string       `json:"comment"`
	Format  int          `json:"format"`
	Files   []listedFile `json:"files"`
}

// exportFolder is a folder that holds an export. All access goes through os.Root, which refuses to follow a link that leads
// outside the folder.
type exportFolder struct {
	root    *os.Root
	lock    *os.File
	journal *os.File
	// files is the list by path.
	files     map[string]listedFile
	isChanged bool
}

// openExport opens an earlier export, or starts one in a folder that is empty or missing.
func openExport(name string) (opened *exportFolder, err error) {
	if err := os.MkdirAll(name, 0o700); err != nil {
		if info, statErr := os.Stat(name); statErr == nil && !info.IsDir() {
			return nil, fmt.Errorf("%s: %w", name, ErrNotFolder)
		}
		return nil, err
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	folder := &exportFolder{root: root, files: map[string]listedFile{}}
	defer func() {
		if err != nil {
			err = errors.Join(err, folder.release())
		}
	}()
	isOld, err := folder.checkUse()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if err := root.Mkdir(ownFolder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if folder.lock, err = lockFile(root, lockName); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if isOld {
		if err := folder.readList(); err != nil {
			return nil, fmt.Errorf("%s: %w: %w", name, ErrBadList, err)
		}
	}
	if !isOld || folder.isChanged {
		if err := folder.saveList(); err != nil {
			return nil, err
		}
	}
	if err := folder.removeUnfinished(); err != nil {
		return nil, err
	}
	return folder, nil
}

// checkUse tells whether the folder is an earlier export, and refuses any other one that has files.
func (f *exportFolder) checkUse() (isExport bool, err error) {
	for _, own := range []string{ownFolder, attachmentsFolder} {
		info, err := f.root.Lstat(own)
		if err == nil && !info.IsDir() {
			return false, fmt.Errorf("%s is not a folder: %w", own, ErrNotExport)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if _, err := f.root.Lstat(listName); err == nil {
		return true, nil
	}
	entries, err := fs.ReadDir(f.root.FS(), ".")
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() != ownFolder { // It is there without a list if the first export was killed at its start.
			return false, ErrNotExport
		}
	}
	return false, nil
}

func (f *exportFolder) readList() error {
	list, err := readFileList(f.root)
	if err != nil {
		return err
	}
	for _, file := range list {
		f.files[file.Path] = file
	}
	return f.readJournal()
}

// readFileList reads the list of an export. Its paths are used to delete files, so each must be one that knoten can write.
func readFileList(root *os.Root) ([]listedFile, error) {
	content, err := root.ReadFile(listName)
	if err != nil {
		return nil, err
	}
	var list fileList
	if err := json.Unmarshal(content, &list); err != nil {
		return nil, err
	}
	if list.Format != listFormat {
		return nil, fmt.Errorf("it has the format %d, and this program knows %d", list.Format, listFormat)
	}
	for _, file := range list.Files {
		if !isExportPath(file) {
			return nil, fmt.Errorf("%q is not a file that knoten writes", file.Path)
		}
	}
	return list.Files, nil
}

func isExportPath(file listedFile) bool {
	folder, name := path.Split(file.Path)
	if len(file.SHA256) != sha256.Size*2 { // Without one, a folder with this name could be taken for the file.
		return false
	}
	if !fs.ValidPath(file.Path) || strings.ContainsAny(file.Path, `\:`) {
		return false
	}
	if file.Note != "" {
		return folder == "" && strings.HasSuffix(name, noteExtension)
	}
	return folder == attachmentsFolder+"/" && strings.HasPrefix(name, file.SHA256+" ")
}

// readJournal finds out how far an export came that was killed. A line is added to the journal before each file is put in
// place, so a line without its file means nothing.
func (f *exportFolder) readJournal() error {
	journal, err := f.root.Open(journalName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer journal.Close()
	f.isChanged = true
	decoder := json.NewDecoder(journal)
	for {
		var file listedFile
		if err := decoder.Decode(&file); err != nil {
			return nil // The end, or a last line that was not finished.
		}
		if !isExportPath(file) {
			continue
		}
		if found, _ := f.hashOf(file.Path); found == file.SHA256 {
			f.files[file.Path] = file
		}
	}
}

func (f *exportFolder) removeUnfinished() error {
	entries, err := fs.ReadDir(f.root.FS(), ownFolder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), unfinishedPrefix) {
			if err := f.root.Remove(path.Join(ownFolder, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// close saves the list and releases the folder.
func (f *exportFolder) close() error {
	return errors.Join(f.saveIfChanged(), f.release())
}

func (f *exportFolder) release() error {
	var errs []error
	if f.journal != nil {
		errs = append(errs, f.journal.Close())
	}
	if f.lock != nil {
		errs = append(errs, f.lock.Close())
	}
	return errors.Join(append(errs, f.root.Close())...)
}

func (f *exportFolder) saveIfChanged() error {
	if !f.isChanged {
		return nil
	}
	return f.saveList()
}

// saveList replaces the list. Only then is the journal of no more use.
func (f *exportFolder) saveList() error {
	list := fileList{Comment: "The files that knoten wrote here. Without this list, knoten does not touch the folder.",
		Format: listFormat, Files: slices.SortedFunc(maps.Values(f.files), func(a, b listedFile) int { return strings.Compare(a.Path, b.Path) })}
	if err := f.syncNames(); err != nil {
		return err
	}
	unfinished, _, err := f.writeUnfinished(func(target io.Writer) error {
		encoder := json.NewEncoder(target)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", " ")
		return encoder.Encode(list)
	})
	if err != nil {
		return err
	}
	if err := f.root.Rename(unfinished, listName); err != nil {
		return errors.Join(err, f.root.Remove(unfinished))
	}
	if f.journal != nil {
		if err := f.journal.Close(); err != nil {
			return err
		}
		f.journal = nil
	}
	if err := f.root.Remove(journalName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f.isChanged = false
	return nil
}

// syncNames makes the new names survive a power cut before the list says that they are there. Windows cannot do this.
func (f *exportFolder) syncNames() error {
	if runtime.GOOS == "windows" {
		return nil
	}
	for _, name := range []string{".", attachmentsFolder} {
		folder, err := f.root.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := errors.Join(folder.Sync(), folder.Close()); err != nil {
			return err
		}
	}
	return nil
}

// writeUnfinished writes a new file under a temporary name and waits until it is on the disk.
func (f *exportFolder) writeUnfinished(write func(io.Writer) error) (name string, written listedFile, err error) {
	name = path.Join(ownFolder, unfinishedPrefix+rand.Text())
	file, err := f.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", listedFile{}, err
	}
	hash := sha256.New()
	buffered := bufio.NewWriter(io.MultiWriter(file, hash))
	err = write(buffered)
	if err == nil {
		err = errors.Join(buffered.Flush(), file.Sync())
	}
	info, statErr := file.Stat()
	if err := errors.Join(err, statErr, file.Close()); err != nil {
		return "", listedFile{}, errors.Join(err, f.root.Remove(name))
	}
	return name, listedFile{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: info.Size(), Modified: info.ModTime().UnixNano()}, nil
}

// errForeign means that a file which knoten did not write, or that someone changed, is in the way.
var errForeign = errors.New("a file that knoten did not write is in the way")

// put writes a file completely or not at all. It replaces only a file that is still as knoten wrote it. The caller sets
// everything in file that is not about its content.
func (f *exportFolder) put(file listedFile, write func(io.Writer) error) error {
	unfinished, written, err := f.writeUnfinished(write)
	if err != nil {
		return err
	}
	file.SHA256, file.Size, file.Modified = written.SHA256, written.Size, written.Modified
	if err := f.place(unfinished, file); err != nil {
		return errors.Join(err, f.root.Remove(unfinished))
	}
	f.files[file.Path] = file
	f.isChanged = true
	return nil
}

func (f *exportFolder) place(unfinished string, file listedFile) error {
	if err := f.note(file); err != nil {
		return err
	}
	previous, isListed := f.files[file.Path]
	if isListed {
		found, err := f.hashOf(file.Path)
		if err == nil && found == previous.SHA256 {
			return f.root.Rename(unfinished, file.Path)
		}
		if err == nil {
			return errForeign
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	err := f.root.Link(unfinished, file.Path) // Unlike a rename, it never replaces a file.
	if err == nil {
		return f.root.Remove(unfinished)
	}
	if _, statErr := f.root.Lstat(file.Path); statErr == nil {
		return errForeign
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return errors.Join(err, statErr)
	}
	return f.root.Rename(unfinished, file.Path) // USB sticks and some network drives have no links.
}

// note adds a line to the journal.
func (f *exportFolder) note(file listedFile) error {
	if f.journal == nil {
		journal, err := f.root.OpenFile(journalName, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		f.journal = journal
	}
	line, err := json.Marshal(file)
	if err != nil {
		return err
	}
	_, err = f.journal.Write(append(line, '\n'))
	return err
}

// remove deletes a file that is still as knoten wrote it.
func (f *exportFolder) remove(name string) error {
	found, err := f.hashOf(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if found != f.files[name].SHA256 {
			return errForeign
		}
		if err := f.root.Remove(name); err != nil {
			return err
		}
	}
	delete(f.files, name)
	f.isChanged = true
	return nil
}

// fileState says what became of a file since knoten wrote it.
type fileState int

const (
	fileSame fileState = iota
	fileChanged
	fileMissing
)

// state compares a file with the list. It reads the file only if its size or its date is another one.
func (f *exportFolder) state(name string) (fileState, error) {
	file := f.files[name]
	info, err := f.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fileMissing, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return fileChanged, nil
	}
	if info.Size() == file.Size && info.ModTime().UnixNano() == file.Modified {
		return fileSame, nil
	}
	if info.Size() != file.Size {
		return fileChanged, nil
	}
	found, err := f.hashOf(name)
	if err != nil {
		return 0, err
	}
	if found != file.SHA256 {
		return fileChanged, nil
	}
	file.Modified = info.ModTime().UnixNano()
	f.files[name] = file
	f.isChanged = true
	return fileSame, nil
}

// hashOf returns the hash of a file, or "" for something that is not a file, such as a link.
func (f *exportFolder) hashOf(name string) (string, error) {
	info, err := f.root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", nil
	}
	return hashFile(f.root, name)
}

func hashFile(root *os.Root, name string) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// scan returns the keys of all names in use, by path, and what knoten did not write. A folder ends with a slash.
func (f *exportFolder) scan() (used map[string]string, foreign []string, err error) {
	listed := map[string]bool{}
	used = map[string]string{}
	for name := range f.files {
		listed[name] = true
		used[nameKey(name)] = name
	}
	for _, folder := range []string{".", attachmentsFolder} {
		entries, err := fs.ReadDir(f.root.FS(), folder)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		for _, entry := range entries {
			name := path.Join(folder, entry.Name())
			if name == attachmentsFolder || entry.IsDir() && strings.HasPrefix(entry.Name(), ".") { // Obsidian and Git keep their own there.
				continue
			}
			if listed[name] || listed[norm.NFC.String(name)] { // Some systems store é as two characters.
				continue
			}
			if key := nameKey(name); used[key] == "" {
				used[key] = name
			}
			if entry.IsDir() {
				name += "/"
			}
			foreign = append(foreign, name)
		}
	}
	return used, foreign, nil
}

func hashOfText(text string) string {
	hash := sha256.Sum256([]byte(text))
	return hex.EncodeToString(hash[:])
}
