package vault

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vcoeur/knoten/internal/notes"
)

func noteWith(content notes.Content) notes.Note {
	date := time.Date(2026, 1, 31, 10, 11, 12, 345e6, time.UTC)
	return notes.Note{Summary: notes.Summary{ID: "01a2af23-c32c-7cf9-ba30-a47149ff8998", Title: content.Title, Kind: "note", Created: date, Updated: date.Add(time.Hour)},
		Body: content.Body, Aliases: content.Aliases, Properties: content.Properties}
}

// renderNote itself fails if the text does not give the same note again.
func TestEveryTextSurvivesTheFile(t *testing.T) {
	for _, text := range specialTexts {
		quoted := jsonText(text)
		note := noteWith(notes.Content{Title: text, Body: text, Aliases: []string{text, "other"},
			Properties: properties(t, `{"value":`+quoted+`,"list":[`+quoted+`,{`+quoted+`:`+quoted+`}],`+jsonText("k"+text)+`:1}`)})
		written, err := renderNote(note)
		if err != nil {
			t.Errorf("%q: %v", text, err)
		}
		if !strings.HasSuffix(written, "---\n\n"+text) {
			t.Errorf("%q: the body is not at the end as it is", text)
		}
	}
	random := newRandom(t)
	for range 3000 {
		note := noteWith(notes.Content{Title: randomText(random, 4), Body: randomText(random, 10), Aliases: []string{randomText(random, 3)},
			Properties: properties(t, randomObject(random, 3))})
		if _, err := renderNote(note); err != nil {
			t.Fatalf("%v: %+v", err, note)
		}
	}
}

func TestExtremePropertiesSurviveTheFile(t *testing.T) {
	deep := strings.Repeat(`{"a":[`, 4900) + "1" + strings.Repeat("]}", 4900)
	for name, text := range map[string]string{
		"deep":            `{"a":` + deep + `}`,
		"deep and nested": `{"title":` + deep + `}`,
		"long key":        `{"` + strings.Repeat("k", 5000) + `":{"` + strings.Repeat("é", 5000) + `":1},"title":{"` + strings.Repeat("m", 1100) + `":1}}`,
		"many":            `{"a":[` + strings.Repeat("1,", 200_000) + `1]}`,
		"reserved":        `{"knoten":1,"id":2,"title":3,"kind":4,"aliases":5,"created":6,"updated":7,"hidden":8,"properties":{"properties":9}}`,
	} {
		if _, err := renderNote(noteWith(notes.Content{Title: name, Properties: properties(t, text)})); err != nil {
			t.Errorf("%s: %.200v", name, err)
		}
	}
}

func TestTheFileIsReadable(t *testing.T) {
	note := noteWith(notes.Content{Title: "Été 2026", Body: "Text\n", Aliases: []string{"Summer"},
		Properties: properties(t, `{"year":2026,"title":"Another","price":1.50,"tags":["a","b c"],"url":"https://example.org"}`)})
	note.Hidden = true
	written, err := renderNote(note)
	want := `---
knoten: 1
id: "01a2af23-c32c-7cf9-ba30-a47149ff8998"
title: Été 2026
kind: note
aliases: [Summer]
created: "2026-01-31T10:11:12.345Z"
updated: "2026-01-31T11:11:12.345Z"
hidden: true
price: 1.50
tags: [a, b c]
url: "https://example.org"
year: 2026
properties: {title: Another}
---

Text
`
	if must(t, written, err) != want {
		t.Errorf("got\n%s", written)
	}
}

func TestYAMLOfOtherPrograms(t *testing.T) {
	for text, want := range map[string]string{
		"a: yes\nb: 1.10\nc: 007\nd: 2026-01-31\ne: ~\nf:\n": `{"a":"yes","b":1.10,"c":"007","d":"2026-01-31","e":null,"f":null}`,
		"tags:\n  - one\n  - 'two'\n":                        `{"tags":["one","two"]}`,
		"a: |\n  two\n  lines\n":                             `{"a":"two\nlines\n"}`,
		"a: &x [1]\nb: *x\n":                                 `{"a":[1],"b":[1]}`,
		"a: !!str 5\n":                                       `{"a":"5"}`,
		"1: one\n":                                           `{"1":"one"}`,
	} {
		matter, err := readYAML(text)
		must(t, matter, err)
		joined, err := joinProperties(matter.fields)
		if must(t, joined, err) != properties(t, want) || len(matter.lost) > 0 {
			t.Errorf("%q gives %s and loses %q", text, joined, matter.lost)
		}
	}
	for _, text := range []string{"a: 1 # comment\n", "# comment\na: 1\n", "a:\n  - 1 # comment\n", "a: 1\n# comment\n", "a:\n  # comment\n  b: 1\n",
		"a: [1, # comment\n  2]\n", "a: # comment\n  - 1\n", "a: !color red\n", "a: | # comment\n  text\n", "# comment\n\n# another\n\na: 1\n"} {
		matter, err := readYAML(text)
		if must(t, matter, err); len(matter.lost) == 0 {
			t.Errorf("%q: the loss is not noticed", text)
		}
	}
	bomb := "a: &a [1,1,1,1,1,1,1,1,1,1]\n"
	for name := 'b'; name < 'k'; name++ {
		previous := "*" + string(name-1)
		bomb += string(name) + ": &" + string(name) + " [" + strings.Repeat(previous+",", 9) + previous + "]\n"
	}
	for _, text := range []string{"a: 1\na: 2\n", "- a\n", "text\n", "", "a: [1\n", "a: {b: 1, b: 2}\nc: \x01\n", "a: 1\n...\nb: 2\n", "a: &a [*a]\n", "a: x\u2028y\n", "[1]: 2\n", bomb} {
		if matter, err := readYAML(text); err == nil {
			t.Errorf("%.40q is accepted as %.100v", text, matter)
		}
	}
}

func TestFileNamesAreSafe(t *testing.T) {
	hostile := []string{"../../etc/passwd", "/etc/passwd", `C:\Windows\system32`, `..\..\x`, "CON", "con.txt", "Aux ", "LPT1.tar.gz", "COM¹", ".hidden", "..", ".", "a.", "a ",
		"nul", ".knoten", "a:b", "a\x00b", "a\nb", "~", "-rf", strings.Repeat("x", 1000), strings.Repeat("é", 500), strings.Repeat("\U0001f600", 250), "a/b/c", "?*<>|\""}
	for _, title := range append(hostile, specialTexts...) {
		names := append(noteFileNames(title, "id"), attachmentFileName(strings.Repeat("a", 64), title), attachmentFileName(strings.Repeat("a", 64), title+".png"))
		for _, name := range names {
			beforeDot, _, _ := strings.Cut(name, ".")
			switch {
			case strings.ContainsAny(name, "<>:\"/\\|?*\x00\n\r\t"), strings.HasPrefix(name, "."), strings.HasSuffix(name, "."), strings.HasSuffix(name, " "),
				len(name) > 143, !utf8.ValidString(name), reservedNames.MatchString(strings.TrimSpace(beforeDot)):
				t.Errorf("%.40q has the file name %q", title, name)
			}
		}
	}
	for _, same := range [][2]string{{"Été", "e\u0301te\u0301"}, {"STRASSE", "straße"}, {"a\u200bb", "ab"}, {"ﬁ", "FI"}, {"ı", "I"}} {
		if nameKey(same[0]) != nameKey(same[1]) {
			t.Errorf("%q and %q could be one file", same[0], same[1])
		}
	}
}

func TestReferencesInABody(t *testing.T) {
	body := "[[A]] ![[b.png|200]] `[[code]]` ``a ` [[code]]`` ` [[C#part|text]]\n" +
		"[text](files/a%20b.pdf \"title\") ![](<c d.png>) [web](https://example.org/a.pdf) [x](e(1).pdf)\n" +
		"```\n[[code]]\n[x](code.pdf)\n```\n    [[indented]]\n[ref]: files/f.pdf\n~~~\n[[never closed]]\n"
	found := []string{}
	for _, reference := range findReferences(body) {
		found = append(found, reference.target)
		if reference.form == addressReference && body[reference.start:reference.end] != reference.target {
			t.Errorf("%+v has the wrong place", reference)
		}
	}
	want := []string{"A", "b.png", "C", "files/a%20b.pdf", "c d.png", "https://example.org/a.pdf", "e(1).pdf", "indented", "files/f.pdf"}
	if !slices.Equal(found, want) {
		t.Errorf("found %q, want %q", found, want)
	}
	for _, hostile := range []string{"[[", "](", "`", "``` ` ", "[[a]", "[a]: <", "](((((", "`` ` ``` "} {
		started := time.Now()
		findReferences(strings.Repeat(hostile, 1<<20/len(hostile)))
		if taken := time.Since(started); taken > 10*time.Second {
			t.Errorf("%q takes %v", hostile, taken)
		}
	}
}
