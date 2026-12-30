package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// scene is a server and two devices that a test can use several times. After prepare, the next round of the laptop has something of
// every kind to do: it hides a note, sends a new hidden note, receives a new note and one to merge, sends two files and two notes,
// and fetches a file.
type scene struct {
	*site
	laptop, phone *device
	files         map[string]string // The content of each file of this step, by its name.
	step, count   int               // How often prepare was called, and how many notes there are.
	tree          string            // The note that both devices change.
	toHide        string            // A note that agents can read and that both devices have.
	bark, root    string            // The note that the laptop receives next, and one that it sends.
	fetched       string            // The hash of the file that the laptop fetches next.
	// private are texts that no error of a round may hold.
	private []string
}

// roundOfScene is how many requests the round of the laptop after prepare makes if nothing disturbs it.
const roundOfScene = 11

func newScene(t *testing.T) *scene {
	t.Helper()
	s := &scene{site: newSite(t), files: map[string]string{"leaf.txt": "Green"}, count: 2}
	s.laptop, s.phone = s.device("laptop"), s.device("phone")
	s.tree = createIn(t, s.phone.book, "Tree", "An oak.\n\nIt is old.\n").ID
	s.toHide = createIn(t, s.phone.book, "Leaf", "Green. "+attachIn(t, s.phone.book, "leaf.txt", "Green")).ID
	s.phone.sync()
	s.laptop.sync()
	return s
}

// attach stores a file of this step that is larger than one of the pieces in which files are kept.
func (s *scene) attach(d *device, name string, repeated int) (link string) {
	s.Helper()
	name = fmt.Sprintf("%s %d.txt", name, s.step)
	s.files[name] = strings.Repeat(name+" ", repeated)
	return attachIn(s.T, d.book, name, s.files[name])
}

func (s *scene) prepare() {
	s.Helper()
	s.step++
	s.files = map[string]string{} // Those of the steps before were compared then.
	a, b := s.laptop, s.phone
	named := func(text string) string { return fmt.Sprintf("%s %d", text, s.step) }
	writeIn(s.T, b.book, s.tree, named("An oak.\n\nIt is older than")+".\n")
	bark := createIn(s.T, b.book, named("Bark"), "Brown. "+s.attach(b, "bark", 30_000))
	s.fetched = hashOf(s.files[named("bark")+".txt"])
	b.sync()
	title := named("Oak")
	changeIn(s.T, a.book, s.tree, notes.Change{Title: &title})
	hideIn(s.T, a.book, s.toHide)
	root := createIn(s.T, a.book, named("Root"), "Deep. "+s.attach(a, "root", 30_000))
	diary := check(a.book.Create(s.Context(), notes.Owner(), notes.Content{Title: named("Diary"), Body: s.attach(a, "page", 3)}, true))(s.T)
	s.toHide, s.bark, s.root, s.count = bark.ID, bark.ID, root.ID, s.count+3
	s.private = []string{a.token(), s.tree, bark.ID, root.ID, diary.ID, "Diary", "Oak", "Root", "Bark", "laptop", hashOf(s.files[named("root")+".txt"]),
		s.server.URL(), s.server.Address()}
	a.line.calm()
	b.line.calm()
}

// settle syncs both devices until they have the same, and requires that nothing is wrong or missing anywhere.
func (s *scene) settle() {
	s.Helper()
	s.laptop.line.calm()
	s.phone.line.calm()
	// After a restore, each device has to bring back what the other one waits for.
	for _, d := range []*device{s.laptop, s.phone} {
		d.goForward(longestPause) // A file that had trouble is tried again.
		if _, err := d.Sync(s.Context()); err != nil {
			s.Fatalf("the sync of %s after the trouble: %v", d.name, err)
		}
	}
	for range 2 {
		s.laptop.sync()
		s.phone.sync()
	}
	s.requireSame(s.laptop, s.phone)
	for name, content := range s.files {
		for _, book := range []*notes.Notebook{s.notes, s.laptop.book, s.phone.book} {
			if got := contentIn(s.T, book, hashOf(content)); got != content {
				s.Errorf("%s has %d bytes that start with %.40q", name, len(got), got)
			}
		}
	}
	if list := check(s.notes.List(s.Context(), notes.Owner(), notes.Filter{}, notes.Page{}))(s.T); list.Total != s.count {
		s.Errorf("the server has %d notes and not %d: %+v", list.Total, s.count, list.Notes)
	}
	s.laptop.line.calm()
	s.phone.line.calm()
}

func TestTheRoundOfTheScene(t *testing.T) {
	s := newScene(t)
	for range 3 { // The tests that use a scene several times count on the same requests each time.
		s.prepare()
		result := check(s.laptop.Round(t.Context()))(t)
		want := []string{"GET /api/v1/sync", pushPath, pushPath, changesPath, readPath, missingPath, filePath, filePath, pushPath, missingPath,
			getFilePath + s.fetched}
		if got := s.laptop.line.all(); inJSON(got) != inJSON(want) || len(want) != roundOfScene {
			t.Errorf("round %d asked %v", s.step, got)
		}
		if result.NotesSent != 4 || result.NotesReceived != 2 || result.FilesSent != 2 || result.FilesReceived != 1 || result.Again || len(result.Waiting) != 0 {
			t.Errorf("round %d did %+v", s.step, result)
		}
		s.settle()
		s.laptop.requireQuiet()
	}
}

func TestAServerRestoredFromABackup(t *testing.T) {
	s := newScene(t)
	backup := s.backUp()
	s.prepare()
	s.laptop.sync()
	s.phone.sync()
	s.restore(backup) // Between two rounds.
	result, err := s.laptop.Sync(t.Context())
	if err != nil || !result.ComparedAll {
		t.Errorf("after the restore: %+v, %v", result, err)
	}
	s.settle()

	for number := 1; number <= roundOfScene; number++ { // In the middle of a round, before each of its requests.
		backup := s.backUp()
		s.prepare()
		s.laptop.line.set(func(asked int, _ *http.Request) (*http.Response, error) {
			if asked == number {
				s.restore(backup)
			}
			return nil, nil
		}, nil)
		result, err := s.laptop.Round(t.Context())
		if err != nil && !errors.Is(err, ErrUnreachable) {
			t.Errorf("with a restore before request %d: %+v, %v", number, result, err)
		}
		requireNothingPrivate(t, err, s.private...)
		s.settle()
		if t.Failed() {
			t.Fatalf("after a restore before request %d", number)
		}
	}
}

func TestARoundThatIsStoppedAnywhere(t *testing.T) {
	s := newScene(t)
	for number := 1; number <= roundOfScene; number++ {
		for _, isAnswered := range []bool{false, true} {
			s.prepare()
			ctx, cancel := context.WithCancel(t.Context())
			stop := func(asked int) {
				if asked == number {
					cancel()
				}
			}
			if isAnswered { // The server has done what was asked, but the device does not learn it.
				s.laptop.line.set(nil, func(asked int, _ *http.Request, answer *http.Response) (*http.Response, error) {
					stop(asked)
					return answer, nil
				})
			} else {
				s.laptop.line.set(func(asked int, _ *http.Request) (*http.Response, error) {
					stop(asked)
					return nil, nil
				}, nil)
			}
			result, err := s.laptop.Round(ctx)
			if !errors.Is(err, context.Canceled) || result.RetryAfter != 0 || result.Again {
				t.Errorf("stopped at request %d, answered %v: %+v, %v", number, isAnswered, result, err)
			}
			if asked := len(s.laptop.line.all()); asked < number || asked > number+1 {
				t.Errorf("stopped at request %d, the round made %d", number, asked)
			}
			if _, err := s.laptop.Round(ctx); !errors.Is(err, context.Canceled) {
				t.Errorf("a round that is stopped before it starts: %v", err)
			}
			s.settle()
			if t.Failed() {
				t.Fatalf("after a stop at request %d, answered %v", number, isAnswered)
			}
		}
	}
}

func TestADeviceThatIsRemovedOnTheServer(t *testing.T) {
	s := newScene(t)
	a := s.laptop
	for number := 1; number <= roundOfScene; number++ {
		s.prepare()
		connection := check(a.Connection())(t)
		a.line.set(func(asked int, _ *http.Request) (*http.Response, error) {
			if asked == number {
				check(s.access.RemoveDevice(t.Context(), notes.Owner(), connection.DeviceID))(t)
			}
			return nil, nil
		}, nil)
		result, err := a.Round(t.Context())
		var refused *ServerError
		if !errors.Is(err, ErrDeviceRemoved) || !errors.As(err, &refused) || refused.Status != http.StatusUnauthorized ||
			!strings.Contains(err.Error(), "pair it again") || exchange.KindOf(err).Name != exchange.KindUnauthorized {
			t.Fatalf("removed before request %d, the round ended with %+v, %v", number, result, err)
		}
		requireNothingPrivate(t, err, s.private...)
		// Only once: the server counts each try as a wrong token, and after 20 of them it lets nobody from this address in for a while.
		if number == 1 {
			if _, err := a.Round(t.Context()); !errors.Is(err, ErrDeviceRemoved) {
				t.Errorf("the next round: %v", err)
			}
		}
		if status := check(a.Status(t.Context()))(t); status.Connection == nil {
			t.Errorf("the status is %+v", status)
		}
		// The notes are still there, and the same database can be paired again.
		check(a.Disconnect())(t)
		check(a.Connect(t.Context(), s.pairingCode(), "laptop"))(t)
		s.settle()
		if t.Failed() {
			t.Fatalf("after a removal before request %d", number)
		}
	}
}

// cutAfter is a body that ends with an error after some bytes, as a connection that breaks.
type cutAfter struct {
	source io.ReadCloser
	left   int
}

var errCut = errors.New("the line was cut")

func (c *cutAfter) Read(buffer []byte) (int, error) {
	if c.left <= 0 {
		return 0, errCut
	}
	length, err := c.source.Read(buffer[:min(len(buffer), c.left)])
	c.left -= length
	return length, err
}

func (c *cutAfter) Close() error { return c.source.Close() }

// disturb makes a line lose requests and answers, repeat requests, and cut bodies in their middle, in both directions.
func (l *line) disturb(random *rand.Rand) {
	before := func(_ int, request *http.Request) (*http.Response, error) {
		switch chance := random.Float64(); {
		case chance < 0.1:
			return nil, errCut // The request never arrives.
		case chance < 0.2 && request.Body != nil:
			request.Body = &cutAfter{request.Body, random.IntN(int(request.ContentLength) + 1)}
		case chance < 0.3 && (request.Body == nil || request.GetBody != nil):
			// The request arrives twice, and the first answer is lost.
			repeated := request.Clone(request.Context())
			if request.GetBody != nil {
				repeated.Body, _ = request.GetBody()
			}
			if answer, err := l.inner.RoundTrip(repeated); err == nil {
				io.Copy(io.Discard, answer.Body)
				answer.Body.Close()
			}
		}
		return nil, nil
	}
	after := func(_ int, _ *http.Request, answer *http.Response) (*http.Response, error) {
		switch chance := random.Float64(); {
		case chance < 0.1: // The server has done it, and the device never learns that.
			answer.Body.Close()
			return nil, errCut
		case chance < 0.2:
			answer.Body = &cutAfter{answer.Body, random.IntN(int(max(answer.ContentLength, 1)))}
		}
		return answer, nil
	}
	l.set(before, after)
}

func TestALineThatBreaksAllTheTime(t *testing.T) {
	s := newScene(t)
	a, b := s.laptop, s.phone
	for seed := range uint64(4) {
		s.prepare()
		random := rand.New(rand.NewPCG(seed, 7))
		a.line.disturb(random)
		b.line.disturb(random)
		// Once both find nothing to do, one after the other, they have the same as the server.
		failed := 0
		for round, quiet := 0, false; !quiet; round++ {
			if round == 400 {
				t.Fatalf("with seed %d, the devices are never done, after %d failed rounds", seed, failed)
			}
			quiet = round > 3
			for _, d := range []*device{a, b} {
				if round == 3 { // More changes arrive while the line is bad.
					createIn(t, d.book, fmt.Sprintf("Late of %s %d", d.name, s.step), "Added later. "+s.attach(d, "late of "+d.name, 20_000))
					s.count++
				}
				d.goForward(longestPause)
				result, err := d.Round(t.Context())
				requireNothingPrivate(t, err, s.private...)
				if err != nil || result.Again || len(result.Waiting) > 0 || result.NotesSent+result.NotesReceived+result.FilesSent+result.FilesReceived > 0 {
					quiet = false
				}
				if err != nil {
					failed++
					if !errors.Is(err, ErrUnreachable) {
						t.Errorf("with seed %d, round %d of %s ended with %v", seed, round, d.name, err)
					}
					if result.RetryAfter <= 0 {
						t.Errorf("with seed %d, round %d of %s failed and asks for no pause: %+v", seed, round, d.name, result)
					}
				}
			}
		}
		if failed < 5 {
			t.Errorf("with seed %d, only %d rounds failed, so the line was not bad", seed, failed)
		}
		s.settle()
		if t.Failed() {
			t.Fatalf("after seed %d", seed)
		}
	}
}
