package server

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/web"
)

const startPage = `<!doctype html><script src="/assets/main-1.js"></script>`
const pictureFrame = `<!doctype html><script src="/assets/frame-1.js"></script>`

func withPages(s *settings) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	writer.Write([]byte("start()"))
	writer.Close()
	s.options.Pages = web.In(fstest.MapFS{
		web.StartPage:         {Data: []byte(startPage)},
		web.PictureFrame:      {Data: []byte(pictureFrame)},
		"assets/main-1.js.gz": {Data: compressed.Bytes()},
		"assets/font-1.woff2": {Data: []byte("font")},
		"assets/torn-1.js.gz": {Data: compressed.Bytes()[:15]},
		"static/first.js":     {Data: []byte("theme()")},
	})
}

func TestEveryPageIsTheStartPage(t *testing.T) {
	r := newServer(t, withPages)
	for _, path := range []string{"/", "/?q=oak&page=2", "/login", "/notes", "/notes?tag=wood", "/notes/" + noID, "/notes/anything?new", "/notes/" + noID + "/history", "/notes/" + noID + "/graph?depth=2", "/inbox", "/trash", "/conflicts", "/conflicts/" + noID, "/settings", "/schema?type=book", "/schema/history", "/problems"} {
		got := r.ask("GET", path, "").require(http.StatusOK)
		if got.body != startPage || got.header.Get("Content-Type") != "text/html; charset=utf-8" || got.header.Get("Cache-Control") != "no-store" ||
			got.header.Get("Content-Security-Policy") != pagePolicy || got.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: got %v %s", path, got.header, got.body)
		}
	}
	for _, path := range []string{"/api", "/api/v1", "/api/v2/nothing", "/api/index.html", "/assets/", "/assets/index.html", "/static/index.html", "/healthz/x", "/static/../index.html"} {
		got := r.ask("GET", path, "").require(http.StatusNotFound)
		if strings.Contains(got.body, "doctype") || got.header.Get("Content-Security-Policy") != contentPolicy {
			t.Errorf("%s is a page: %v %s", path, got.header, got.body)
		}
	}
	r.ask("POST", "/", "").require(http.StatusNotFound)
	r.ask("POST", "/nothing", "{}").require(http.StatusNotFound, `"error":"not_found"`)
	r.ask("GET", "/healthz?x=1", "").require(http.StatusBadRequest)
}

func TestAnUnknownAddressShowsThePages(t *testing.T) {
	r := newServer(t, withPages)
	home := r.ask("GET", "/", "").require(http.StatusOK)
	isSame := func(path string, got response) {
		if got.body != startPage {
			t.Errorf("%s: got %s", path, got.body)
		}
		for name := range home.header {
			if name != "Date" && got.header.Get(name) != home.header.Get(name) {
				t.Errorf("%s: %s is %q", path, name, got.header.Get(name))
			}
		}
	}
	for _, path := range []string{"/nothing", "/index.html", "/notes/x/nothing", "/apiary", "/nothing?q=1", "/favicon.ico"} {
		isSame(path, r.ask("GET", path, "").require(http.StatusNotFound))
	}
	isSame("a useless link", r.ask("GET", "/login?code=x", "").require(http.StatusUnauthorized))
	newServer(t).ask("GET", "/nothing", "").require(http.StatusNotFound, `"error":"not_found"`)
}

func TestFilesOfThePages(t *testing.T) {
	r := newServer(t, withPages)
	script := r.ask("GET", "/assets/main-1.js", "", "Accept-Encoding: identity").require(http.StatusOK)
	if script.body != "start()" || script.header.Get("Content-Encoding") != "" || script.header.Get("Vary") != "Accept-Encoding" ||
		script.header.Get("Cache-Control") != "public, max-age=31536000, immutable" || script.header.Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("got %v %q", script.header, script.body)
	}
	packed := r.ask("GET", "/assets/main-1.js", "", "Accept-Encoding: gzip").require(http.StatusOK)
	if packed.header.Get("Content-Encoding") != "gzip" || !strings.HasPrefix(packed.body, "\x1f\x8b") {
		t.Errorf("got %v %q", packed.header, packed.body)
	}
	if first := r.ask("GET", "/static/first.js", "").require(http.StatusOK); first.header.Get("Cache-Control") != "no-cache" {
		t.Errorf("got %v", first.header)
	}
	r.ask("HEAD", "/assets/font-1.woff2", "").require(http.StatusOK)
	for _, path := range []string{"/assets/none-1.js", "/assets/torn-1.js", "/static/main-1.js"} {
		if got := r.ask("GET", path, "", "Accept-Encoding: identity"); got.status < 400 || got.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d, and a browser may keep it: %v", path, got.status, got.header)
		}
	}
}

func TestPictureFrame(t *testing.T) {
	r := newServer(t, withPages)
	frame := r.ask("GET", "/static/frame.html", "").require(http.StatusOK)
	if frame.body != pictureFrame || frame.header.Get("Content-Security-Policy") != framePolicy || frame.header.Get("X-Frame-Options") != "SAMEORIGIN" ||
		frame.header.Get("Cache-Control") != "no-cache" || frame.header.Get("Cross-Origin-Resource-Policy") != "same-origin" {
		t.Errorf("got %v %s", frame.header, frame.body)
	}
	directives := map[string]string{}
	for _, directive := range strings.Split(framePolicy, "; ") {
		name, sources, _ := strings.Cut(directive, " ")
		directives[name] = sources
	}
	for name, want := range map[string]string{"default-src": "'none'", "script-src": "'self'", "connect-src": "'none'", "img-src": "data:", "form-action": "'none'",
		"frame-src": "'none'", "worker-src": "'none'", "base-uri": "'none'", "frame-ancestors": "'self'", "sandbox": "allow-scripts"} {
		if directives[name] != want {
			t.Errorf("%s is %q", name, directives[name])
		}
	}
	// Only the files with a hash can be read by other sites, and only with CORS. They hold nothing of the notes.
	for path, isOpen := range map[string]bool{"/assets/main-1.js": true, "/assets/font-1.woff2": true, "/": false, "/static/frame.html": false, "/static/first.js": false,
		"/assets/none-1.js": false, "/api/v2/me": false, "/healthz": false} {
		got := r.ask("GET", path, "", "Origin: null").header
		if (got.Get("Access-Control-Allow-Origin") == "*") != isOpen || got.Get("Cross-Origin-Resource-Policy") != "same-origin" ||
			got.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s: %v", path, got)
		}
	}
	newServer(t).ask("GET", "/static/frame.html", "").require(http.StatusNotFound)
}

func TestPagePolicy(t *testing.T) {
	for _, directive := range strings.Split(pagePolicy, "; ") {
		name, sources, _ := strings.Cut(directive, " ")
		if name != "style-src" && strings.Contains(sources, "unsafe") || strings.Contains(sources, "http") || strings.Contains(sources, "*") {
			t.Errorf("the policy of the pages has %q", directive)
		}
		if (name == "script-src" || name == "frame-src") && sources != "'self'" {
			t.Errorf("%s allows %s", name, sources)
		}
	}
}

func TestResolve(t *testing.T) {
	r := newServer(t)
	r.create("Tree", "", false)
	reader := r.token("reader", notes.ReadAccess)
	r.ask("GET", "/api/v2/resolve?title=TREE", "", reader).require(http.StatusOK, `"title":"Tree"`)
	for _, title := range []string{"Root", "", "a%7Cb", "a%0Ab", strings.Repeat("x", 1001)} {
		r.ask("GET", "/api/v2/resolve?title="+title, "", reader).require(http.StatusOK, `{"note":null}`)
	}
}
