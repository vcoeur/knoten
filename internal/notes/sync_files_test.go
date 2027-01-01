package notes

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func hashOf(content string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(content))) }

func sharedFile(name, content string) SharedFile {
	return SharedFile{Attachment: Attachment{hashOf(content), name, "text/plain", int64(len(content))}}
}

func wantedFiles(t *testing.T, notebook *Notebook) []string {
	t.Helper()
	return allHashes(t, func(after string) ([]string, error) { return notebook.WantedFiles(t.Context(), Owner(), after, 2) })
}

func filesToSend(t *testing.T, notebook *Notebook, changedAfter int64) []string {
	t.Helper()
	return allHashes(t, func(after string) ([]string, error) {
		page, err := notebook.FilesToSend(t.Context(), Owner(), changedAfter, after, 2)
		if after != "" && page.Newest != 0 {
			t.Errorf("the page after %q has the change %d", after, page.Newest)
		}
		return page.Hashes, err
	})
}

func allHashes(t *testing.T, page func(after string) ([]string, error)) (all []string) {
	t.Helper()
	for after := ""; ; after = all[len(all)-1] {
		hashes, err := page(after)
		if must(t, hashes, err); len(hashes) == 0 {
			return all
		}
		all = append(all, hashes...)
	}
}

func moveFile(t *testing.T, from, to *Notebook, contentHash string) {
	t.Helper()
	file, err := from.SharedFile(t.Context(), Owner(), contentHash)
	must(t, file, err)
	var content bytes.Buffer
	read, err := from.ReadAttachment(t.Context(), Owner(), contentHash, &content)
	must(t, read, err)
	stored, err := to.ReceiveFile(t.Context(), Owner(), file, &content)
	if must(t, stored, err) != file.Attachment {
		t.Errorf("got %+v, want %+v", stored, file.Attachment)
	}
}

func sorted(hashes ...string) []string { return slices.Sorted(slices.Values(hashes)) }

func requireHashes(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, sorted(want...)) {
		t.Errorf("%s: got %v, want %v", what, got, sorted(want...))
	}
}

func TestWhichFilesToFetchAndToSend(t *testing.T) {
	notebook := newNotebook(t)
	a, b, c := hashOf("a"), hashOf("b"), hashOf("c")
	first := createNote(t, notebook, "First", "attachment:"+a+" attachment:"+b)
	createAs(t, notebook, Owner(), Content{Title: "Second", Body: "attachment:" + c}, true)
	edit(t, notebook, first.ID, Change{Body: pointer("attachment:" + a)}) // An earlier revision needs its file too.
	upload(t, notebook, Owner(), "unused", "unused")
	requireHashes(t, "wanted at first", wantedFiles(t, notebook), a, b, c)
	requireHashes(t, "nothing is here to send", filesToSend(t, notebook, 0))
	for _, content := range []string{"a", "b", "c"} {
		upload(t, notebook, Owner(), content, content)
	}
	requireHashes(t, "wanted at last", wantedFiles(t, notebook))
	page, err := notebook.FilesToSend(t.Context(), Owner(), 0, "", 1)
	latest := must(t, page, err).Newest
	requireHashes(t, "what waits", filesToSend(t, notebook, latest), a, b, c)
	current, err := notebook.Get(t.Context(), Owner(), first.ID)
	if err := notebook.Confirm(t.Context(), Owner(), first.ID, must(t, current, err).RevisionID, Position{}); err != nil {
		t.Fatal(err)
	}
	requireHashes(t, "after one note was confirmed", filesToSend(t, notebook, latest), c)
	requireHashes(t, "of what changed before that", filesToSend(t, notebook, latest-1), a, b, c)
	requireHashes(t, "of all notes", filesToSend(t, notebook, 0), a, b, c)
}

// The first round of a device goes through the files of all notes, page by page.
func TestManyRevisionsDoNotSlowTheListOfFiles(t *testing.T) {
	const revisions, pages, most = 50_000, 50, 2 * time.Second
	notebook := newNotebook(t)
	createNote(t, notebook, "Note", "")
	executeSQL(t, notebook, `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ?)
		INSERT INTO revisions (id, note_id, parent_withheld, created_at, note_created_at, author, unsent, hash, hidden, deleted, title, kind, aliases, properties, body)
		SELECT 'extra' || x, note_id, 0, 1, 1, author, 0, hash, 0, 0, title, kind, '[]', '{}', '' FROM revisions, c WHERE note_id <> '`+SchemaID+`'`, revisions)
	executeSQL(t, notebook, `INSERT INTO revision_attachments SELECT sequence, printf('%064x', sequence) FROM revisions`)
	executeSQL(t, notebook, `INSERT INTO attachments (hash, size, uploaded_at, name, media_type) SELECT hash, 0, 0, 'a', 'a/b' FROM revision_attachments`)
	started, after := time.Now(), ""
	for range pages {
		page, err := notebook.FilesToSend(t.Context(), Owner(), 0, after, 10)
		if must(t, page, err); len(page.Hashes) != 10 {
			t.Fatalf("a page has %d files", len(page.Hashes))
		}
		after = page.Hashes[9]
	}
	elapsed := time.Since(started)
	t.Logf("%v", elapsed)
	if elapsed > most {
		t.Errorf("%d pages took %v", pages, elapsed)
	}
}

func TestReceivedFilesAreChecked(t *testing.T) {
	notebook := newNotebook(t)
	content := strings.Repeat("0123456789", pieceSize/4)
	good := sharedFile("a.txt", content)
	long := strings.Repeat("n", MaxNameSize+1)
	with := func(change func(*SharedFile)) SharedFile { file := good; change(&file); return file }
	broken := errors.New("broken")
	for name, test := range map[string]struct {
		file    SharedFile
		content io.Reader
		want    error
	}{
		"other content":      {good, strings.NewReader("x" + content[1:]), ErrBadAttachment},
		"too short":          {good, strings.NewReader(content[1:]), ErrBadAttachment},
		"too long":           {good, strings.NewReader(content + "x"), ErrBadAttachment},
		"a wrong size":       {with(func(f *SharedFile) { f.Size++ }), strings.NewReader(content), ErrBadAttachment},
		"a negative size":    {with(func(f *SharedFile) { f.Size = -1 }), strings.NewReader(content), ErrBadAttachment},
		"a cut line":         {good, io.MultiReader(strings.NewReader(content[1:]), iotest.ErrReader(io.ErrUnexpectedEOF)), ErrIncomplete},
		"a broken line":      {good, io.MultiReader(strings.NewReader(content), iotest.ErrReader(broken)), broken},
		"no hash":            {with(func(f *SharedFile) { f.Hash = "" }), strings.NewReader(content), ErrBadAttachment},
		"a hash in capitals": {with(func(f *SharedFile) { f.Hash = strings.ToUpper(f.Hash) }), strings.NewReader(content), ErrBadAttachment},
		"a path":             {with(func(f *SharedFile) { f.Name = "../a" }), strings.NewReader(content), ErrBadAttachment},
		"no type":            {with(func(f *SharedFile) { f.MediaType = "" }), strings.NewReader(content), ErrBadAttachment},
		"a path of an agent": {with(func(f *SharedFile) { f.AgentName, f.AgentMediaType = "a/b", "text/plain" }), strings.NewReader(content), ErrBadAttachment},
		"half of a name":     {with(func(f *SharedFile) { f.AgentName = "a" }), strings.NewReader(content), ErrBadAttachment},
		"a long name":        {with(func(f *SharedFile) { f.AgentName, f.AgentMediaType = long, "text/plain" }), strings.NewReader(content), ErrTooLong},
	} {
		_, err := notebook.ReceiveFile(t.Context(), Owner(), test.file, test.content)
		requireError(t, name, err, test.want)
		if err != nil && len(err.Error()) > 2*MaxNameSize {
			t.Errorf("%s: the message has %d bytes", name, len(err.Error()))
		}
		if rows, pieces := countRows(t, notebook, "attachments"), countRows(t, notebook, "attachment_pieces"); rows+pieces != 0 {
			t.Fatalf("%s: %d attachments and %d pieces are left", name, rows, pieces)
		}
	}
	for _, file := range []SharedFile{good, sharedFile("empty", "")} {
		stored, err := notebook.ReceiveFile(t.Context(), Owner(), file, iotest.HalfReader(strings.NewReader(content[:file.Size])))
		if must(t, stored, err) != file.Attachment {
			t.Errorf("got %+v, want %+v", stored, file.Attachment)
		}
	}
	requireHealthy(t, notebook)

	// Again, with another name: nothing is written but the date, and the line is read to its end.
	executeSQL(t, notebook, `CREATE TRIGGER no_pieces BEFORE INSERT ON attachment_pieces BEGIN SELECT RAISE(ABORT, 'a piece was written'); END`)
	again, source := good, strings.NewReader(content)
	again.Name = "b.txt"
	stored, err := notebook.ReceiveFile(t.Context(), Owner(), again, source)
	if must(t, stored, err) != good.Attachment || source.Len() != 0 {
		t.Errorf("got %+v, and %d bytes were not read", stored, source.Len())
	}
}

// A file can come before its note, after it, or for a note that is hidden meanwhile.
func TestAgentsOnlySeeReceivedFilesOfVisibleNotes(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", WriteAccess)
	receive := func(name, content string) string {
		t.Helper()
		file, err := notebook.ReceiveFile(t.Context(), Owner(), sharedFile(name, content), strings.NewReader(content))
		return must(t, file, err).Hash
	}
	requireSeen := func(when, contentHash, wantName string) {
		t.Helper()
		found, err := notebook.Attachment(t.Context(), agent, contentHash)
		if wantName == "" {
			requireError(t, when, err, ErrNotFound)
			if errors.Is(err, ErrContentMissing) || err.Error() != fmt.Sprintf("attachment %s: %v", contentHash, ErrNotFound) {
				t.Errorf("%s: the agent learns that the file exists: %v", when, err)
			}
			_, err = notebook.Create(t.Context(), agent, Content{Title: "Guess", Body: "attachment:" + contentHash}, false)
			requireError(t, when+", in a note of the agent", err, ErrNotFound)
		} else if must(t, found, err).Name != wantName {
			t.Errorf("%s: the name is %q", when, found.Name)
		}
	}
	early := receive("early.pdf", "early")
	requireSeen("before any note", early, "")
	hidden := createAs(t, notebook, Owner(), Content{Title: "Hidden", Body: "attachment:" + early}, true)
	requireSeen("in a hidden note", early, "")
	edit(t, notebook, hidden.ID, Change{Hidden: pointer(false)})
	edit(t, notebook, hidden.ID, Change{Body: pointer("attachment:" + early + " again")})
	requireSeen("in a visible note", early, "early.pdf")
	edit(t, notebook, hidden.ID, Change{Hidden: pointer(true)})
	requireSeen("hidden again", early, "")

	createAs(t, notebook, Owner(), Content{Title: "Hidden and waiting", Body: "attachment:" + hashOf("late")}, true)
	requireSeen("a missing file of a hidden note", hashOf("late"), "")
	receive("late.pdf", "late")
	requireSeen("after it came", hashOf("late"), "")

	// The same content, which the agent has sent: neither what it sees nor the name may change when the file comes again.
	mine := upload(t, notebook, agent, "mine.pdf", "mine")
	receive("secret-diagnosis.pdf", "mine")
	requireSeen("its own upload", mine.Hash, "mine.pdf")
	receive("secret-diagnosis.pdf", "both")
	upload(t, notebook, agent, "guess.pdf", "both")
	requireSeen("its own upload of a received file", hashOf("both"), "guess.pdf")
}

// The name that an agent gave goes along, so agents on the other side do not see the one that the owner gave.
func TestNamesOfAgentsGoAlong(t *testing.T) {
	from, to := newNotebook(t), newNotebook(t)
	agent := Agent("robot", WriteAccess)
	reference := "attachment:" + upload(t, from, Owner(), "secret-diagnosis.pdf", "content").Hash
	createAs(t, from, Owner(), Content{Title: "Hidden", Body: reference}, true)
	mine := upload(t, from, agent, "mine.pdf", "content")
	moveFile(t, from, to, mine.Hash)
	_, err := to.Attachment(t.Context(), agent, mine.Hash)
	requireError(t, "without a note", err, ErrNotFound) // That an agent uploaded it elsewhere opens nothing here.
	createAs(t, to, Owner(), Content{Title: "Visible", Body: reference}, false)
	seen, err := to.Attachment(t.Context(), agent, mine.Hash)
	if must(t, seen, err).Name != "mine.pdf" {
		t.Errorf("an agent sees the name %q", seen.Name)
	}
	seen, err = to.Attachment(t.Context(), Owner(), mine.Hash)
	if must(t, seen, err).Name != "secret-diagnosis.pdf" {
		t.Errorf("the owner sees the name %q", seen.Name)
	}
}

func TestMissingFilesHaveAStateOfTheirOwn(t *testing.T) {
	notebook := newNotebook(t)
	agent := Agent("robot", ReadAccess)
	visible, hidden := hashOf("visible"), hashOf("hidden")
	createNote(t, notebook, "Visible", "attachment:"+visible)
	createAs(t, notebook, Owner(), Content{Title: "Hidden", Body: "attachment:" + hidden}, true)
	for _, test := range []struct {
		viewer      Viewer
		contentHash string
		isNamed     bool
	}{{Owner(), visible, true}, {Owner(), hidden, true}, {Owner(), hashOf("nobody"), false}, {Owner(), strings.ToUpper(visible), true},
		{agent, visible, true}, {agent, hidden, false}, {agent, hashOf("nobody"), false}} {
		_, err := notebook.ReadAttachment(t.Context(), test.viewer, test.contentHash, io.Discard)
		requireError(t, test.contentHash, err, ErrNotFound)
		if errors.Is(err, ErrContentMissing) != test.isNamed {
			t.Errorf("%+v, %s: got %v", test.viewer, test.contentHash, err)
		}
	}
	requireHealthy(t, notebook)
	if err := notebook.Repair(t.Context(), Owner()); err != nil {
		t.Fatal(err)
	}
	requireHashes(t, "after a repair", wantedFiles(t, notebook), visible, hidden)
}

// The device does not send what the server has, so the server must keep it until the note comes.
func TestAKnownFileIsKeptForItsNote(t *testing.T) {
	notebook := newNotebook(t)
	clock := time.UnixMilli(1_800_000_000_000)
	notebook.now = func() time.Time { return clock }
	asked, sent, forgotten := upload(t, notebook, Owner(), "a", "asked"), upload(t, notebook, Owner(), "b", "sent"), upload(t, notebook, Owner(), "c", "forgotten")
	clock = clock.Add(2 * UsualUnusedAge)
	hashes := []string{hashOf("z"), asked.Hash, hashOf("y"), hashOf("z")}
	missing, err := notebook.MissingFiles(t.Context(), Owner(), hashes)
	if must(t, missing, err); !slices.Equal(missing, []string{hashes[0], hashes[2]}) {
		t.Errorf("missing are %v", missing)
	}
	again, err := notebook.ReceiveFile(t.Context(), Owner(), sharedFile("b", "sent"), strings.NewReader("sent"))
	must(t, again, err)
	removed, err := notebook.RemoveUnusedAttachments(t.Context(), Owner(), clock.Add(time.Minute-UsualUnusedAge))
	if must(t, removed, err) != 1 {
		t.Errorf("%d were removed", removed)
	}
	for contentHash, isKept := range map[string]bool{asked.Hash: true, sent.Hash: true, forgotten.Hash: false} {
		if _, err := notebook.Attachment(t.Context(), Owner(), contentHash); (err == nil) != isKept {
			t.Errorf("%s: %v", contentHash, err)
		}
	}
	missing, err = notebook.MissingFiles(t.Context(), Owner(), nil)
	if must(t, missing, err); len(missing) != 0 {
		t.Errorf("of no files, %v are missing", missing)
	}
	_, err = notebook.MissingFiles(t.Context(), Owner(), []string{strings.Repeat("x", 100_000)})
	requireError(t, "not a hash", err, ErrBadAttachment)
	if len(err.Error()) > 2*MaxNameSize {
		t.Errorf("the message has %d bytes", len(err.Error()))
	}
}
