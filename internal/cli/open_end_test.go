package cli

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func init() {
	pageGrace, lastSyncLimit, servingPatience = 300*time.Millisecond, 3*time.Second, 5*time.Second
}

// window is a browser window of the owner. It sends what the pages send.
type window struct {
	*home
	address, cookie, name string
}

// openWindow uses the login link that the browser got last.
func (h *home) openWindow(count int, name string) window {
	h.Helper()
	link, _ := h.lastShown(count)
	address, _, _ := strings.Cut(link, "/login?")
	w := window{h, address, h.requireLogin(link), name}
	w.say("here")
	return w
}

// another is a second window with the same login.
func (w window) another(name string) window {
	w.Helper()
	w.name = name
	w.say("here")
	return w
}

func (w window) say(word string) {
	w.Helper()
	request, err := http.NewRequest("POST", w.address+"/api/v2/pages/"+word, strings.NewReader(`{"page":"`+w.name+`"}`))
	if err != nil {
		w.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", w.address)
	request.Header.Set("Cookie", w.cookie)
	response, err := noRedirects.Do(request)
	if err != nil {
		w.Fatalf("the window %s cannot say %q: %v", w.name, word, err)
	}
	defer response.Body.Close()
	if content, _ := io.ReadAll(response.Body); response.StatusCode != http.StatusOK {
		w.Fatalf("the window %s says %q: %d %s", w.name, word, response.StatusCode, content)
	}
}

func (w window) close() {
	w.Helper()
	w.say("gone")
}

func (w window) requireWorks() {
	w.Helper()
	if status, answer := w.get(w.address+"/api/v2/status", w.cookie); status != http.StatusOK {
		w.Fatalf("the window %s gets %d %s", w.name, status, answer)
	}
}

// requireOwnEnd waits for a server that nobody stops. It must end as after Ctrl+C.
func (s *served) requireOwnEnd() {
	s.Helper()
	timeout := time.AfterFunc(30*time.Second, func() { s.process.Process.Kill() })
	defer timeout.Stop()
	s.nextDocument().require("stopped", "true")
	if err := s.process.Wait(); err != nil {
		s.Errorf("knoten open ended with %v", err)
	}
}

func TestOpenEndsWithItsLastWindow(t *testing.T) {
	h := newVault(t).withBrowser()
	o := h.open()
	first := h.openWindow(1, "first")
	second := first.another("second")
	first.close()
	time.Sleep(4 * pageGrace)
	second.requireWorks()

	second.close() // A page that is loaded again says goodbye, and comes back with another name.
	again := second.another("again")
	time.Sleep(4 * pageGrace)
	again.requireWorks()
	again.close()
	o.requireOwnEnd()
	h.succeed("check")

	h.open().stop() // Ctrl+C still ends it, also before any window came.
}

func TestOpenForPeopleEndsWithItsLastWindow(t *testing.T) {
	h := newVault(t).withBrowser()
	process := h.process("open", "--listen", "127.0.0.1:0")
	output, err := process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	defer process.Process.Kill()
	reader := bufio.NewReader(output)
	for line := ""; !strings.Contains(line, "Closing the last window"); {
		if line, err = reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	h.openWindow(1, "one").close()
	rest, err := io.ReadAll(reader)
	if err != nil || string(rest) != "Stopped\n" {
		t.Errorf("at the end it says %q, %v", rest, err)
	}
	if err := process.Wait(); err != nil {
		t.Error(err)
	}
}

func TestServeGoesOnWithoutWindows(t *testing.T) {
	h := newVault(t).withBrowser()
	s := h.serve()
	h.json("open").require("started", "false")
	w := h.openWindow(1, "one")
	w.close()
	time.Sleep(4 * pageGrace)
	w.requireWorks()
	s.stop()
}

// Without the last sync, the laptop would ask the server again after a minute.
func TestOpenSyncsALastTime(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t).withBrowser()
	laptop.connectTo(s, "laptop")
	own := laptop.open()
	w := laptop.openWindow(1, "one")
	first := laptop.create("First", "--body", "An oak.")
	laptop.eventually("a sync", func() bool { return s.hasText(first, "An oak.") })
	time.Sleep(10 * syncPace.Look) // The rounds after a change are over.
	second := s.create("Second", "--body", "An elm.")
	w.close()
	own.requireOwnEnd()
	if !laptop.hasText(second, "An elm.") {
		t.Error("the last sync did not bring the note")
	}
	s.stop()
}

func TestOpenEndsWithoutItsServer(t *testing.T) {
	s, laptop := newVault(t).serve(), newVault(t).withBrowser()
	laptop.connectTo(s, "laptop")
	laptop.succeed("sync")
	s.stop()
	own := laptop.open()
	w := laptop.openWindow(1, "one")
	leaf := laptop.create("Leaf", "--body", "Green.")
	w.close()
	own.requireOwnEnd()

	s = s.home.serve("--listen", s.start.text("listen"))
	next := laptop.open()
	laptop.eventually("the sync at the next start", func() bool { return s.hasText(leaf, "Green.") })
	next.stop()
	s.stop()
}

// This server takes every connection and never says anything.
func TestOpenDoesNotWaitForASilentServer(t *testing.T) {
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	laptop := newVault(t).withBrowser()
	laptop.connectByHand("http://" + silent.Addr().String())
	own := laptop.open()
	w := laptop.openWindow(1, "one")
	started := time.Now()
	w.close()
	own.requireOwnEnd()
	if elapsed := time.Since(started); elapsed < lastSyncLimit || elapsed > lastSyncLimit+10*time.Second {
		t.Errorf("it ended after %v", elapsed)
	}
}

// A second `knoten open` at every moment of the end either keeps the server or starts anew, and its window always works.
func TestOpenWhileTheServerEnds(t *testing.T) {
	h := newVault(t).withBrowser()
	kept, count := 0, 1
	o := h.open()
	w := h.openWindow(count, "one")
	const attempts = 14
	for attempt := range attempts {
		w.close()
		time.Sleep(time.Duration(attempt) * pageGrace / 10)
		found := h.open()
		count++
		if isNew := found.start.text("started") == "true"; isNew {
			o.requireOwnEnd()
			o = found
		} else {
			kept++
		}
		time.Sleep(3 * pageGrace / 2) // The browser is slow to start.
		w = h.openWindow(count, "one"+strings.Repeat("+", attempt+1))
		time.Sleep(3 * pageGrace / 2)
		w.requireWorks()
	}
	w.close()
	o.requireOwnEnd()
	t.Logf("the server was kept %d times out of %d", kept, attempts) // It depends on how fast the computer starts a program.
}

// A request that still runs holds up the end, and with it the next start.
func TestOpenWaitsForAServerThatEnds(t *testing.T) {
	h := newVault(t).withBrowser()
	token := h.json("token", "create", "helper", "--access", "append").text("token")
	o := h.open()
	w := h.openWindow(1, "one")
	upload, content := io.Pipe()
	request, err := http.NewRequest("POST", w.address+"/api/v2/attachments", upload)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	go func() {
		if response, err := noRedirects.Do(request); err == nil {
			response.Body.Close()
		}
	}()
	io.WriteString(content, "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"leaf.txt\"\r\n\r\nGreen")
	time.Sleep(100 * time.Millisecond) // The server has begun to read it.
	w.close()
	h.eventually("the end of the answers", func() bool {
		response, err := noRedirects.Get(w.address + "/healthz")
		if err == nil {
			response.Body.Close()
		}
		return err != nil
	})
	time.AfterFunc(time.Second, func() { content.CloseWithError(io.ErrUnexpectedEOF) })
	next := h.open()
	next.start.require("started", "true")
	o.requireOwnEnd()
	h.openWindow(2, "two").requireWorks()
	next.stop()
}
