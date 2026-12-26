package notes

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// A network connection that was cut reports io.ErrUnexpectedEOF. What arrived must not look like the whole file.
func TestAnUploadThatWasCutIsNotStored(t *testing.T) {
	notebook := newNotebook(t)
	content := io.MultiReader(strings.NewReader("the first half"), iotest.ErrReader(io.ErrUnexpectedEOF))
	_, err := notebook.AddAttachment(t.Context(), Owner(), "a.txt", "", content)
	requireError(t, "a cut upload", err, ErrIncomplete)
	if left := countRows(t, notebook, "attachments"); left != 0 {
		t.Errorf("%d attachments are left", left)
	}
}

func TestCapture(t *testing.T) {
	notebook := newNotebook(t)
	_, err := notebook.Capture(t.Context(), Owner(), " \n", " ")
	requireError(t, "nothing", err, ErrNothingToCapture)
	first := must(t, noteOf(notebook.Capture(t.Context(), Owner(), "A thought!", "A thought!")), nil)
	second := must(t, noteOf(notebook.Capture(t.Context(), Owner(), "A thought!", "Another text")), nil)
	if !strings.HasSuffix(first.Title, " inbox a-thought") || second.Title != first.Title+" 2" || second.Body != "#inbox\n\nAnother text" || first.Kind != Inbox.Kind {
		t.Errorf("got %q (%s) and %q", first.Title, first.Kind, second.Title)
	}
	for text, want := range map[string]string{"https://example.org/a/b?c": "example.org/a/b", "see https://example.org": "", "https://%zz": ""} {
		if got, isAddress := WebAddressSubject(text); got != want || isAddress != (want != "") {
			t.Errorf("%q: got %q, %v", text, got, isAddress)
		}
	}
}

func noteOf(note Note, err error) Note {
	if err != nil {
		panic(err)
	}
	return note
}
