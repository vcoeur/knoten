package exchange

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/turns"
)

// What was read can be sent back without changing anything, also what only a later version or a merge can have put there.
func TestASchemaComesBackTheSame(t *testing.T) {
	schema := notes.Schema{Today: "journal",
		Types: map[string]notes.TypeRule{
			"journal": {Kind: notes.KindNote, MeantFor: "One day", Requires: []string{"date"}, Suggests: []string{"mood", "gone"}},
			"claim":   {Kind: "argument", Suggests: []string{"mood"}},
			"":        {Kind: notes.KindEntity},
			"a\nb":    {Kind: notes.KindInbox},
		},
		Properties: map[string]notes.PropertyRule{
			"mood":   {Form: "colour", Several: true},
			"people": {Form: notes.FormLink, To: &notes.Destination{Kind: notes.KindEntity, Types: []string{"gone"}}},
			"any":    {Form: notes.FormLink, To: &notes.Destination{Kind: notes.KindEntity}},
			"date ":  {Form: notes.FormText},
		}}
	for name, counts := range map[string]*notes.NoteCounts{"counted": {ByKind: map[string]int{"note": 2}, ByType: map[string]int{"journal": 1}}, "not counted": nil} {
		encoded, err := Encode(NewSchema(schema, "REVISION", counts))
		if err != nil {
			t.Fatal(err)
		}
		read, err := Parse[Schema]([]byte(encoded))
		if err != nil {
			t.Fatal(err)
		}
		got, problems := read.Rules()
		want, _ := json.Marshal(schema)
		if compared, _ := json.Marshal(got); string(compared) != string(want) || len(problems) > 0 {
			t.Errorf("%s: %s became %s, with %v", name, want, compared, problems)
		}
	}
}

func TestRulesOfASchema(t *testing.T) {
	for text, want := range map[string]struct {
		properties []string
		problems   string
	}{
		`{"properties":{"date":{"form":"date"},"source":{"form":"link","to":{"kind":"source"}}}}`:                   {nil, ""},
		`{"properties":{"date":{"form":"date","fixed":true},"files":{"form":"file","several":true,"to":null}}}`:     {nil, ""},
		`{"properties":{"date":{"form":"text"}}}`:                                                                   {[]string{"date"}, ""},
		`{"properties":{"source":{"form":"link","to":{"kind":"source","types":["book"]}}}}`:                         {[]string{"source"}, ""},
		`{"properties":{"mood":{"form":"text","fixed":true}}}`:                                                      {[]string{"mood"}, ""},
		`{"kinds":[{"kind":"note","types":[{"type":"a"}]},{"kind":"note","types":[{"type":"b"}]}]}`:                 {nil, ""},
		`{"kinds":[{"kind":"note","types":[{"type":"a"}]},{"kind":"entity","types":[{"type":"a"}, {"type":"a"}]}]}`: {nil, `type a, "a": it is named twice; type a, "a": it is named twice`},
	} {
		read, err := Parse[Schema]([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		schema, problems := read.Rules()
		var names, sentences []string
		for name := range schema.Properties {
			names = append(names, name)
		}
		for _, problem := range problems {
			sentences = append(sentences, problem.String())
		}
		if !reflect.DeepEqual(names, want.properties) || strings.Join(sentences, "; ") != want.problems {
			t.Errorf("%s has the properties %v and the problems %v", text, names, sentences)
		}
	}
}

func TestManyProblemsOfASchema(t *testing.T) {
	problems := make([]notes.BrokenRule, 250)
	if got := NewSchemaCheck(problems, 7, notes.PageOf[notes.Misfit]{}); len(got.Problems) != 100 || got.MoreProblems != 157 || got.Data == nil {
		t.Errorf("%d problems are listed, and %d more", len(got.Problems), got.MoreProblems)
	}
}

func TestASchemaThatTakesTooLongToCount(t *testing.T) {
	schema := notes.Schema{Types: map[string]notes.TypeRule{"idea": {Kind: notes.KindNote}}}
	described, err := NewCountedSchema(schema, "REVISION", notes.NoteCounts{}, notes.ErrTooSlow)
	if err != nil || described.Revision != "REVISION" || described.Kinds[2].Types[0].Type != "idea" {
		t.Errorf("got %+v, %v", described, err)
	}
	for _, kind := range described.Kinds {
		if kind.Notes != nil || len(kind.Types) > 0 && kind.Types[0].Notes != nil {
			t.Errorf("%s has numbers", kind.Kind)
		}
	}
	for _, failure := range []error{context.Canceled, errors.New("broken"), turns.ErrBusy} {
		if _, err := NewCountedSchema(schema, "REVISION", notes.NoteCounts{}, failure); err != failure {
			t.Errorf("%v became %v", failure, err)
		}
	}
}

func TestPropertyFilter(t *testing.T) {
	for given, want := range map[string]notes.PropertyFilter{"a=b": {Name: "a", Value: "b"}, "a=b=c": {Name: "a", Value: "b=c"}, " a = b ": {Name: " a ", Value: " b "}, "a==": {Name: "a", Value: "="}} {
		if got, err := PropertyFilter(given); err != nil || got != want {
			t.Errorf("%q: %+v, %v", given, got, err)
		}
	}
	for _, given := range []string{"", "a", "=b", "=", "a=", "a= \t", strings.Repeat("x", 9000)} {
		if got, err := PropertyFilter(given); err == nil || len(err.Error()) > 2*notes.MaxNameSize {
			t.Errorf("%.20q: %+v, %v", given, got, err)
		}
	}
}
