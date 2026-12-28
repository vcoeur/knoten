// Package web holds the pages for browsers. `make web` builds them from the folder web/ into dist, and this package embeds them.
package web

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// dist has a file .keep, so that the program also compiles without the pages.
//
//go:embed all:dist
var embedded embed.FS

// StartPage is the file for every address of a page. Its script reads the address and shows the right one.
const StartPage = "index.html"

// PictureFrame is the page of the frame in which the start page draws diagrams and drawings.
const PictureFrame = "static/frame.html"

// Pages are the built files.
type Pages struct{ files fs.FS }

// Embedded returns the pages in this program.
func Embedded() Pages {
	files, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic(err) // The name is right.
	}
	return Pages{files}
}

// In returns pages from other files.
func In(files fs.FS) Pages { return Pages{files} }

// File is one file, as it is stored.
type File struct {
	MediaType string
	// IsCompressed means that Content is in the format of gzip.
	IsCompressed bool
	Content      []byte
}

var mediaTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml", ".woff2": "font/woff2", ".json": "application/json",
}

// Find returns a file by its path, and false if there is none.
func (p Pages) Find(name string) (File, bool) {
	mediaType, isKnown := mediaTypes[path.Ext(name)]
	if p.files == nil || !isKnown || !fs.ValidPath(name) {
		return File{}, false
	}
	if content, err := fs.ReadFile(p.files, name); err == nil {
		return File{mediaType, false, content}, true
	}
	content, err := fs.ReadFile(p.files, name+".gz")
	return File{mediaType, true, content}, err == nil
}

// Uncompressed returns the file for a browser that cannot read gzip.
func (f File) Uncompressed() (File, error) {
	if !f.IsCompressed {
		return f, nil
	}
	reader, err := gzip.NewReader(bytes.NewReader(f.Content))
	if err != nil {
		return File{}, err
	}
	content, err := io.ReadAll(reader)
	return File{f.MediaType, false, content}, err
}

// AcceptsGzip reads the header Accept-Encoding.
func AcceptsGzip(header string) bool {
	for _, choice := range strings.Split(header, ",") {
		name, weight, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(choice), " ", ""), ";q=")
		if name == "gzip" || name == "*" {
			number, err := strconv.ParseFloat(weight, 64)
			return weight == "" || err == nil && number > 0
		}
	}
	return false
}
