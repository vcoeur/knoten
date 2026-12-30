package sync

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/server"
)

const getFilePath = "GET /api/v1/sync/files/"

// countFiles returns how many files a device has fetched.
func (d *device) countFetched() (count int) {
	for _, asked := range d.line.all() {
		if strings.HasPrefix(asked, getFilePath) {
			count++
		}
	}
	return count
}

func TestDevicesExchangeFiles(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	large := strings.Repeat("0123456789abcdef", 40_000) // More than two of the pieces in which a file is stored.
	contents := map[string]string{"empty.txt": "", "bark.txt": "Brown", "rings.txt": large}
	for name, content := range contents {
		createIn(t, a.book, "About "+name, "See "+attachIn(t, a.book, name, content)+".")
	}
	// The same file in two notes goes once, and a file that no note names does not go at all.
	createIn(t, a.book, "Again", "See "+attachIn(t, a.book, "other name.txt", "Brown")+".")
	attachIn(t, a.book, "unused.txt", "Nobody names this")
	if result := a.sync(); result.FilesSent != 3 || result.NotesSent != 4 {
		t.Errorf("the laptop sent %+v", result)
	}
	if result := b.sync(); result.FilesReceived != 3 || result.NotesReceived != 4 {
		t.Errorf("the phone got %+v", result)
	}
	for name, content := range contents {
		for _, book := range []*notes.Notebook{s.notes, b.book} {
			if got := contentIn(t, book, hashOf(content)); got != content {
				t.Errorf("%s has %d bytes that start with %.40q", name, len(got), got)
			}
		}
		if file := check(b.book.Attachment(t.Context(), notes.Owner(), hashOf(content)))(t); file.Name != name && content != "Brown" {
			t.Errorf("%s is called %q", name, file.Name)
		}
	}
	if _, err := s.notes.Attachment(t.Context(), notes.Owner(), hashOf("Nobody names this")); err == nil {
		t.Error("the server has a file that no note names")
	}
	s.requireSame(a, b)
	a.requireQuiet() // It asks once more, because only that tells that the files arrived.
	a.requireQuiet()
	b.requireQuiet()
	if asked := a.line.all(); len(asked) != 2 { // From then on, the files are only asked about again when a note changes.
		t.Errorf("the laptop asked %v", asked)
	}

	// A file that the phone adds to a note of the laptop comes back.
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.sync()
	b.sync()
	writeIn(t, b.book, tree.ID, "An oak. "+attachIn(t, b.book, "leaf.txt", "Green"))
	b.sync()
	a.line.calm()
	if result := a.sync(); result.FilesReceived != 1 || a.countFetched() != 1 {
		t.Errorf("the laptop got %+v with %v", result, a.line.all())
	}
	s.requireSame(a, b)

	b.requireQuiet() // It asks whether its file arrived.

	// A text can name a file that nobody has. That is no error, and it is asked about in each round.
	createIn(t, a.book, "Lost", "See [gone](attachment:"+hashOf("gone")+").")
	a.sync()
	b.line.calm()
	if result := b.sync(); result.FilesReceived != 0 || b.countFetched() != 0 || b.line.count(missingPath) != 1 {
		t.Errorf("the phone got %+v with %v", result, b.line.all())
	}
	if status := check(b.Status(t.Context()))(t); status.FilesToReceive != 1 {
		t.Errorf("the phone waits for %+v", status)
	}
	s.requireSame(a, b)
}

// A hidden note is sent before its files, and confirmed. Its files must still follow, in the same round.
func TestTheFileOfAHiddenNoteFollowsIt(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Tree", "An oak. "+attachIn(t, a.book, "bark.txt", "Brown"))
	a.sync()
	a.requireQuiet() // Every file has arrived, so from now on only the files of changed notes are looked at.

	diary := check(a.book.Create(t.Context(), notes.Owner(), notes.Content{Title: "Diary", Body: attachIn(t, a.book, "page.txt", "Nobody reads this")}, true))(t)
	a.line.set(func(number int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v1/sync/files" {
			status := check(a.Status(t.Context()))(t)
			if got, err := s.notes.Get(t.Context(), notes.Owner(), diary.ID); err != nil || !got.Hidden || status.NotesToSend != 0 {
				t.Errorf("when its file is sent, the note is %+v, %v on the server, and the laptop waits for %+v", got, err, status)
			}
		}
		return nil, nil
	}, nil)
	result := check(a.Round(t.Context()))(t)
	if result.FilesSent != 1 || result.NotesSent != 1 || a.line.count(filePath) != 1 {
		t.Errorf("the round did %+v with %v", result, a.line.all())
	}
	if got := contentIn(t, s.notes, hashOf("Nobody reads this")); got != "Nobody reads this" {
		t.Errorf("the server has %q", got)
	}
	a.requireQuiet()
}

// A server could answer with another file than the one that was asked for, whose content fits its own hash.
func TestAFileThatIsNotTheOneAskedFor(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "bark.txt", "Brown")+" and "+attachIn(t, a.book, "leaf.txt", "Green"))
	a.sync()
	asked, other := hashOf("Brown"), hashOf("Green")
	b.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/sync/files/"+asked {
			return nil, nil
		}
		elsewhere := request.Clone(request.Context())
		elsewhere.URL.Path = "/api/v1/sync/files/" + other
		return b.line.inner.RoundTrip(elsewhere)
	}, nil)
	result := check(b.Round(t.Context()))(t)
	if result.FilesReceived != 1 || len(result.Waiting) != 1 || result.Waiting[0].FileHash != asked || result.Waiting[0].Kind != "bad_changes" ||
		result.RetryAfter != 0 {
		t.Errorf("the round did %+v", result)
	}
	if got := contentIn(t, b.book, asked); !strings.HasPrefix(got, "error") {
		t.Errorf("under the hash that was asked for, the phone has %q", got)
	}
	b.line.calm()
	b.goForward(firstPause)
	if result := b.sync(); result.FilesReceived != 1 {
		t.Errorf("afterwards: %+v", result)
	}
	s.requireSame(a, b)
}

// A file whose content does not fit its hash is not kept. The same would come again, so it is not fetched in every round.
func TestAFileThatArrivesDamaged(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	content := strings.Repeat("0123456789abcdef", 1000)
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "bark.txt", content))
	a.sync()
	b.line.set(nil, func(_ int, request *http.Request, answer *http.Response) (*http.Response, error) {
		if request.Method != http.MethodGet || !strings.HasPrefix(request.URL.Path, "/api/v1/sync/files/") {
			return answer, nil
		}
		body := check(io.ReadAll(answer.Body))(t)
		answer.Body.Close()
		body[len(body)-1] ^= 1
		return answerWith(request, http.StatusOK, string(body)), nil
	})
	for round := range 2 {
		result := check(b.Round(t.Context()))(t)
		if len(result.Waiting) != 1 || result.FilesReceived != 0 || result.RetryAfter != 0 || b.countFetched() != 1 {
			t.Fatalf("round %d did %+v with %v", round, result, b.line.all())
		}
		if waiting := result.Waiting[0]; waiting.FileHash != hashOf(content) || waiting.ToServer || waiting.Kind != "damaged" || !waiting.NeedsOwner || waiting.Reason == "" {
			t.Errorf("round %d: what waits is %+v", round, waiting)
		}
	}
	// A day later it is fetched again, and the line is good by then.
	b.now = func() time.Time { return time.Now().Add(refusalLasts + time.Minute) }
	b.line.calm()
	if result := b.sync(); result.FilesReceived != 1 {
		t.Errorf("a day later: %+v", result)
	}
	s.requireSame(a, b)
}

// The server says how large a file is, so the device takes none that leaves too little free space on its disk.
func TestAFileThatLeavesTooLittleFreeSpace(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "bark.txt", "Brown"))
	a.sync()
	b.freeSpace = math.MaxUint64 // No disk has so much.
	result := check(b.Round(t.Context()))(t)
	if result.NotesReceived != 1 || result.FilesReceived != 0 || len(result.Waiting) != 1 || result.RetryAfter != 0 {
		t.Fatalf("the round did %+v", result)
	}
	if waiting := result.Waiting[0]; waiting.FileHash != hashOf("Brown") || waiting.ToServer || waiting.Kind != exchange.KindDiskFull || !waiting.NeedsOwner {
		t.Errorf("what waits is %+v", waiting)
	}
	if got := contentIn(t, b.book, hashOf("Brown")); !strings.HasPrefix(got, "error") {
		t.Errorf("the phone has %q", got)
	}
	b.freeSpace = usualFreeSpace
	b.goForward(firstPause)
	if result := b.sync(); result.FilesReceived != 1 {
		t.Errorf("with room again: %+v", result)
	}
	s.requireSame(a, b)
}

func TestAFileThatIsTooLargeForTheServer(t *testing.T) {
	s := newSite(t, func(options *server.Options) { options.MaxUpload = 1000 })
	a, b := s.device("laptop"), s.device("phone")
	large := strings.Repeat("x", 1001)
	createIn(t, a.book, "Large", "See "+attachIn(t, a.book, "large.txt", large))
	createIn(t, a.book, "Small", "See "+attachIn(t, a.book, "small.txt", strings.Repeat("y", 1000)))
	for round := range 2 {
		a.line.calm()
		result := check(a.Round(t.Context()))(t)
		if len(result.Waiting) != 1 || result.MoreWaiting != 0 {
			t.Fatalf("round %d leaves %+v", round, result)
		}
		waiting := result.Waiting[0]
		if waiting.FileHash != hashOf(large) || waiting.NoteID != "" || !waiting.ToServer || waiting.Kind != "over_limit" || !waiting.NeedsOwner ||
			!strings.Contains(waiting.Reason, "1001") {
			t.Errorf("round %d: what waits is %+v", round, waiting)
		}
		// The file is not even sent, and it stops nothing else.
		if result.Again || result.RetryAfter != 0 || a.line.count(filePath) != 1-round || result.NotesSent != 2*(1-round) {
			t.Errorf("round %d did %+v with %v", round, result, a.line.all())
		}
	}
	if result := check(b.Round(t.Context()))(t); result.NotesReceived != 2 || result.FilesReceived != 1 || len(result.Waiting) != 0 {
		t.Errorf("the phone got %+v", result)
	}
	s.requireSameNotes(a, b)
}

// requireNoPause requires that nothing has a pause any more, after a round has found that everything arrived.
func (d *device) requireNoPause() {
	d.Helper()
	for key, left := range d.leftAlone {
		if d.now().Before(left.until) {
			d.Errorf("%s: %s still has a pause of %v", d.name, key, left.until.Sub(d.now()))
		}
	}
}

// refuseLargeFiles makes the line answer as a proxy that takes no body of more than 1000 bytes.
func (d *device) refuseLargeFiles() {
	d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/sync/files" || request.ContentLength <= 1000 {
			return nil, nil
		}
		return answerWith(request, http.StatusRequestEntityTooLarge, "<html>Request entity too large</html>"), nil
	}, nil)
}

// A file that cannot be sent is tried less and less often, and slows neither the notes nor the other files.
func TestAPostponedFileSlowsNothing(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	photo := strings.Repeat("x", 2000)
	createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "photo.jpg", photo)+" and "+attachIn(t, a.book, "bark.txt", "Brown"))
	a.refuseLargeFiles()
	var triedAfter []int
	for minute := range 130 {
		before := a.line.count(filePath)
		result := check(a.Round(t.Context()))(t)
		if len(result.Waiting) != 1 || result.RetryAfter != 0 || result.Again || result.NeedOwner != 0 {
			t.Fatalf("after %d minutes, the round did %+v", minute, result)
		}
		waiting := result.Waiting[0]
		if waiting.FileHash != hashOf(photo) || !waiting.ToServer || !strings.Contains(waiting.Reason, "413") {
			t.Fatalf("after %d minutes, what waits is %+v", minute, waiting)
		}
		if a.line.count(filePath)-before > result.FilesSent {
			triedAfter = append(triedAfter, minute)
		}
		if minute < 5 { // A change has a round at once, in which the file has its pause or not.
			createIn(t, a.book, fmt.Sprintf("Leaf %d", minute), "Green. "+attachIn(t, a.book, "leaf.txt", fmt.Sprintf("Green %d", minute)))
			before = a.line.count(filePath)
			if again := check(a.Round(t.Context()))(t); again.NotesSent != 1 || again.FilesSent != 1 || again.RetryAfter != 0 || a.line.count(filePath) != before+1 {
				t.Fatalf("after %d minutes and a change, the round did %+v", minute, again)
			}
		}
		a.goForward(time.Minute)
	}
	if want := []int{0, 1, 3, 7, 15, 31, 63, 123}; !slices.Equal(triedAfter, want) {
		t.Errorf("the file was tried after %v minutes, want %v", triedAfter, want)
	}
	a.line.calm()
	a.goForward(longestPause)
	if result := a.sync(); result.FilesSent != 1 {
		t.Errorf("once the proxy lets it pass, the sync did %+v", result)
	}
	a.requireQuiet()
	a.requireNoPause()
	s.requireSame(a)
}

// The same holds for a file that cannot be fetched, and a server can ask for a longer pause of one file.
func TestAPostponedFileWaitsAsLongAsTheServerAsks(t *testing.T) {
	s := newSite(t)
	a, b := s.device("laptop"), s.device("phone")
	tree := createIn(t, a.book, "Tree", "See "+attachIn(t, a.book, "bark.txt", "Brown")+" and "+attachIn(t, a.book, "leaf.txt", "Green"))
	a.sync()
	b.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/sync/files/"+hashOf("Brown") {
			return nil, nil
		}
		return answerWith(request, http.StatusServiceUnavailable, `{"error":"in_use","message":"others are at work"}`, "Retry-After", "3000"), nil
	}, nil)
	for _, one := range []struct{ after, fetched int }{{0, 2}, {49, 2}, {2, 3}} { // The minutes since the round before, and all requests until then.
		b.goForward(time.Duration(one.after) * time.Minute)
		writeIn(t, a.book, tree.ID, check(a.book.Get(t.Context(), notes.Owner(), tree.ID))(t).Body+" More.")
		a.sync()
		result := check(b.Round(t.Context()))(t)
		if result.NotesReceived != 1 || len(result.Waiting) != 1 || result.RetryAfter != 0 || b.countFetched() != one.fetched {
			t.Errorf("%d minutes later, the round did %+v with %v", one.after, result, b.line.all())
		} else if waiting := result.Waiting[0]; waiting.FileHash != hashOf("Brown") || waiting.ToServer || !strings.Contains(waiting.Reason, "others are at work") {
			t.Errorf("%d minutes later, what waits is %+v", one.after, waiting)
		}
	}
	b.line.calm()
	b.goForward(longestPause)
	b.sync()
	s.requireSame(a, b)
}

// Several large files do not hold back a small one either. Their pauses are about one server as it was, like a refusal, and so is what was
// sent.
func TestPostponedFilesAndAnotherServer(t *testing.T) {
	first, second := newSite(t), newSite(t)
	a := first.device("laptop")
	links := attachIn(t, a.book, "bark.txt", "Brown")
	for _, letter := range []string{"w", "x", "y", "z"} {
		links += " " + attachIn(t, a.book, letter+".jpg", strings.Repeat(letter, 2000))
	}
	createIn(t, a.book, "Tree", "See "+links)
	a.refuseLargeFiles()
	if result := check(a.Round(t.Context()))(t); len(result.Waiting) != 4 || result.FilesSent != 1 || a.line.count(filePath) != 5 {
		t.Fatalf("the round did %+v with %v", result, a.line.all())
	}
	a.line.calm()
	check(a.Disconnect())(t)
	check(a.Connect(t.Context(), second.pairingCode(), "laptop"))(t)
	if result := a.sync(); result.FilesSent != 5 {
		t.Errorf("the sync with the second server did %+v", result)
	}
	a.requireQuiet()
	a.requireNoPause()
}

// The content is read in a goroutine of its own, where nobody else could catch a panic.
func TestAPanicWhileAFileIsRead(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	attachIn(t, a.book, "bark.txt", "Brown")
	file := check(a.book.SharedFile(t.Context(), notes.Owner(), hashOf("Brown")))(t)
	server := &remote{client: a.client, address: s.server.URL(), token: check(a.Connection())(t).token, silence: usualSilence}
	readErr, err := server.sendFile(t.Context(), file, func(content io.Writer) error {
		io.WriteString(content, "Br")
		panic("a part of the note Tree")
	})
	var found *fault
	if !errors.As(readErr, &found) || !errors.Is(readErr, errFault) || err == nil {
		t.Fatalf("got %v and %v", readErr, err)
	}
	if found.cause != "string" || !strings.Contains(found.stack, "TestAPanicWhileAFileIsRead") {
		t.Errorf("the log would not tell where it was: %+v", found)
	}
	requireNothingPrivate(t, errors.Join(readErr, err), "Tree", hashOf("Brown"))
}

// A note can get a file while a round is already sending files. The next round must send it: this one did not list it.
func TestAFileThatIsAttachedWhileFilesAreSent(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	createIn(t, a.book, "Leaf", attachIn(t, a.book, "leaf.txt", "Green"))
	isAttached := false
	a.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/v1/sync/files/missing" && !isAttached {
			isAttached = true
			// Its hash comes before the one of the first file. Otherwise the same round could still list it.
			createIn(t, a.book, "Bark", attachIn(t, a.book, "bark.txt", "Brown"))
		}
		return nil, nil
	}, nil)
	for round := range 2 {
		if result := check(a.Round(t.Context()))(t); result.FilesSent != 1 || result.NotesSent != 2*(1-round) {
			t.Errorf("round %d did %+v", round, result)
		}
	}
	if got := contentIn(t, s.notes, hashOf("Brown")); got != "Brown" {
		t.Errorf("the server has %q", got)
	}
	a.requireQuiet()
}
