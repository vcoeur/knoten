package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/web"
)

// pagePolicy is for the web pages. Scripts only come from files of this server. The editor and Excalidraw write styles into the
// page, and make images there. The only page of this server that another one can show in a frame is that of framePolicy.
const pagePolicy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; font-src 'self'; " +
	"connect-src 'self'; worker-src 'self'; frame-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// framePolicy is for the frame that draws what a note contains, with Mermaid and Excalidraw. It loads the scripts and fonts of
// this program and nothing else. `sandbox` without allow-same-origin takes its origin away, also if it is opened by itself, so
// it has no session, and cannot read the page around it.
const framePolicy = "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src data:; font-src 'self'; connect-src 'none'; " +
	"worker-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'; sandbox allow-scripts"

// showPages answers every address of a page with the same file.
func showPages(q *request) error {
	isBuilt, err := q.showStartPage(http.StatusOK)
	if !isBuilt {
		q.showPage(http.StatusOK, "The web pages are missing",
			"knoten is running, but this program was built without its web pages. Run <code>make web</code> and then <code>make go-build</code>.")
	}
	return err
}

// showStartPage returns false if this program was built without its pages.
func (q *request) showStartPage(status int) (bool, error) {
	file, isBuilt := q.server.Pages.Find(web.StartPage)
	if !isBuilt {
		return false, nil
	}
	return true, q.sendFile(status, file, map[string]string{"Content-Security-Policy": pagePolicy})
}

// isForPrograms tells whether a program and not a person asks for an address.
func isForPrograms(path string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	return slices.Contains([]string{"api", "assets", "static", "healthz"}, first)
}

// answerUnknown shows a person the page that says so. A program gets the error, and one that was made for knoten 1 learns where the
// calls are: with not_found, it could think that a note is gone.
func (s *Server) answerUnknown(w http.ResponseWriter, r *http.Request) {
	a := w.(*answer)
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.ContentLength == 0 && !isForPrograms(r.URL.Path) {
		q := &request{Request: r, server: s, answer: a}
		if isBuilt, err := q.showStartPage(http.StatusNotFound); isBuilt && err == nil {
			a.kind = exchange.KindNotFound
			return
		}
	}
	if strings.HasPrefix(r.URL.Path, "/api/v1/") {
		s.fail(a, r, visitor{}, errOldAddress)
		return
	}
	s.fail(a, r, visitor{}, errNoSuchCall)
}

// sendAsset sends a file that has a hash of its content in its name, so a browser never needs to ask again. Any site may read
// it, because the frame of framePolicy has no origin and counts as another site. These files are the same for everyone who has
// this program, and hold nothing of the notes.
func sendAsset(q *request) error {
	file, isThere := q.server.Pages.Find("assets/" + q.PathValue("name"))
	if !isThere {
		return errNoSuchCall
	}
	return q.sendFile(http.StatusOK, file, map[string]string{
		"Cache-Control":               "public, max-age=31536000, immutable",
		"Access-Control-Allow-Origin": "*",
	})
}

func sendStatic(q *request) error {
	name := "static/" + q.PathValue("name")
	file, isThere := q.server.Pages.Find(name)
	if !isThere {
		return errNoSuchCall
	}
	headers := map[string]string{"Cache-Control": "no-cache"}
	if name == web.PictureFrame {
		headers["Content-Security-Policy"], headers["X-Frame-Options"] = framePolicy, "SAMEORIGIN"
	}
	return q.sendFile(http.StatusOK, file, headers)
}

// sendFile sets more headers, but not on an error.
func (q *request) sendFile(status int, file web.File, headers map[string]string) error {
	isForGzip := web.AcceptsGzip(q.Header.Get("Accept-Encoding"))
	if file.IsCompressed && !isForGzip {
		var err error
		if file, err = file.Uncompressed(); err != nil {
			return fmt.Errorf("a file of the web pages is damaged: %w", err)
		}
	}
	if file.IsCompressed {
		q.answer.Header().Set("Content-Encoding", "gzip")
	}
	q.answer.Header().Set("Vary", "Accept-Encoding")
	for name, value := range headers {
		q.answer.Header().Set(name, value)
	}
	q.server.sendText(q.answer, status, file.MediaType, string(file.Content))
	return nil
}
