package cli

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVersionFlag(t *testing.T) {
	h := newHome(t)
	if flag, command := h.succeed("--version"), h.succeed("version"); flag != command {
		t.Errorf("--version prints %q, and version %q", flag, command)
	}
	if flag, command := h.succeed("--version", "--json"), h.succeed("version", "--json"); flag != command {
		t.Errorf("with --json, --version prints %q, and version %q", flag, command)
	}
	h.requireFailure("usage", "status", "--version")
	h.requireFailure("usage", "--version", "Tree")
}

// requireNoServer checks that `knoten status --server` fails with the exit code 2, whatever the reason.
func (h *home) requireNoServer(part string) {
	h.Helper()
	if message := h.requireFailure("unreachable", "status", "--server").text("message"); !strings.Contains(message, part) {
		h.Errorf("%q is not in %s", part, message)
	}
}

func (h *home) writeListen(listen string) {
	h.Helper()
	h.write("notes.db.address", `{"url":"https://notes.example.org","listen":"`+listen+`","process":1}`)
}

func TestStatusOfTheServer(t *testing.T) {
	const none, silent = "has written where it listens", "no server answers at 127.0.0.1:"
	newHome(t).requireNoServer(none)
	h := newVault(t)
	h.requireNoServer(none)
	for _, broken := range []string{"", "{", `{"url":"http://127.0.0.1:7979"}`, `{"url":"x","listen":"notes.example.org:443"}`} {
		h.write("notes.db.address", broken)
		h.requireNoServer(none)
	}

	// Without the key, the database cannot be opened.
	withoutKey := h.with(keyFileVariable + "=" + h.path("missing.key"))
	withoutKey.requireFailure("key", "status")
	for _, arguments := range [][]string{{}, {"--public-url", "https://notes.example.org"}} {
		s := h.serve(arguments...)
		listen := s.start.text("listen")
		found := withoutKey.json("status", "--server")
		found.requireFields("answers", "listen")
		found.require("answers", "true")
		found.require("listen", listen)
		if text := withoutKey.succeed("status", "--server"); text != "The server answers at "+listen+"\n" {
			t.Errorf("got %q", text)
		}
		_, port, _ := net.SplitHostPort(listen)
		for _, everywhere := range []string{"0.0.0.0:", "[::]:"} {
			h.writeListen(everywhere + port)
			withoutKey.json("status", "--server").require("listen", listen)
		}
		s.stop()
		h.requireNoServer(silent)
	}
}

// A link-local IPv6 address only means something together with the name of its network. The one for this computer can have a name too.
func TestStatusOfAServerAtAnAddressWithItsNetwork(t *testing.T) {
	probe, err := net.Listen("tcp", "[::1%lo]:0")
	if err != nil {
		t.Skip("this system has no such address: ", err)
	}
	probe.Close()
	h := newVault(t)
	s := h.serve("--listen", "[::1%lo]:0")
	defer s.stop()
	listen := s.start.text("listen")
	if !strings.HasPrefix(listen, "[::1%lo]:") {
		t.Errorf("the server says that it listens on %s", listen)
	}
	h.json("status", "--server").require("listen", listen)
}

// Something else can be at the address, also a server that no longer does its work.
func TestStatusOfAServerThatDoesNotAnswer(t *testing.T) {
	h := newVault(t)
	healthy := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"ok":true}`) }
	other := httptest.NewServer(http.HandlerFunc(healthy))
	defer other.Close()
	for name, handler := range map[string]http.HandlerFunc{
		"fails": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			healthy(w, r)
		},
		"redirects": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) },
		"is no knoten": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, "<!doctype html>")
		},
		"is not well": func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"ok":false}`) },
		"hangs":       func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		"stops halfway": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"ok":`)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		},
	} {
		wrong := httptest.NewServer(handler)
		h.writeListen(wrong.Listener.Addr().String())
		started := time.Now()
		got := h.run("status", "--server")
		if took := time.Since(started); got.code != exitSystemError || !strings.Contains(got.errors, "no server answers") || took > 20*time.Second {
			t.Errorf("a server that %s: exit code %d after %v, %s%s", name, got.code, took, got.output, got.errors)
		}
		wrong.Close()
	}
}

// A server with --public-url that listens on one address of a network does not know that address as its name.
func TestStatusAsksTheServerByANameItKnows(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skip("this system has no second address for itself: ", err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"ok":%t}`, r.Host == "127.0.0.1:"+port && r.URL.String() == "/healthz")
	}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()
	h := newVault(t)
	h.writeListen(listener.Addr().String())
	h.json("status", "--server").require("listen", listener.Addr().String())
}
