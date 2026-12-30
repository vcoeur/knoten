package main

import (
	"os"
	"path/filepath"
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
		"font-awesome.txt": "CC-BY-4.0", "katex-glyphs.txt": "OFL-1.1", "subset-font.txt": "BSD-3-Clause",
		"sun-math.txt": "SunPro", "cephes.txt": cephes, "fiat-crypto.txt": "BSD-1-Clause", "adiantum.txt": "MIT", "bluebird.txt": "MIT", "dart-sass.txt": "MIT"} {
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

func TestANewVersionOfAnyLibraryNeedsALook(t *testing.T) {
	seen := []library{{Name: "alone", Version: "1.0"}, {Name: "twice", Version: "1.0"}, {Name: "twice", Version: "2.0"}, {Name: "a font"},
		{Name: "part", Version: "7", Holder: "alone"}}
	list := listOf(seen)
	if want := listHeader + "alone 1.0\ntwice 1.0\ntwice 2.0\n"; list != want {
		t.Errorf("the list is\n%s", list)
	}
	if err := checkLookedAt(seen, list); err != nil {
		t.Errorf("all were looked at: %v", err)
	}
	for want, changed := range map[string]library{
		"\n  alone 1.0.1 (looked at: 1.0)\n":       {Name: "alone", Version: "1.0.1"},
		"\n  twice 3.0 (looked at: 1.0 and 2.0)\n": {Name: "twice", Version: "3.0"},
		"\n  new 1.0\n":                      {Name: "new", Version: "1.0"},
		"\n  " + standardLibrary + " 1.99\n": {Name: standardLibrary, Version: "1.99"},
		"\n  alone/v2 1.0\n":                 {Name: "alone/v2", Version: "1.0"},
	} {
		if err := checkLookedAt(append(slices.Clone(seen), changed), list); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want an error with %q", err, want)
		}
	}
}

func TestPartsByOthersComeOnceWithTheirLibrary(t *testing.T) {
	found := complete([]library{{Name: "layout-base", Version: "1.0.2"}, {Name: "layout-base", Version: "2.0.1"}, {Name: "khroma", Version: "2.1.0"}})
	names := []string{}
	for _, one := range found {
		names = append(names, one.String())
	}
	if want := []string{"layout-base 1.0.2", "JamaJS, in layout-base", "layout-base 2.0.1", "khroma 2.1.0", "dart-sass, in khroma"}; !slices.Equal(names, want) {
		t.Errorf("got %q", names)
	}
}

func TestLicenseFilesWithOtherNamesAreRead(t *testing.T) {
	for _, name := range []string{"THIRD-PARTY-LICENSES.txt", "ThirdPartyNotices.txt", "third_party.md", "COPYRIGHT", "CopyrightNotice.txt", "NOTICE.rst", "LICENSE.BSD",
		"MIT-LICENSE", "UNLICENSE", "COPYING.LESSER"} {
		folder := t.TempDir()
		for file, text := range map[string]string{"LICENSE": mit, name: "GNU GENERAL PUBLIC LICENSE", "license.go": "package license", "README.md": "GPL"} {
			if err := os.WriteFile(filepath.Join(folder, file), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		texts, err := licenseTexts(folder)
		if err != nil || len(texts) != 2 {
			t.Errorf("%s: %q, %v", name, texts, err)
		}
		if _, _, err := compose("", []library{{Name: "bad", Texts: texts}}); err == nil || !strings.Contains(err.Error(), "unexpected license") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPiecesFromWebSitesAreNamed(t *testing.T) {
	text, _, err := compose("", []library{{Name: "mermaid", Version: "1", Texts: []string{mit}}})
	const want = "mermaid 1: MIT\n\nA few pieces of some lines each"
	if err != nil || !strings.Contains(text, want) || !strings.Contains(text, "\n- where a line meets a box, in mermaid: https://math.stackexchange.com/questions/108113\n") {
		t.Errorf("%v in\n%s", err, text)
	}
	if strings.Contains(text, "in pica") || strings.Contains(text, "cytoscape") {
		t.Errorf("a library that is not there is named in\n%s", text)
	}
}
