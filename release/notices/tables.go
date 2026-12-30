package main

import (
	"os"
	"path/filepath"
	"strings"
)

// accepted are the licenses that only ask to keep a notice, or for nothing. A program under the MIT license can hold all of them.
// Fonts under the OFL must not be sold by themselves, and a changed font needs another name if its license reserves the name.
var accepted = []string{"0BSD", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "CC0-1.0", "ISC", "MIT", "MIT-0", "MIT-Modern-Variant", "OFL-1.1",
	"Unicode-3.0", "Zlib", "blessing"}

// acceptedForIcons also asks to say whether the work was changed. Icons are not mixed with code, so this is easy to keep.
var acceptedForIcons = []string{"CC-BY-4.0"}

// choices are what knoten takes where a library lets it choose.
var choices = map[string]string{"(MPL-2.0 OR Apache-2.0)": "Apache-2.0"}

// added is a license whose text is in release/licenses, because the library comes without it.
type added struct {
	name, version, license, file string
	isMore                       bool // The library has a text, and this one belongs to it too.
	icons                        bool
}

func (a added) text() string {
	content, err := os.ReadFile(filepath.Join(addedText, a.file))
	if err != nil {
		return "" // Then the library counts as one without a text.
	}
	return string(content)
}

func (a added) as(name, holder string) library {
	return library{Name: name, Version: a.version, Holder: holder, License: a.license, Texts: []string{strings.TrimSpace(a.text())}, icons: a.icons}
}

const standardLibrary = "the standard library of Go"

var missingTexts = map[string]added{
	standardLibrary:          {file: "go.txt"},
	"@excalidraw/excalidraw": {file: "excalidraw.txt"},
	"@radix-ui":              {file: "radix-ui.txt"},
	"fastdom":                {file: "fastdom.txt"},
	"crc-32":                 {file: "apache-2.0.txt", isMore: true}, // Its own text only names the Apache license.
	"pako":                   {file: "zlib.txt", isMore: true},
}

// partsByOthers are in a library that does not say so in a way that a program can read: code, icons and fonts that its authors copied
// from elsewhere. They are listed for each version that somebody has looked at. An empty version of a part is one that nobody knows.
var partsByOthers = map[string]map[string][]added{
	standardLibrary: {"": {
		{name: "data of Unicode", license: "Unicode-3.0", file: "unicode.txt"},
		{name: "memmove of Inferno", license: "MIT", file: "inferno.txt"},
	}},
	"go.yaml.in/yaml/v4": {"v4.0.0": {{name: "libyaml", license: "MIT", file: "libyaml.txt"}}}, // Its NOTICE only gives the address of the text.
	// See main.c and build.sh in its folder build. Its part parser has a license of its own, and vec1, rtree and spellfix are not linked.
	"github.com/ncruces/go-sqlite3-wasm/v6": {"v6.8.35500": {
		{name: "SQLite", version: "3.55.0", license: "blessing", file: "sqlite.txt"},
		{name: "the C library of wasm2go", version: "0.4.25", license: "MIT", file: "wasm2go.txt"},
	}},
	"@excalidraw/excalidraw": {"0.18.1": {
		// It cuts fonts to size with two programs in WebAssembly. See packages/excalidraw/subset in its source.
		{name: "subset-font", license: "BSD-3-Clause", file: "subset-font.txt"},
		{name: "HarfBuzz", license: "MIT-Modern-Variant", file: "harfbuzz.txt"},
		{name: "harfbuzzjs", version: "0.3.6", license: "MIT", file: "harfbuzzjs.txt"},
		{name: "Zephyr", license: "Apache-2.0", file: "apache-2.0.txt"}, // The license of harfbuzzjs names it.
		{name: "WOFF2", license: "MIT", file: "woff2.txt"},
		{name: "Brotli", license: "MIT", file: "brotli.txt"},
		{name: "fonteditor-core", license: "MIT", file: "fonteditor-core.txt"},
		{name: "Emscripten", license: "MIT", file: "emscripten.txt"},
		{name: "musl", license: "MIT", file: "musl.txt"},
		// See components/icons.tsx, components/hyperlink/helpers.ts and renderer/renderElement.ts.
		{name: "the icons of Font Awesome Free", version: "5", license: "CC-BY-4.0", file: "font-awesome.txt", icons: true},
		{name: "the icons of Tabler", license: "MIT", file: "tabler-icons.txt", icons: true},
		{name: "the icons of Feather", license: "MIT", file: "feather.txt", icons: true},
		{name: "the icons of Storybook", license: "MIT", file: "storybook.txt", icons: true},
		// Single functions, whose comments name their source.
		{name: "lodash", version: "5", license: "MIT", file: "lodash-5.txt"},
		{name: "clipboard.js", license: "MIT", file: "clipboard.txt"},
		{name: "klona", license: "MIT", file: "klona.txt"},
		{name: "p-try", license: "MIT", file: "p-try.txt"},
		{name: "proposal-relative-indexing-method", license: "MIT", file: "proposal-relative-indexing-method.txt"},
	}},
	"@floating-ui/react-dom":      {"2.1.10": {{name: "fast-deep-equal", license: "MIT", file: "fast-deep-equal.txt"}}},
	"@radix-ui/react-focus-scope": {"1.1.2": {{name: "focus-layers", license: "MIT", file: "focus-layers.txt"}}},
	"@upsetjs/venn.js":            {"2.0.0": {{name: "fmin", version: "0.0.4", license: "BSD-3-Clause", file: "fmin.txt"}}},
	// Its build takes in the last three, which it only names as tools for its own development.
	"cytoscape": {"3.35.1": {
		{name: "Thenable", license: "MIT", file: "thenable.txt"},
		{name: "jQuery", license: "MIT", file: "jquery.txt"},
		{name: "bezier-easing", license: "MIT", file: "bezier-easing.txt"},
		{name: "Framer.js", license: "MIT", file: "framer.txt"},
		{name: "heap", version: "0.2.7", license: "MIT", file: "heap.txt"},
		{name: "lodash", version: "4.18.1", license: "MIT", file: "lodash.txt"},
		{name: "gl-matrix", version: "3.4.3", license: "MIT", file: "gl-matrix.txt"},
	}},
	"dompurify": {"3.5.2": {{name: "regenerator-runtime", license: "MIT", file: "regenerator.txt"}}},
	"katex": {"0.16.47": {
		{name: "React", license: "Apache-2.0", file: "apache-2.0.txt"}, // Two functions, from before React had the MIT license.
		{name: "shapes from the fonts of KaTeX", license: "OFL-1.1", file: "katex-glyphs.txt"},
	}},
	"layout-base": {"1.0.2": {}, "2.0.1": {{name: "JamaJS", license: "Apache-2.0", file: "apache-2.0.txt"}}},
	"mermaid": {"11.17.2": {
		{name: "Jison", license: "MIT", file: "jison.txt"}, // Its parsers are made by it, and hold its code.
		{name: "entity-decode", version: "2.0.1", license: "MIT", file: "entity-decode.txt"},
	}},
	"rolldown":    {"1.6.0": {{name: "esbuild", license: "MIT", file: "esbuild.txt"}}},
	"tailwindcss": {"4.3.5": {{name: "modern-normalize", license: "MIT", file: "modern-normalize.txt"}}},
}

// copiedPackages are npm packages whose code is inside another one.
var copiedPackages = map[string]added{
	"@chevrotain/gast":                   {license: "Apache-2.0", file: "apache-2.0.txt"},
	"@chevrotain/regexp-to-ast":          {license: "Apache-2.0", file: "apache-2.0.txt"},
	"@chevrotain/utils":                  {license: "Apache-2.0", file: "apache-2.0.txt"},
	"chevrotain":                         {license: "Apache-2.0", file: "apache-2.0.txt"},
	"chevrotain-allstar":                 {license: "MIT", file: "chevrotain-allstar.txt"},
	"js-yaml":                            {license: "MIT", file: "js-yaml.txt"},
	"langium":                            {license: "MIT", file: "langium.txt"},
	"path-browserify":                    {license: "MIT", file: "path-browserify.txt"},
	"vscode-jsonrpc":                     {license: "MIT", file: "vscode-languageserver.txt"},
	"vscode-languageserver-protocol":     {license: "MIT", file: "vscode-languageserver.txt"},
	"vscode-languageserver-textdocument": {license: "MIT", file: "vscode-languageserver.txt"},
	"vscode-languageserver-types":        {license: "MIT", file: "vscode-languageserver.txt"},
	"vscode-uri":                         {license: "MIT", file: "vscode-uri.txt"},
}

// fontFamilies are the fonts in the pages, by the start of their file names. Those without a text come with a package that has it.
var fontFamilies = map[string]added{
	"Assistant":    {name: "Assistant", license: "OFL-1.1", file: "font-assistant.txt"},
	"CascadiaCode": {name: "Cascadia Code", license: "OFL-1.1", file: "font-cascadia-code.txt"},
	"ComicShanns":  {name: "Comic Shanns", license: "MIT", file: "font-comic-shanns.txt"},
	"Excalifont":   {name: "Excalifont", license: "OFL-1.1", file: "font-excalifont.txt"},
	"Lilita":       {name: "Lilita One", license: "OFL-1.1", file: "font-lilita-one.txt"},
	"Nunito":       {name: "Nunito", license: "OFL-1.1", file: "font-nunito.txt"},
	"Virgil":       {name: "Virgil", license: "OFL-1.1", file: "font-virgil.txt"},
	"geist":        {},
}
