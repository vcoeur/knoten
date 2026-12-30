package exchange

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vcoeur/knoten/internal/notes"
)

func TestPositionsAsText(t *testing.T) {
	for text, want := range map[string]Position{"0": {}, "12-0123456789abcdef": {12, "0123456789abcdef"}, "9223372036854775807-0000000000000000": {1<<63 - 1, "0000000000000000"}} {
		var read Position
		if err := read.UnmarshalText([]byte(text)); err != nil || read != want {
			t.Errorf("%s: got %+v, %v", text, read, err)
		}
		if written, err := want.MarshalText(); err != nil || string(written) != text {
			t.Errorf("%+v: got %s, %v", want, written, err)
		}
	}
	for _, text := range []string{"", "1", "-", "0-0123456789abcdef", "01-0123456789abcdef", "-1-0123456789abcdef", "+1-0123456789abcdef", "1-0123456789ABCDEF", "1-0123456789abcde", "1-0123456789abcdef0",
		"1-0123456789abcdef\n", " 1-0123456789abcdef", "9223372036854775808-0123456789abcdef"} {
		var read Position
		if err := read.UnmarshalText([]byte(text)); err == nil {
			t.Errorf("%q gives %+v", text, read)
		}
	}
}

// A device reads the description that the server writes.
func TestDatesAreReadAsTheyAreWritten(t *testing.T) {
	want := SyncServer{Protocol: SyncProtocol, ServerID: "id", Time: Moment(time.UnixMilli(1_800_000_000_123).UTC()), Device: "laptop"}
	text, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	var read SyncServer
	if err := json.Unmarshal([]byte(text), &read); err != nil || read != want {
		t.Errorf("got %+v, %v", read, err)
	}
	for _, text := range []string{`"yesterday"`, `12`, `"2026-12-27"`} {
		if err := json.Unmarshal([]byte(text), new(Moment)); err == nil {
			t.Errorf("%s is read as a date", text)
		}
	}
}

// Every byte counts for the hash, so nothing may change on the way.
func TestRevisionsStayTheSameInJSON(t *testing.T) {
	properties, err := notes.ParseProperties([]byte(`{"b":1.50,"a":"\u2028 \" \\ / <é\u007f","c":[1e400,{}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]notes.SharedRevision{
		"a merge": {ID: "A", NoteID: "n", ParentID: "B", SecondParentID: "C", Created: time.UnixMilli(1_800_000_000_123).UTC(), NoteCreated: time.UnixMilli(-62_135_596_800_000).UTC(),
			Author: "agent:été", Hash: []byte{0, 1, 0xff}, Hidden: true, Deleted: true,
			Content: notes.Content{Title: "a<b>&\u202e", Kind: "note", Body: "\x00\x1f\u007f\u0085\r\n\u2028\ufffd\U0001F600\t\"\\", Aliases: []string{"x", "y"}, Properties: properties}},
		// The core refuses this date, and only this note may fail for it.
		"after the year 9999": {Created: time.Date(12000, 1, 1, 0, 0, 0, 0, time.UTC), NoteCreated: time.UnixMilli(0).UTC(), Hash: []byte{1}, Content: notes.Content{Aliases: []string{}}},
	} {
		text, err := Encode(NewSyncRevision(want))
		if err != nil {
			t.Fatal(err)
		}
		read, err := Parse[SyncRevision]([]byte(text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := read.Shared(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, %v, want %+v", name, got, err, want)
		}
	}
	for _, properties := range []string{"", "[]", `{"a":1,"a":2}`, `{"a":"\ud800"}`} {
		if _, err := (SyncRevision{Properties: properties}).Shared(); !errors.Is(err, notes.ErrBadRevision) || KindOf(err).Name != "bad_revision" {
			t.Errorf("%q: %v", properties, err)
		}
	}
	long := `{"a":[` + strings.Repeat("[],", notes.MaxDetailsSize/3) + `0]}`
	if _, err := (SyncRevision{Properties: long}).Shared(); !errors.Is(err, notes.ErrBadRevision) || KindOf(err).Name != "over_limit" {
		t.Errorf("properties over the limit: %v", err)
	}
}
