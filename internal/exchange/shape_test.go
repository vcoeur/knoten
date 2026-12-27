package exchange

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
)

func TestCountingValues(t *testing.T) {
	for text, want := range map[string]int{
		`{}`: 1, `{"a":0}`: 2, `{"a":[0,"b",{}]}`: 6, `[[],[]]`: 4, ` [ 1 , 2 ] `: 2,
		`{"a":"[{,:"}`: 2, `{"a\"[,":"\\","b":0}`: 4, `["\\\"[[[","\u005b[["]`: 2, `"[[`: 0, `"\`: 0, ``: 0,
	} {
		if got, err := checkShape([]byte(text), LongFields{}, math.MaxInt); got != want || err != nil {
			t.Errorf("%s: got %d, %v, want %d", text, got, err, want)
		}
	}
	text, long := []byte(`{"body":[`+strings.Repeat(`[{"":"\""}],`, 100_000)+`0]}`), NewNoteRequest{}.LongFields()
	if allocated := testing.AllocsPerRun(1, func() { checkShape(text, long, math.MaxInt) }); allocated != 0 {
		t.Errorf("the check takes %v pieces of memory", allocated)
	}
}

// Only the declared fields can be long, however a request is written.
func TestTheShapeOfABody(t *testing.T) {
	long := strings.Repeat("x", timesEscaped*notes.MaxNameSize+1)
	digits := strings.Repeat("1", len(long)+len(`""`))
	note, change, push, read := CheckShape[NewNoteRequest], CheckShape[ChangeRequest], CheckShape[SyncPushRequest], CheckShape[SyncReadRequest]
	for _, text := range []string{`{"`, `{"\`, `{"body`, `}}]],`, `{"body":"`, "", "\x00"} { // None is JSON, and Parse says so.
		if _, err := note([]byte(text), 1_000_000); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
	for text, test := range map[string]struct {
		check func([]byte, int) (int, error)
		fits  bool
	}{
		`{"title":"` + long[1:] + `"}`:                                    {note, true},
		`{"title":"` + long + `"}`:                                        {note, false},
		`{"title":"` + long + "x":                                         {note, false},
		`{"` + long + `":0}`:                                              {note, false},
		`{"aliases":["a","` + long + `"]}`:                                {note, false},
		`{"body":"` + long + `"}`:                                         {note, true},
		`{ "body" : "` + long + `" }`:                                     {note, true},
		`{"bod\u0079":"` + long + `"}`:                                    {note, false},
		`{"Body":"` + long + `"}`:                                         {note, false},
		`{"bod\u0079":"short","Title":"short"}`:                           {note, true},
		`{"body":` + digits + `}`:                                         {note, false},
		`{"properties":` + digits + `}`:                                   {note, false},
		`{"properties":{"` + long + `":[` + digits + `,"` + long + `"]}}`: {note, true},
		`{"properties":{"a":[{}]},"title":"` + long + `"}`:                {note, false},
		`{"properties":{"a":0},"` + long + `":0}`:                         {note, false},
		`{"body":"a","title":"` + long + `"}`:                             {note, false},
		`{"title":"body","kind":"` + long + `"}`:                          {note, false},
		`{"other":{"body":"` + long + `"}}`:                               {note, false},
		`{"set_properties":{"a":"` + long + `"}}`:                         {change, true},
		`{"unset_properties":["` + long + `"]}`:                           {change, true},
		`{"set_properties":{"a":"` + long + `"}} `:                        {note, false},
		`{"revisions":[{"id":"a","body":"` + long + `","properties":"` + long + `"},{"body":"` + long + `"}]}`: {push, true},
		`{"revisions":[{"body":"a"},{"id":"` + long + `"}]}`:                                                   {push, false},
		`{"revisions":[{"body":"a","created_ms":` + digits + `}]}`:                                             {push, false},
		`{"revisions":[{"body":"a"}],"proof":"` + long + `"}`:                                                  {push, false},
		`{"body":"` + long + `"} `:                                                                             {push, false},
		`{"accept":[{"revision":"` + long + `"}]}`:                                                             {push, false},
		`{"notes":[{"body":"` + long + `"}]}`:                                                                  {read, false},
		`{"notes":[{"have":["` + long + `"]}]}`:                                                                {read, false},
		strings.Repeat("[", mostNested) + strings.Repeat("]", mostNested):                                      {note, true},
		strings.Repeat("[", mostNested+1) + strings.Repeat("]", mostNested+1):                                  {note, false},
		`{"properties":{"a":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}}`:                   {note, true},
		`{"properties":{},"a":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}`:                  {note, false},
	} {
		_, err := test.check([]byte(text), 1_000_000)
		if test.fits && err != nil || !test.fits && !errors.Is(err, notes.ErrTooLong) {
			t.Errorf("%.60s… (%d bytes): %v", text, len(text), err)
		}
	}
}

// JSON may write each byte of a note with six.
func TestTheLargestTextsFit(t *testing.T) {
	text := func(size int) string { return `"` + strings.Repeat(`\u0078`, size) + `"` }
	name, body, details := text(notes.MaxNameSize), text(notes.MaxBodySize), text(notes.MaxDetailsSize)
	aliases := "[" + strings.Repeat(name+",", notes.MaxDetailsSize/notes.MaxNameSize) + name + "]"
	fields := `{"title":` + name + `,"kind":` + name + `,"aliases":` + aliases + `,"body":` + body + `,"properties":`
	if _, err := CheckShape[NewNoteRequest]([]byte(fields+`{"a":`+text(notes.MaxDetailsSize-len(`{"a":""}`))+`}}`), 1_000_000); err != nil {
		t.Error("a new note:", err)
	}
	revision := fields + details + `,"author":` + name + `,"id":` + name + `}`
	if _, err := CheckShape[SyncPushRequest]([]byte(`{"revisions":[`+revision+`,`+revision+`]}`), 1_000_000); err != nil {
		t.Error("two revisions:", err)
	}
	for field, wanted := range (NewNoteRequest{}).LongFields().Most {
		if _, err := CheckShape[NewNoteRequest]([]byte(`{"`+field+`":`+text(wanted+1)+`}`), 1_000_000); !errors.Is(err, notes.ErrTooLong) {
			t.Errorf("%s with one byte more: %v", field, err)
		}
	}
}

// A message of Parse is short even for a text whose shape nobody checked.
func TestMessagesAreShort(t *testing.T) {
	long := strings.Repeat("\x7f", 100_000)
	digits := strings.Repeat("1", len(long))
	for _, text := range []string{`{"title":` + digits + `}`, `{"unset_properties":[` + digits + `]}`, `{"properties":{"` + long + `":0,"` + long + `":0}}`,
		`{"` + long + `a":0,"` + long + `a":0}`} {
		if _, err := Parse[ChangeRequest]([]byte(text)); err == nil || len(err.Error()) > 5*notes.MaxNameSize {
			t.Errorf("%.40s: got a message of %d bytes", text, len(err.Error()))
		}
	}
	if _, err := Parse[SyncRevision]([]byte(`{"created_ms":` + digits + `}`)); err == nil || len(err.Error()) > 5*notes.MaxNameSize {
		t.Errorf("a long number: got a message of %d bytes", len(err.Error()))
	}
}
