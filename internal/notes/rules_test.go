package notes

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTitles(t *testing.T) {
	for title, want := range map[string]string{
		"Plain": "Plain", "  spaces around ": "spaces around", "Été à Nîmes": "Été à Nîmes", "a [b] c": "a [b] c", "[a": "[a", "a [b]": "a [b]", "a]b": "a]b", "x[": "x[",
		"": "", " \t ": "", "two\nlines": "", "carriage\rreturn": "", "line\u2028separator": "", "nul\x00": "", "tab\there": "",
		"a [[b": "", "a ]] b": "", "a|b": "", "C#": "", "bad\xff": "", "a]": "", "]": "", "a [b] c]": "", "a ]": "", `a\`: "",
	} {
		got, err := cleanTitle(title)
		if got != want {
			t.Errorf("%q: got %q", title, got)
		}
		if want == "" {
			requireError(t, title, err, ErrBadTitle)
		}
	}
	for _, pair := range [][2]string{{"Straße", "STRASSE"}, {"café", "CAFE\u0301"}, {"ΟΔΟΣ", "οδος"}, {"Å", "\u212b"}} {
		if titleKey(pair[0]) != titleKey(pair[1]) {
			t.Errorf("%q and %q are different titles", pair[0], pair[1])
		}
	}
	if titleKey("café") == titleKey("cafe") {
		t.Error("accents do not count in titles")
	}
}

func TestKinds(t *testing.T) {
	for kind, isGood := range map[string]bool{
		"note": true, "my-kind-2": true, "": false, "Note": false, "a b": false, "été": false, "a_b": false, "a\n": false,
	} {
		if err := checkKind(kind); (err == nil) != isGood {
			t.Errorf("%q: %v", kind, err)
		}
	}
}

func TestProperties(t *testing.T) {
	for text, want := range map[string]string{
		`{}`:    `{}`,
		` { } `: `{}`,
		`{"b":1, "a":{"d":[1,"x",true,null],"c":0}}`:                               `{"a":{"c":0,"d":[1,"x",true,null]},"b":1}`,
		`{"n":12345678901234567890.12345678901234567890,"e":1E400,"z":1.0,"m":-0}`: `{"e":1E400,"m":-0,"n":12345678901234567890.12345678901234567890,"z":1.0}`,
		`{"t":"<é> \u00e9 \ud83d\ude00 \\ud800"}`:                                  `{"t":"<é> é 😀 \\ud800"}`,
		`{"a":1,"a":2}`:            "",
		`{"x":{"a":1,"\u0061":2}}`: "",
		`{"t":"\ud800"}`:           "",
		`{"t":"\ud800\u0041"}`:     "",
		`{"t":"\udc00"}`:           "",
		"{\"t\":\"\xff\"}":         "",
		`[1]`:                      "",
		`null`:                     "",
		`{"a":1} {}`:               "",
		``:                         "",
		strings.Repeat(`{"a":`, 200_000) + "1" + strings.Repeat("}", 200_000): "",
	} {
		got, err := ParseProperties([]byte(text))
		if want == "" {
			requireError(t, text[:min(len(text), 40)], err, ErrBadProperties)
			continue
		}
		if err != nil || got.String() != want {
			t.Errorf("%s: got %s, %v", text, got, err)
		}
		if again, err := ParseProperties([]byte(got.String())); err != nil || again != got {
			t.Errorf("%s changes when it is read again: %s, %v", got, again, err)
		}
	}
	var decoded struct{ Properties Properties }
	if err := json.Unmarshal([]byte(`{"Properties":{"b":1,"a":2}}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if encoded, err := json.Marshal(decoded); err != nil || string(encoded) != `{"Properties":{"a":2,"b":1}}` {
		t.Errorf("got %s, %v", encoded, err)
	}
}

func TestLinksInMarkdown(t *testing.T) {
	link := func(target, heading, label string) noteLink { return noteLink{target, heading, label} }
	for body, want := range map[string][]noteLink{
		"[[A]]":                            {link("A", "", "")},
		"[[A#h]] [[A|t]] [[A#h|t]]":        {link("A", "h", ""), link("A", "", "t"), link("A", "h", "t")},
		"[[ A b ]]":                        {link("A b", "", "")},
		"![[A]]!":                          {link("A", "", "")},
		"# Head [[A]]\n\n- [[B]]\n> [[C]]": {link("A", "", ""), link("B", "", ""), link("C", "", "")},
		"| [[A\\|t]] | [[B]] |\n|---|---|": {link("A", "", "t"), link("B", "", "")},
		"**[[A*b*c]]** _[[d_e]]_":          {link("A*b*c", "", ""), link("d_e", "", "")},
		"[[a`b]] `c`":                      {link("a`b", "", "")},
		"[[Plan [draft]]]":                 {link("Plan [draft]", "", "")},
		"[see [[A]]] [x [[B]]](u)":         {link("A", "", ""), link("B", "", "")},
		"[[broken [[A]]":                   {link("A", "", "")},
		"[[A]]\r\n[[B]]\r\n":               {link("A", "", ""), link("B", "", "")},
		"`[[A]]` ``[[B]]``":                nil,
		"```\n[[A]]\n```\n~~~\n[[B]]":      nil,
		"    [[A]]":                        nil,
		"\\[[A]] [\\[A]]":                  nil,
		"[[]] [[ ]] [[#h]] [[|t]]":         nil,
		"[[A\nb]] [[A":                     nil,
		"<!-- [[A]] -->":                   nil,
		"<a title=\"[[A]]\">x</a>":         nil,
	} {
		if got := parseMarkdown(body).links; !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}

func TestTagsInMarkdown(t *testing.T) {
	for body, want := range map[string][]string{
		"#One #two, (#three) #one":                        {"one", "three", "two"},
		"#a-b_c/d2 #é #ÉTÉ #Ete\u0301":                    {"a-b_c/d2", "eté", "é", "été"},
		"#中文 #हिन्दी #Привет":                             {"привет", "हिन्दी", "中文"},
		"_#a_ **#b** #c- #d/ #e.":                         {"a", "b", "c", "d", "e"},
		"- #a\n> #b":                                      {"a", "b"},
		"# Title #a\n\n#b\n===":                           nil,
		"`#a`\n\n    #b\n\n```\n#c\n```":                  nil,
		"[#a](u) [[N#b]] [[#c]] ![#d](u) <http://x#e>":    nil,
		"http://x.org/#a http://x.org/?q=#b www.x.org/#c": nil,
		"C# a#b #1 #-a ## \\#a &#xe9; <i id=\"#f\">":      nil,
	} {
		if got := parseMarkdown(body).tags; !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", body, got, want)
		}
	}
}

func TestFold(t *testing.T) {
	for text, want := range map[string]string{
		"Cœur ŒUVRE": "coeur oeuvre", "Æsir ǽ": "aesir ae", "Straße ẞ": "strasse ss", "ÉTÉ E\u0301": "ete e",
		"ΟΔΟΣ ὁδός": "οδοσ οδοσ", "İstanbul": "istanbul", "한국": "\u1112\u1161\u11ab\u1100\u116e\u11a8", "a\x00b": "a\x00b",
	} {
		if got := fold(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

func TestQueries(t *testing.T) {
	for query, want := range map[string]string{
		"one two":             `"one" AND "two" *`,
		`"one two" three`:     `"one two" AND "three" *`,
		`three "one two"`:     `"three" AND "one two"`,
		`"unfinished phrase`:  `"unfinished" AND "phrase" *`,
		"a":                   `"a"`,
		"É":                   `"e"`,
		"a b":                 `"a" AND "b" *`,
		"foo-bar.baz":         `"foo bar baz" *`,
		"NOT a* OR ^(b) {c}:": `"not" AND "a" AND "or" AND "b" AND "c" *`,
		"\x00a\x00b":          `"a b" *`,
		`"" " " !!! ***`:      ``,
		"a É a e a":           `"a" AND "e"`,
		`"a b" c "A b" a-b`:   `"a b" AND "c"`,
		"":                    ``,
	} {
		if got := expression(parseQuery(query)); got != want {
			t.Errorf("%q: got %s, want %s", query, got, want)
		}
	}
}

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("mot ", 200)
	for _, example := range []struct{ body, query, want string }{
		{"short body", "body", "short body"},
		{"no match here", "absent", "no match here"},
		{"", "x", ""},
		{long + "Le CŒUR bat. " + long, "coeur", strings.Repeat("mot ", 14) + "Le CŒUR bat. " + strings.TrimSpace(strings.Repeat("mot ", 32))},
		{strings.Repeat("é", 300) + "-zed", "zed", strings.Repeat("é", 59) + "-zed"},
	} {
		got := excerpt(example.body, parseQuery(example.query), time.Now().Add(time.Minute))
		if got != example.want {
			t.Errorf("%q in %.20q: got %q, want %q", example.query, example.body, got, example.want)
		}
	}
	if got := excerpt("start "+long+"zed", parseQuery("zed"), time.Now()); !strings.HasPrefix(got, "start mot") {
		t.Errorf("without time to look: got %q", got)
	}
}

// This text is part of the hash of a revision, so it must stay the same with every version of Go. docs/internals.md
// describes it.
func TestTextOfPropertiesNeverChanges(t *testing.T) {
	const written = "{\"\U0001f600\":1, \"\uffff\":2, \"é\":3, \"Z\":1.50, \"a\\u2028\\n\":[], " +
		"\"text\":\"é<>&'\u007f\u2028\u2029\\/\\\"\\\\\\b\\f\\n\\r\\t\\u0000\\u001F\"}"
	const wantText = `{"Z":1.50,"a\u2028\n":[],"text":"é<>&'` + "\u007f" + `\u2028\u2029/\"\\\b\f\n\r\t\u0000\u001f","é":3,"` + "\uffff\":2,\"\U0001f600\":1}"
	const wantHash = "edbda74a4fbbe9199572501e0fa35509bd4950c2ff7b61807c5eb23e1bf7aa37"
	properties, err := ParseProperties([]byte(written))
	if must(t, properties, err).String() != wantText {
		t.Errorf("got  %s\nwant %s", properties, wantText)
	}
	if hash := hex.EncodeToString(revision{state: state{Content: Content{Properties: properties}}}.hash()); hash != wantHash {
		t.Errorf("got the hash %s", hash)
	}
}

func TestNameLimit(t *testing.T) {
	notebook := newNotebook(t)
	longest, tooLong := strings.Repeat("n", MaxNameSize), strings.Repeat("n", MaxNameSize+1)
	growing := strings.Repeat("\u0958", MaxNameSize/4) // It is stored as two characters, so 750 bytes become 1,500.
	for name, content := range map[string]Content{
		"title": {Title: tooLong}, "alias": {Title: "a", Aliases: []string{tooLong}}, "kind": {Title: "a", Kind: tooLong},
		"key of a title": {Title: growing}, "key of an alias": {Title: "a", Aliases: []string{growing}},
	} {
		_, err := notebook.Create(t.Context(), Owner(), content, false)
		if requireError(t, name, err, ErrTooLong); err != nil && !strings.Contains(err.Error(), "1000") {
			t.Errorf("%s: the error does not name the limit: %v", name, err)
		}
	}
	target, err := notebook.Import(t.Context(), Owner(), Imported{ID: "00000000-0000-4000-8000-000000000001", Created: time.UnixMilli(1),
		Updated: time.UnixMilli(1), Content: Content{Title: longest, Aliases: []string{longest[1:]}, Kind: longest}}) // Such a kind can only be an old one.
	must(t, target, err)
	body := fmt.Sprintf("[[%s]] [[%s|text]] [[%s]] #%s #%s #%s", longest, tooLong, growing, longest, tooLong, growing)
	note := createNote(t, notebook, "Links", body)
	links, err := notebook.Links(t.Context(), Owner(), note.ID)
	if must(t, links, err); len(links) != 1 || links[0].Note == nil || links[0].Note.ID != target.ID {
		t.Errorf("%d links are recorded, want 1", len(links))
	}
	tags, err := notebook.Tags(t.Context(), Owner(), WholeList)
	if must(t, tags, err); len(tags.Items) != 1 || tags.Items[0].Tag != longest {
		t.Errorf("%d tags are recorded, want 1", tags.Total)
	}
	if note.Body != body {
		t.Error("the text was changed")
	}
	_, err = notebook.Resolve(t.Context(), Owner(), tooLong)
	requireError(t, "looking up a long title", err, ErrTooLong)
	for tag, want := range map[string]int{"#" + longest: 1, tooLong: 0} {
		if found, err := notebook.List(t.Context(), Owner(), Filter{Tag: tag}, Page{}); must(t, found, err).Total != want {
			t.Errorf("%d notes have a tag of %d bytes, want %d", found.Total, len(tag), want)
		}
	}
	if terms := parseQuery("one " + strings.Repeat("a-", 10_000)); len(terms) != 2 || len(terms[1].words) != 15 || terms[1].isPrefix {
		t.Errorf("a long query is not cut: %+v", terms)
	}
	requireHealthy(t, notebook)
}
