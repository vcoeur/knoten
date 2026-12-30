package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

const mit = "Permission is hereby granted, free of charge, to any person. The above copyright notice and this permission notice shall be included in all copies"

func TestLicensesInATextAreKnown(t *testing.T) {
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"go.txt": "BSD-3-Clause", "apache-2.0.txt": "Apache-2.0", "font-nunito.txt": "OFL-1.1", "font-comic-shanns.txt": "MIT",
		"unicode.txt": "Unicode-3.0", "harfbuzz.txt": "MIT-Modern-Variant", "zlib.txt": "Zlib", "sqlite.txt": "blessing",
		"font-awesome.txt": "CC-BY-4.0", "katex-glyphs.txt": "OFL-1.1", "subset-font.txt": "BSD-3-Clause"} {
		if got := licensesIn(added{file: file}.text()); !slices.Equal(got, []string{want}) {
			t.Errorf("%s holds %q, want %s", file, got, want)
		}
	}
	if got := licensesIn("All rights reserved"); got != nil {
		t.Errorf("a text without a license holds %q", got)
	}
}

func TestALibraryThatNeedsALookIsRefused(t *testing.T) {
	good := library{Name: "good", Version: "1.0", License: "MIT", Texts: []string{mit}}
	text, _, err := compose("the license of knoten", []library{good, {Name: "twin", Texts: []string{mit}}})
	if err != nil || strings.Count(text, mit) != 1 || !strings.Contains(text, "good 1.0\ntwin\n\n"+mit) || !strings.Contains(text, "License expression: MIT\n") {
		t.Errorf("%v in\n%s", err, text)
	}
	for want, bad := range map[string]library{
		"no license text":               {Name: "bad", License: "MIT"},
		"unexpected license: its text":  {Name: "bad", Texts: []string{mit, "GNU GENERAL PUBLIC LICENSE\nVersion 2"}},
		"unexpected license: MPL-2.0":   {Name: "bad", License: "MPL-2.0", Texts: []string{"Mozilla Public License Version 2.0"}},
		"not known: \"All rights":       {Name: "bad", License: "MIT", Texts: []string{"All rights reserved"}},
		"not known: \"Only for my":      {Name: "bad", License: "MIT", Texts: []string{mit, "Only for my friends"}},
		"not known: \"Pay me":           {Name: "bad", License: "(MPL-2.0 OR Apache-2.0)", Texts: []string{"Apache License Version 2.0", "Pay me"}},
		"the words \"LGPL\"":            {Name: "bad", Texts: []string{mit + "\nThe folder extra is under LGPL-2.1."}},
		"the words \"GPL\"":             {Name: "bad", Texts: []string{mit + "\nThe folder extra is under GPLv3."}},
		"the words \"GNU Lesser":        {Name: "bad", Texts: []string{mit + "\nGNU Lesser General\nPublic License"}},
		"the words \"CC BY\"":           {Name: "bad", Texts: []string{mit + "\nPictures: CC BY 4.0"}},
		"the words \"CC BY\" ":          {Name: "bad", icons: true, Texts: []string{mit + "\nCC BY-SA 4.0"}},
		"unexpected license: CC-BY-4.0": {Name: "bad", License: "CC-BY-4.0", Texts: []string{"Creative Commons Attribution 4.0 International"}},
		"says that its license is GPL-": {Name: "bad", License: "GPL-3.0-only", Texts: []string{mit}},
	} {
		if _, _, err := compose("", []library{good, bad}); err == nil || !strings.Contains(err.Error(), strings.TrimSpace(want)) {
			t.Errorf("%v, want an error with %q", err, want)
		}
	}
}

func TestIconsMayBeUnderCCBY(t *testing.T) {
	icons := library{Name: "icons", License: "CC-BY-4.0", icons: true, Texts: []string{"Creative Commons Attribution 4.0 International, CC BY 4.0"}}
	if text, _, err := compose("", []library{icons}); err != nil || !strings.Contains(text, "License expression: CC-BY-4.0 AND MIT\n") {
		t.Errorf("%v in\n%s", err, text)
	}
}

func TestAnotherVersionOfALibraryWithPartsByOthersIsRefused(t *testing.T) {
	if _, err := complete([]library{{Name: "@excalidraw/excalidraw", Version: "99.0.0", Texts: []string{mit}}}); err == nil {
		t.Error("nobody has looked at version 99")
	}
}
