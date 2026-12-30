package sync

import (
	"io"
	"math"
	"net/http"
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
	a.requireQuiet()
	b.requireQuiet()
	if asked := a.line.all(); len(asked) != 2 { // The files are only asked about again when a note changes.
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
		result.RetryAfter != firstPause {
		t.Errorf("the round did %+v", result)
	}
	if got := contentIn(t, b.book, asked); !strings.HasPrefix(got, "error") {
		t.Errorf("under the hash that was asked for, the phone has %q", got)
	}
	b.line.calm()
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
	if result.NotesReceived != 1 || result.FilesReceived != 0 || len(result.Waiting) != 1 || result.RetryAfter != firstPause {
		t.Fatalf("the round did %+v", result)
	}
	if waiting := result.Waiting[0]; waiting.FileHash != hashOf("Brown") || waiting.ToServer || waiting.Kind != exchange.KindDiskFull || !waiting.NeedsOwner {
		t.Errorf("what waits is %+v", waiting)
	}
	if got := contentIn(t, b.book, hashOf("Brown")); !strings.HasPrefix(got, "error") {
		t.Errorf("the phone has %q", got)
	}
	b.freeSpace = usualFreeSpace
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
