package sync

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/notes"
)

// answersAsVersion1 answers as a server with knoten 1.1.1 does: it has the greeting, and none of the calls at /api/v2.
func answersAsVersion1(serverID string) func(int, *http.Request) (*http.Response, error) {
	return func(_ int, request *http.Request) (*http.Response, error) {
		switch path := request.URL.Path; {
		case request.Method == http.MethodGet && path == "/api/v1/sync":
			return answerWith(request, http.StatusOK, inJSON(exchange.SyncServer{Protocol: 1, ServerID: serverID, Time: exchange.Moment(time.Now()), Device: "laptop"})), nil
		case strings.HasPrefix(path, "/api/v2/"):
			return answerWith(request, http.StatusNotFound, `{"error":"not_found","message":"there is no such call. https://knoten.vcoeur.com/api/ lists them"}`), nil
		}
		return nil, errors.New("this test has no answer for " + request.URL.Path)
	}
}

func TestAnOlderServerGetsNoNotes(t *testing.T) {
	s := newSite(t)
	a := s.device("laptop")
	tree := createIn(t, a.book, "Tree", "An oak.")
	a.sync()
	writeIn(t, a.book, tree.ID, "A beech.")
	leaf := createIn(t, a.book, "Leaf", attachIn(t, a.book, "leaf.txt", "Green"))
	before := inJSON(revisionsOf(t, a.book))

	a.line.set(answersAsVersion1(check(a.Connection())(t).ServerID), nil)
	result, err := a.Sync(t.Context())
	if !errors.Is(err, ErrOtherProtocol) || !strings.Contains(err.Error(), "it has 1, and this program 2. Update the server") {
		t.Errorf("the sync ended with %+v, %v", result, err)
	}
	requireNothingPrivate(t, err, a.token(), "laptop", tree.ID, leaf.ID)
	if asked := a.line.all(); len(asked) != 1 || asked[0] != greetingPath {
		t.Errorf("it asked %v", asked)
	}
	if status := check(a.Status(t.Context()))(t); status.NotesToSend != 2 || len(status.Problems) != 0 || inJSON(revisionsOf(t, a.book)) != before {
		t.Errorf("the changes no longer wait: %+v", status)
	}

	a.line.calm() // The server was updated.
	if result := a.sync(); result.NotesSent != 2 || result.FilesSent != 1 {
		t.Errorf("after the update: %+v", result)
	}
	s.requireSame(a)
}

func TestADeviceIsNotPairedWithAnOlderServer(t *testing.T) {
	s := newSite(t)
	d := newDatabase(t, "laptop")
	code := s.pairingCode()
	d.line.set(answersAsVersion1("SERVER"), nil)
	_, err := d.Connect(t.Context(), code, "laptop")
	if !errors.Is(err, ErrOtherProtocol) || !strings.Contains(err.Error(), "or no knoten server is at this address. Update the server") {
		t.Errorf("got %v", err)
	}
	requireNothingPrivate(t, err, code.Secret, "laptop")
	if _, err := d.Connection(); !errors.Is(err, ErrNotConnected) {
		t.Errorf("it is connected: %v", err)
	}

	// An address without a knoten server says nothing about versions.
	d.line.set(func(_ int, request *http.Request) (*http.Response, error) {
		return answerWith(request, http.StatusNotFound, "<html>Not found</html>"), nil
	}, nil)
	if _, err := d.Connect(t.Context(), code, "laptop"); err == nil || errors.Is(err, ErrOtherProtocol) {
		t.Errorf("without a knoten server: %v", err)
	}
	d.line.calm()
	check(d.Connect(t.Context(), code, "laptop"))(t)
}

// The requests here are those of knoten 1.1.1, which compares the protocol and shows the message of the server.
func TestAnOlderDeviceLearnsThatItMustBeUpdated(t *testing.T) {
	s := newSite(t)
	send := func(method, path, token, body string) (status int, answer map[string]any) {
		t.Helper()
		request := check(http.NewRequestWithContext(t.Context(), method, s.server.URL()+path, strings.NewReader(body)))(t)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		got := check(http.DefaultClient.Do(request))(t)
		defer got.Body.Close()
		if err := json.Unmarshal(check(io.ReadAll(got.Body))(t), &answer); err != nil {
			t.Fatal(err)
		}
		return got.StatusCode, answer
	}

	code := s.pairingCode()
	status, answer := send(http.MethodPost, "/api/v1/pair", "", inJSON(pairRequest{code.Secret, "old"}))
	if message, _ := answer["message"].(string); status != http.StatusGone || answer["error"] != exchange.KindOldAddress || !strings.Contains(message, "must be updated") {
		t.Errorf("pairing gets %d, %v", status, answer)
	}
	if devices := check(s.access.Devices(t.Context(), notes.Owner()))(t); len(devices) != 0 {
		t.Errorf("the server has %+v", devices)
	}

	d := newDatabase(t, "laptop") // It was paired before the update of the server. The code still works, so the refusal did not use it.
	connection := check(d.Connect(t.Context(), check(access.ReadPairingCode(code.String()))(t), "laptop"))(t)
	status, answer = send(http.MethodGet, "/api/v1/sync", d.token(), "")
	if status != http.StatusOK || answer["protocol"] != 2.0 || answer["server_id"] != connection.ServerID {
		t.Errorf("the greeting is %d, %v", status, answer)
	}
}
