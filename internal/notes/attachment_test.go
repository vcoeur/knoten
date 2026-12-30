package notes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/vcoeur/knoten/internal/store"
)

func countRows(t *testing.T, notebook *Notebook, table string) (count int) {
	t.Helper()
	err := notebook.read(t.Context(), Owner(), func(s *session) error {
		return s.queryRow(`SELECT count(*) FROM ` + table).Scan(&count)
	})
	return must(t, count, err)
}

func TestAttachmentsComeBackUnchanged(t *testing.T) {
	notebook := newNotebook(t)
	random := rand.NewChaCha8([32]byte{1})
	for _, size := range []int{0, 1, pieceSize - 1, pieceSize, pieceSize + 1, 3*pieceSize + 5} {
		content := make([]byte, size)
		random.Read(content)
		added, err := notebook.AddAttachment(t.Context(), Owner(), "Photo é.jpg", "image/jpeg", iotest.HalfReader(bytes.NewReader(content)))
		want := Attachment{fmt.Sprintf("%x", sha256.Sum256(content)), "Photo é.jpg", "image/jpeg", int64(size)}
		if must(t, added, err) != want {
			t.Errorf("got %+v, want %+v", added, want)
		}
		rows := countRows(t, notebook, "attachment_pieces")
		again, err := notebook.AddAttachment(t.Context(), Owner(), "other.jpg", "", bytes.NewReader(content))
		if must(t, again, err) != want || countRows(t, notebook, "attachment_pieces") != rows {
			t.Errorf("%d bytes were stored twice: %+v", size, again)
		}
		var read bytes.Buffer
		found, err := notebook.ReadAttachment(t.Context(), Owner(), strings.ToUpper(added.Hash), &read)
		if must(t, found, err) != want || !bytes.Equal(read.Bytes(), content) {
			t.Errorf("%d bytes came back different", size)
		}
	}
	requireHealthy(t, notebook)
}

func TestFailedUploadsLeaveNothing(t *testing.T) {
	notebook := newNotebook(t)
	broken := errors.New("broken")
	long := bytes.NewReader(make([]byte, 2*pieceSize))
	_, err := notebook.AddAttachment(t.Context(), Owner(), "a", "", io.MultiReader(long, iotest.ErrReader(broken)))
	requireError(t, "a source that fails", err, broken)
	ctx, cancel := context.WithCancel(t.Context())
	_, err = notebook.AddAttachment(ctx, Owner(), "a", "", io.MultiReader(bytes.NewReader(make([]byte, 2*pieceSize)), cancelling(cancel)))
	requireError(t, "a cancelled upload", err, context.Canceled)
	for _, file := range [][2]string{{"", ""}, {"..", ""}, {"a/b", ""}, {`a\b`, ""}, {"a\nb", ""}, {"\xff", ""}, {"a", "not a type"}} {
		_, err = notebook.AddAttachment(t.Context(), Owner(), file[0], file[1], strings.NewReader("x"))
		requireError(t, fmt.Sprintf("%q", file), err, ErrBadAttachment)
	}
	const typeStart = "image/png; name="
	tooLong := strings.Repeat("n", MaxNameSize+1)
	err = notebook.write(t.Context(), Owner(), owner, func(*session) error { // They must be refused without waiting for this one.
		for _, file := range [][2]string{{tooLong, ""}, {"a", typeStart + tooLong[len(typeStart):]}} {
			_, err := notebook.AddAttachment(t.Context(), Owner(), file[0], file[1], strings.NewReader("x"))
			requireError(t, fmt.Sprintf("%.30q", file), err, ErrTooLong)
		}
		return nil
	})
	must(t, 0, err)
	if rows, pieces := countRows(t, notebook, "attachments"), countRows(t, notebook, "attachment_pieces"); rows+pieces != 0 {
		t.Errorf("%d attachments and %d pieces are left", rows, pieces)
	}
}

// cancelling is a source that cancels its own upload and then gives one more byte.
type cancelling context.CancelFunc

func (c cancelling) Read(buffer []byte) (int, error) {
	c()
	buffer[0] = 1
	return 1, io.EOF
}

func TestRemoveUnusedAttachments(t *testing.T) {
	notebook := newNotebook(t)
	clock := time.UnixMilli(1_800_000_000_000)
	notebook.now = func() time.Time { return clock }
	add := func(content string) string {
		added, err := notebook.AddAttachment(t.Context(), Owner(), "file", "", strings.NewReader(content))
		return must(t, added, err).Hash
	}
	inBody, inHistory, inProperties, inCode, inTrash, unused := add("1"), add("2"), add("3"), add("4"), add("5"), add("6")
	properties, err := ParseProperties([]byte(`{"cover":["attachment:` + inProperties + `"]}`))
	must(t, properties, err)
	note := createAs(t, notebook, Owner(), Content{Title: "A", Body: "attachment:" + inHistory, Properties: properties}, false)
	edit(t, notebook, note.ID, Change{Body: pointer("![x](ATTACHMENT:" + strings.ToUpper(inBody) + ") `attachment:" + inCode + "`")})
	trashed := deleteNote(t, notebook, createNote(t, notebook, "B", "attachment:"+inTrash).ID)
	executeSQL(t, notebook, `INSERT INTO attachments (size, uploaded_at, name, media_type) VALUES (0, ?, 'killed upload', 'a/b')`, clock.UnixMilli())
	executeSQL(t, notebook, `DELETE FROM revision_attachments WHERE hash = ?`, inHistory) // The text counts, not this table.

	remove := func(uploadedBefore time.Time, want int) {
		t.Helper()
		if removed, err := notebook.RemoveUnusedAttachments(t.Context(), Owner(), uploadedBefore); must(t, removed, err) != want {
			t.Errorf("%d removed, want %d", removed, want)
		}
	}
	remove(clock, 0)
	remove(clock.Add(time.Millisecond), 2)
	for _, hash := range []string{inBody, inHistory, inProperties, inCode, inTrash} {
		if _, err := notebook.ReadAttachment(t.Context(), Owner(), hash, io.Discard); err != nil {
			t.Error(err)
		}
	}
	_, err = notebook.Attachment(t.Context(), Owner(), unused)
	requireError(t, "an unused attachment", err, ErrNotFound)

	if err := notebook.Purge(t.Context(), Owner(), trashed.ID, trashed.RevisionID); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Hour)
	add("5") // Uploaded again for a note that is still being written.
	remove(clock, 0)
	remove(clock.Add(time.Millisecond), 1)
}

func TestReadingADamagedAttachmentFails(t *testing.T) {
	notebook := newNotebook(t)
	added, err := notebook.AddAttachment(t.Context(), Owner(), "a", "", bytes.NewReader(make([]byte, pieceSize+10)))
	must(t, added, err)
	note := createNote(t, notebook, "A", "attachment:"+added.Hash)
	for _, damage := range []string{
		`UPDATE attachment_pieces SET bytes = CAST(zeroblob(9) || x'01' AS BLOB) WHERE position = 1`,
		`DELETE FROM attachment_pieces WHERE position = 1`,
		`UPDATE attachments SET size = 5`,
	} {
		executeSQL(t, notebook, damage)
		_, err := notebook.ReadAttachment(t.Context(), Owner(), added.Hash, io.Discard)
		requireError(t, damage, err, store.ErrDamaged)
		problems, err := notebook.Check(t.Context(), Owner())
		if must(t, problems, err); len(problems) != 1 || problems[0].NoteID != note.ID || problems[0].Repairable || !strings.Contains(problems[0].Detail, added.Hash) {
			t.Errorf("%s: Check found %+v", damage, problems)
		}
	}
}

func TestAttachmentsAreNeverHeldWhole(t *testing.T) {
	notebook := newNotebook(t)
	const size = 40 << 20
	peak := &peakMemory{}
	source := io.TeeReader(io.LimitReader(rand.NewChaCha8([32]byte{2}), size), peak)
	added, err := notebook.AddAttachment(t.Context(), Owner(), "large", "", source)
	must(t, added, err)
	if _, err := notebook.ReadAttachment(t.Context(), Owner(), added.Hash, peak); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d MB moved twice with at most %d MB in memory", size>>20, peak.most>>20)
	if peak.most > size {
		t.Errorf("at most %d MB in memory", peak.most>>20)
	}
}

// peakMemory looks at the memory in use as data passes.
type peakMemory struct{ passed, most uint64 }

func (p *peakMemory) Write(data []byte) (int, error) {
	if p.passed%(1<<20) == 0 {
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		p.most = max(p.most, memory.HeapInuse)
	}
	p.passed += uint64(len(data))
	return len(data), nil
}

func upload(t *testing.T, notebook *Notebook, viewer Viewer, name, content string) Attachment {
	t.Helper()
	added, err := notebook.AddAttachment(t.Context(), viewer, name, "", strings.NewReader(content))
	return must(t, added, err)
}

// The owner's name for a file of a hidden note must not reach an agent that has the same file.
func TestNamesOfHiddenFilesStayHidden(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	reference := "attachment:" + upload(t, notebook, Owner(), "secret-diagnosis.pdf", "content").Hash
	createAs(t, notebook, Owner(), Content{Title: "Hidden", Body: reference}, true)
	mine := upload(t, notebook, agent, "mine.pdf", "content")
	first := createAs(t, notebook, agent, Content{Title: "First", Body: reference}, false)
	second := createAs(t, notebook, agent, Content{Title: "Second", Body: reference}, false)
	requireName := func(when, want string) {
		t.Helper()
		found, err := notebook.Attachment(t.Context(), agent, mine.Hash)
		if want == "" {
			requireError(t, when, err, ErrNotFound)
		} else if must(t, found, err).Name != want {
			t.Errorf("%s: an agent sees the name %q", when, found.Name)
		}
	}
	requireName("at first", "mine.pdf")
	edit(t, notebook, first.ID, Change{Hidden: pointer(true)})
	requireName("one of two notes is hidden", "mine.pdf")
	edit(t, notebook, second.ID, Change{Hidden: pointer(true)})
	requireName("both are hidden", "")
	edit(t, notebook, second.ID, Change{Hidden: pointer(false)})
	requireName("one is shown again", "mine.pdf")
	edit(t, notebook, second.ID, Change{Hidden: pointer(true)})
	upload(t, notebook, agent, "again.pdf", "content") // The first name would show that the file is still here.
	requireName("uploaded again", "again.pdf")
}

// A file can be missing from the database. A note that has had it can still be changed, but nobody else learns of it.
func TestANoteKeepsALinkToAMissingFile(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	reference := "attachment:" + upload(t, notebook, Owner(), "a.pdf", "content").Hash
	note := createNote(t, notebook, "Note", reference)
	secret := createAs(t, notebook, Owner(), Content{Title: "Secret", Body: "attachment:" + upload(t, notebook, Owner(), "b.pdf", "secret").Hash}, true)
	executeSQL(t, notebook, `DELETE FROM attachments`)
	appended, err := notebook.Append(t.Context(), agent, note.ID, "more")
	must(t, appended, err)
	for name, text := range map[string]string{"the file of another note": reference, "that of a hidden one": secret.Body} {
		_, err := notebook.Create(t.Context(), agent, Content{Title: name, Body: text}, false)
		requireError(t, name, err, ErrNotFound)
	}
	_, err = notebook.Edit(t.Context(), agent, note.ID, appended.RevisionID, Change{Body: pointer(reference + " " + secret.Body)})
	requireError(t, "one of its own and one of a hidden note", err, ErrNotFound)
}

// Otherwise an agent could find out which files its note had while it was hidden.
func TestOnlyVisibleRevisionsAllowAMissingFile(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	seen := "attachment:" + upload(t, notebook, Owner(), "a.pdf", "content").Hash
	secret := "attachment:" + upload(t, notebook, Owner(), "b.pdf", "secret").Hash
	note := createNote(t, notebook, "Note", seen)
	for _, change := range []Change{{Hidden: pointer(true)}, {Body: &secret}, {Body: pointer("plain")}, {Hidden: pointer(false)}} {
		note = edit(t, notebook, note.ID, change)
	}
	executeSQL(t, notebook, `DELETE FROM attachments`)
	_, err := notebook.Edit(t.Context(), agent, note.ID, note.RevisionID, Change{Body: &secret})
	requireError(t, "the file of a hidden revision", err, ErrNotFound)
	edited, err := notebook.Edit(t.Context(), agent, note.ID, note.RevisionID, Change{Body: &seen})
	must(t, edited, err)
}

// If only the files that hidden notes use stayed, an agent could find out which files these are.
func TestCleaningUpTreatsAllFilesOfAgentsAlike(t *testing.T) {
	notebook := newNotebook(t)
	clock := time.UnixMilli(1_800_000_000_000)
	notebook.now = func() time.Time { return clock }
	agent := Agent("robot", WriteAccess)
	createAs(t, notebook, Owner(), Content{Title: "Hidden", Body: "attachment:" + upload(t, notebook, Owner(), "s", "in a hidden note").Hash}, true)
	guess := upload(t, notebook, agent, "a", "in a hidden note")
	unused := upload(t, notebook, agent, "b", "nowhere")
	used := upload(t, notebook, agent, "c", "in a visible note")
	createAs(t, notebook, agent, Content{Title: "Visible", Body: "attachment:" + used.Hash}, false)
	clock = clock.Add(time.Hour)
	recent := upload(t, notebook, agent, "d", "recent")
	upload(t, notebook, Owner(), "s", "in a hidden note") // The owner's upload must not make the agent's look recent.
	removed, err := notebook.RemoveUnusedAttachments(t.Context(), Owner(), clock)
	if must(t, removed, err) != 1 {
		t.Errorf("%d removed, want 1", removed)
	}
	for name, file := range map[string]Attachment{"a guessed file": guess, "an unused file": unused} {
		_, err := notebook.Attachment(t.Context(), agent, file.Hash)
		requireError(t, name, err, ErrNotFound)
	}
	for _, file := range []Attachment{used, recent} {
		if _, err := notebook.Attachment(t.Context(), agent, file.Hash); err != nil {
			t.Error(err)
		}
	}
	if _, err := notebook.ReadAttachment(t.Context(), Owner(), guess.Hash, io.Discard); err != nil {
		t.Error(err)
	}
}

// interrupted gives a first part, does something, and gives the rest.
type interrupted struct {
	parts   []string
	between func()
}

func (r *interrupted) Read(buffer []byte) (int, error) {
	if len(r.parts) == 0 {
		return 0, io.EOF
	}
	if len(r.parts) == 1 {
		r.between()
	}
	length := copy(buffer, r.parts[0])
	r.parts = r.parts[1:]
	return length, nil
}

func TestCleaningUpDuringAnUpload(t *testing.T) {
	notebook := newNotebook(t)
	var other Attachment
	source := &interrupted{parts: []string{strings.Repeat("a", pieceSize), "rest"}, between: func() {
		removed, err := notebook.RemoveUnusedAttachments(t.Context(), Owner(), time.Now().Add(time.Hour))
		if must(t, removed, err) != 1 {
			t.Errorf("%d removed, want 1", removed)
		}
		other = upload(t, notebook, Owner(), "other", "content of the other")
	}}
	if _, err := notebook.AddAttachment(t.Context(), Owner(), "a", "", source); err == nil {
		t.Error("the upload whose start was removed succeeded")
	}
	var content bytes.Buffer
	if _, err := notebook.ReadAttachment(t.Context(), Owner(), other.Hash, &content); err != nil || content.String() != "content of the other" {
		t.Errorf("the other upload reads as %q, %v", content.String(), err)
	}
	requireHealthy(t, notebook)
}

func TestUploadingAgainRepairsAnAttachment(t *testing.T) {
	notebook := newNotebook(t)
	content := strings.Repeat("good", pieceSize)
	added := upload(t, notebook, Owner(), "photo.jpg", content)
	executeSQL(t, notebook, `UPDATE attachment_pieces SET bytes = x'00' WHERE position = 1`)
	executeSQL(t, notebook, `UPDATE attachments SET size = 7`)
	if again := upload(t, notebook, Owner(), "copy.jpg", content); again != added {
		t.Errorf("got %+v, want %+v", again, added)
	}
	var read strings.Builder
	if _, err := notebook.ReadAttachment(t.Context(), Owner(), added.Hash, &read); err != nil || read.String() != content {
		t.Errorf("%d bytes, %v", read.Len(), err)
	}
	if rows := countRows(t, notebook, "attachments"); rows != 1 {
		t.Errorf("%d rows", rows)
	}
	requireHealthy(t, notebook)
}

// uploadingAgain uploads the content that is being read once the first piece has arrived.
type uploadingAgain struct {
	strings.Builder
	upload func()
}

func (w *uploadingAgain) Write(piece []byte) (int, error) {
	if w.Len() == 0 {
		w.upload()
	}
	return w.Builder.Write(piece)
}

func TestReadingWhileTheSameFileIsUploaded(t *testing.T) {
	notebook := newNotebook(t)
	content := strings.Repeat("good", pieceSize)
	added := upload(t, notebook, Owner(), "a", content)
	destination := &uploadingAgain{upload: func() { upload(t, notebook, Owner(), "a", content) }}
	if _, err := notebook.ReadAttachment(t.Context(), Owner(), added.Hash, destination); err != nil || destination.String() != content {
		t.Errorf("%d bytes, %v", destination.Len(), err)
	}
}

func TestCleaningUpWhileANoteIsSaved(t *testing.T) {
	notebook := newNotebook(t)
	file, unused := upload(t, notebook, Owner(), "a", "content"), upload(t, notebook, Owner(), "b", "other")
	later := time.Now().Add(time.Hour)
	candidates, err := notebook.findUnusedAttachments(t.Context(), later)
	if must(t, candidates, err); len(candidates) != 2 {
		t.Errorf("%d are unused, want 2", len(candidates))
	}
	createNote(t, notebook, "User", "attachment:"+file.Hash)
	removed, err := notebook.removeIfStillUnused(t.Context(), candidates, later)
	if must(t, removed, err) != 1 {
		t.Errorf("%d removed, want 1", removed)
	}
	_, err = notebook.Attachment(t.Context(), Owner(), unused.Hash)
	requireError(t, "the unused one", err, ErrNotFound)
	_, err = notebook.Attachment(t.Context(), Owner(), file.Hash)
	must(t, file, err)
}

// Whether a note had a file while it was hidden must not show when it is hidden again.
func TestHidingANoteAgain(t *testing.T) {
	for name, whileHidden := range map[string]string{"with the file": fmt.Sprintf("attachment:%x", sha256.Sum256([]byte("content"))), "without it": "plain"} {
		notebook := newNotebook(t)
		upload(t, notebook, Owner(), "secret.pdf", "content")
		note := createNote(t, notebook, "Note", "plain")
		for _, change := range []Change{{Hidden: pointer(true)}, {Body: &whileHidden}, {Body: pointer("plain ")}, {Hidden: pointer(false)}} {
			edit(t, notebook, note.ID, change)
		}
		agent := Agent("robot", WriteAccess)
		mine := upload(t, notebook, agent, "mine.pdf", "content")
		edit(t, notebook, note.ID, Change{Hidden: pointer(true)})
		if _, err := notebook.Attachment(t.Context(), agent, mine.Hash); err != nil {
			t.Errorf("hidden before %s: %v", name, err)
		}
	}
}
