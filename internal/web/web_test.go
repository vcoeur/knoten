package web

import (
	"bytes"
	"compress/gzip"
	"testing"
	"testing/fstest"
)

func TestFind(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	writer.Write([]byte("let a"))
	writer.Close()
	pages := In(fstest.MapFS{
		StartPage:           {Data: []byte("start")},
		"assets/a-1.js.gz":  {Data: compressed.Bytes()},
		"assets/broken.css": {Data: []byte("a {}")},
		".keep":             {},
	})
	if start, isThere := pages.Find(StartPage); !isThere || string(start.Content) != "start" || start.IsCompressed || start.MediaType != "text/html; charset=utf-8" {
		t.Errorf("got %+v, %v", start, isThere)
	}
	script, isThere := pages.Find("assets/a-1.js")
	if !isThere || !script.IsCompressed {
		t.Fatalf("got %+v, %v", script, isThere)
	}
	if plain, err := script.Uncompressed(); err != nil || string(plain.Content) != "let a" || plain.MediaType != script.MediaType || plain.IsCompressed {
		t.Errorf("got %+v, %v", plain, err)
	}
	for _, name := range []string{"", ".", "assets", "assets/", "../web.go", "/index.html", "assets/../index.html", ".keep", "assets/a-1.js.gz", "assets/none.js"} {
		if _, isThere := pages.Find(name); isThere {
			t.Errorf("%q is found", name)
		}
	}
	if _, isThere := (Pages{}).Find(StartPage); isThere {
		t.Error("no pages have a start page")
	}
	Embedded().Find(StartPage) // Works with and without a build.
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{"": false, "gzip": true, "br, GZIP;q=0.5": true, "gzip; q=0": false, "gzip;q=0.0, br": false, "*": true, "br": false, "gzip;q=x": false} {
		if AcceptsGzip(header) != want {
			t.Errorf("%q: %v", header, !want)
		}
	}
}
