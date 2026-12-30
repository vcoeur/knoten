// Command notices writes the license of everything that is in the program knoten into one text, which internal/licenses embeds.
// It reads the installed Go modules, and what `make web` found in the built pages. It fails if a library has no license text, or a
// license that nobody has looked at, and also if nobody has looked at this version of a library. Run it with `make go-notices`.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/version"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	pagesList = "web/build/libraries.json"
	ownText   = "LICENSE"
	addedText = "release/licenses"
	lookedAt  = "release/looked-at.txt"
	target    = "internal/licenses/notices/licenses.txt"
)

// platforms are those of release/wheels.py: some libraries are only linked on one of them.
var platforms = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64"}

type library struct {
	Name, Version string
	Holder        string `json:"-"` // The library that has this one inside, if any.
	License       string // In the form of SPDX, or empty if only the text says it.
	Texts         []string
	icons         bool // It is only pictures, see acceptedForIcons.
}

func (l library) String() string {
	name := strings.TrimSpace(l.Name + " " + l.Version)
	if l.Holder != "" {
		name += ", in " + l.Holder
	}
	return name
}

func main() {
	accept := flag.Bool("looked", false, "write the versions of all libraries to "+lookedAt+", after looking at the new ones")
	flag.Parse()
	text, summary, err := write(*accept)
	if err == nil {
		err = os.WriteFile(target, []byte(text), 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	fmt.Printf("%sWrote %s, %d bytes\n", summary, target, len(text))
}

func write(accept bool) (text, summary string, err error) {
	linked, err := linkedModules()
	if err != nil {
		return "", "", err
	}
	inPages, err := librariesInPages()
	if err != nil {
		return "", "", err
	}
	own, err := os.ReadFile(ownText)
	if err != nil {
		return "", "", err
	}
	found := slices.Concat(linked, inPages)
	if accept {
		if err := os.WriteFile(lookedAt, []byte(listOf(found)), 0o644); err != nil {
			return "", "", err
		}
	}
	list, err := os.ReadFile(lookedAt)
	if err != nil {
		return "", "", err
	}
	text, summary, err = compose(string(own), found)
	return text, summary, errors.Join(checkLookedAt(found, string(list)), err)
}

const listHeader = `# The versions of the libraries in knoten in which somebody has looked for code, icons and fonts that were copied from others.
# "go run ./release/notices -looked" writes this list. Use it only after looking at what is new: the build stops to ask for that.
`

// listOf returns the libraries with their versions, one in each line. Their parts by others come with them.
func listOf(found []library) string {
	lines := []string{}
	for _, one := range found {
		if one.Holder == "" && one.Version != "" {
			lines = append(lines, one.String())
		}
	}
	slices.Sort(lines)
	return listHeader + strings.Join(slices.Compact(lines), "\n") + "\n"
}

// checkLookedAt returns an error with all libraries that are new, or have another version than in the list.
func checkLookedAt(found []library, list string) error {
	known := strings.Split(strings.TrimSpace(list), "\n")
	unknown := []string{}
	for line := range strings.Lines(strings.TrimPrefix(listOf(found), listHeader)) {
		line = strings.TrimSpace(line)
		if line == "" || slices.Contains(known, line) {
			continue
		}
		earlier := []string{}
		for _, other := range known {
			if number, isSame := strings.CutPrefix(other, line[:strings.LastIndex(line, " ")+1]); isSame {
				earlier = append(earlier, number)
			}
		}
		if len(earlier) > 0 {
			line += " (looked at: " + strings.Join(earlier, " and ") + ")"
		}
		unknown = append(unknown, line)
	}
	if len(unknown) == 0 {
		return nil
	}
	return fmt.Errorf("nobody has looked yet at what these libraries copied from others:\n  %s\n"+
		"Search the source of each for \"license\", \"copyright\" and addresses, and change partsByOthers or webPieces in release/notices/tables.go "+
		"if something came, went or has another version. Then accept these versions with `go run ./release/notices -looked`", strings.Join(unknown, "\n  "))
}

// linkedModules returns the Go modules that are in the program on any platform, and what they hold of others.
func linkedModules() ([]library, error) {
	folders, versions := map[string][]string{}, map[string]string{}
	for _, platform := range platforms {
		system, processor, _ := strings.Cut(platform, "/")
		command := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{$.Dir}}{{end}}{{end}}", "./cmd/knoten")
		command.Env = append(os.Environ(), "GOOS="+system, "GOARCH="+processor, "CGO_ENABLED=0")
		command.Stderr = os.Stderr
		output, err := command.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s: %w", platform, err)
		}
		for line := range strings.Lines(string(output)) {
			fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
			if len(fields) != 4 {
				continue // The standard library, or knoten itself.
			}
			module, version, root := fields[0], fields[1], fields[2]
			versions[module] = version
			// A package can have a license of its own.
			for folder := fields[3]; len(folder) >= len(root); folder = filepath.Dir(folder) {
				if !slices.Contains(folders[module], folder) {
					folders[module] = append(folders[module], folder)
				}
			}
		}
	}
	found := []library{}
	for _, module := range slices.Sorted(maps.Keys(folders)) {
		slices.Sort(folders[module])
		one := library{Name: module, Version: versions[module]}
		for _, folder := range folders[module] {
			texts, err := licenseTexts(folder)
			if err != nil {
				return nil, err
			}
			one.Texts = append(one.Texts, texts...)
		}
		found = append(found, one)
	}
	// Without the last number: a version such as 1.26.12 only corrects faults, and comes almost every month.
	language := strings.TrimPrefix(version.Lang(runtime.Version()), "go")
	return complete(append(found, library{Name: standardLibrary, Version: language})), nil
}

// licenseFile finds names such as LICENSE-MIT, COPYRIGHT and THIRD-PARTY-LICENSES.txt, but no code. web/libraries.ts has the same two patterns.
var (
	licenseFile = regexp.MustCompile(`(?i)licen[sc]e|copying|copyright|notice|patents|third.?party`)
	codeFile    = regexp.MustCompile(`(?i)\.(c|css|go|h|jsx?|cjs|mjs|map|py|s|sh|svg|tsx?|cts|mts)$`)
)

func licenseTexts(folder string) (texts []string, err error) {
	files, err := os.ReadDir(folder)
	for _, file := range files {
		if err == nil && file.Type().IsRegular() && licenseFile.MatchString(file.Name()) && !codeFile.MatchString(file.Name()) {
			var content []byte
			content, err = os.ReadFile(filepath.Join(folder, file.Name()))
			texts = append(texts, string(content))
		}
	}
	return texts, err
}

// librariesInPages returns the npm packages and the fonts that web/libraries.ts found in the pages.
func librariesInPages() ([]library, error) {
	content, err := os.ReadFile(pagesList)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("there is no %s, so nobody knows what is in the web pages: run `make web`", pagesList)
	}
	if err != nil {
		return nil, err
	}
	var pages struct {
		Libraries []library
		Copied    []struct{ Name, Into string }
		Fonts     []string
	}
	if err := json.Unmarshal(content, &pages); err != nil {
		return nil, fmt.Errorf("%s: %w", pagesList, err)
	}
	found, missing := pages.Libraries, []error{}
	for _, copied := range pages.Copied {
		known, isKnown := copiedPackages[copied.Name]
		if !isKnown {
			missing = append(missing, fmt.Errorf("%s has a copy of %s: add its license to copiedPackages in release/notices", copied.Into, copied.Name))
			continue
		}
		found = append(found, known.as(copied.Name, copied.Into))
	}
	fonts := map[string]library{}
	for _, file := range pages.Fonts {
		family, _, _ := strings.Cut(path.Base(file), "-")
		known, isKnown := fontFamilies[family]
		if !isKnown {
			missing = append(missing, fmt.Errorf("the font %s has no entry in fontFamilies in release/notices", file))
			continue
		}
		if known.file != "" {
			fonts[family] = known.as("the font "+known.name, "")
		}
	}
	for _, family := range slices.Sorted(maps.Keys(fonts)) {
		found = append(found, fonts[family])
	}
	if err := errors.Join(missing...); err != nil {
		return nil, err
	}
	return complete(found), nil
}

// complete adds what the tables know about these libraries: the texts that are missing, and the parts by others.
func complete(found []library) []library {
	all, hasParts := []library{}, map[string]bool{}
	for _, one := range found {
		if known, isKnown := missingTexts[scopeOf(one.Name)]; isKnown && (len(one.Texts) == 0 || known.isMore) {
			one.Texts = append(one.Texts, known.text())
		}
		all = append(all, one)
		if hasParts[one.Name] {
			continue // Another version of it is there too.
		}
		hasParts[one.Name] = true
		for _, part := range partsByOthers[one.Name] {
			all = append(all, part.as(part.name, one.Name))
		}
	}
	return all
}

func scopeOf(name string) string {
	if scope, _, isScoped := strings.Cut(name, "/"); isScoped && scope == "@radix-ui" {
		return scope
	}
	return name
}

// signs are words by which a license is known. A license is left out if the text holds one of those in unless, which have the same words.
var signs = []struct {
	license string
	words   []string
	unless  []string
}{
	{"OFL-1.1", []string{"SIL OPEN FONT LICENSE Version 1.1"}, nil},
	{"MPL-2.0", []string{"Mozilla Public License Version 2.0"}, nil},
	{"Unicode-3.0", []string{"UNICODE LICENSE V3"}, nil},
	{"Apache-2.0", []string{"Apache License", "Version 2.0"}, nil},
	{"CC0-1.0", []string{"CC0 1.0 Universal"}, nil},
	{"CC-BY-4.0", []string{"Creative Commons Attribution 4.0 International"}, nil},
	{"blessing", []string{"May you do good and not evil"}, nil},
	{"MIT-Modern-Variant", []string{"without written agreement and without license or royalty fees"}, nil},
	{"BSD-3-Clause", []string{"Redistribution and use in source and binary forms", "endorse or promote products"}, nil},
	{"BSD-2-Clause", []string{"Redistribution and use in source and binary forms", "Redistributions in binary form must"}, []string{"BSD-3-Clause"}},
	{"BSD-1-Clause", []string{"Redistribution and use in source and binary forms", "Redistributions of source code must"}, []string{"BSD-2-Clause", "BSD-3-Clause"}},
	{"SunPro", []string{"Permission to use, copy, modify, and distribute this software is freely granted, provided that this notice is preserved"}, nil},
	{cephes, []string{"Cephes Math Library", "What you see here may be used freely but it comes with no support or guarantee"}, nil},
	{"Zlib", []string{"The origin of this software must not be misrepresented"}, nil},
	{"ISC", []string{"Permission to use, copy, modify, and/or distribute this software", "copyright notice and this permission notice appear in all copies"}, nil},
	{"ISC", []string{"Permission to use, copy, modify, and distribute this software", "copyright notice and this permission notice appear in all copies"}, nil},
	{"0BSD", []string{"Permission to use, copy, modify, and/or distribute this software"}, []string{"ISC"}},
	{"MIT", []string{"Permission is hereby granted, free of charge", "permission notice", "shall be included in all copies"}, nil},
	{"MIT-0", []string{"Permission is hereby granted, free of charge"}, []string{"MIT", "OFL-1.1", "Unicode-3.0"}},
}

// unwanted are words of licenses that ask for more than their notice. They also find such a license next to an accepted one in one file.
var unwanted = regexp.MustCompile(`(?i)\b(GNU (lesser |affero |library )?general public licen[cs]e|[AL]?GPL|Creative Commons (Attribution|BY)|CC[- ]BY|` +
	`Mozilla Public License|MPL[- ]?v?\d|Eclipse Public License|EPL[- ]?v?\d|Common Development and Distribution License|CDDL|European Union Public Licen[cs]e|EUPL|` +
	`Business Source License|BUSL|Server Side Public License|SSPL|Elastic License|Commons Clause|non-?commercial)`)

// iconLicense are the names of the license in acceptedForIcons. Its variants, such as CC BY-SA, stay unwanted.
var iconLicense = regexp.MustCompile(`Creative Commons Attribution 4\.0 International|CC BY 4\.0`)

// extras are words of the texts that come with a license, and are none: the patents of Go, and the NOTICE of its library for YAML.
var extras = []string{"Additional IP Rights Grant (Patents)", "The following files were ported to Go from C files of libyaml"}

// licensesIn returns the licenses that a text holds: one file can have the licenses of two authors.
func licensesIn(text string) (found []string) {
	text = oneLine(text)
	for _, sign := range signs {
		fits := !slices.ContainsFunc(sign.words, func(words string) bool { return !strings.Contains(strings.ToLower(text), strings.ToLower(words)) })
		isAnother := slices.ContainsFunc(sign.unless, func(license string) bool { return slices.Contains(found, license) })
		if fits && !isAnother && !slices.Contains(found, sign.license) {
			found = append(found, sign.license)
		}
	}
	return found
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// withoutOthers leaves out the texts that do not concern knoten: those of a license that it does not choose, and what Vite says about
// its own tools, which are not in the pages.
func withoutOthers(one library) library {
	choice, isChoice := choices[one.License]
	texts := []string{}
	for _, text := range one.Texts {
		text, _, _ = strings.Cut(strings.ReplaceAll(text, "\r\n", "\n"), "\n# Licenses of bundled dependencies")
		licenses := licensesIn(text)
		isOther := isChoice && len(licenses) > 0 && !slices.ContainsFunc(licenses, func(license string) bool {
			return license == choice || !strings.Contains(one.License, license)
		})
		if !isOther {
			texts = append(texts, strings.Trim(text, "\n"))
		}
	}
	if isChoice {
		one.License = choice
	}
	one.Texts = texts
	return one
}

// settle returns the licenses of a library, or an error if its text is missing, says something else than the package, or is unexpected.
func settle(one library) (licenses []string, err error) {
	if strings.TrimSpace(strings.Join(one.Texts, "")) == "" {
		return nil, fmt.Errorf("%s has no license text: find it, and add it to missingTexts in release/notices", one)
	}
	allowed := accepted
	if one.icons {
		allowed = slices.Concat(accepted, acceptedForIcons)
	}
	for _, text := range one.Texts {
		inText := licensesIn(text)
		for _, license := range inText {
			if !slices.Contains(allowed, license) {
				return nil, fmt.Errorf("%s has an unexpected license: %s", one, license)
			}
		}
		checked := oneLine(text)
		if one.icons {
			checked = iconLicense.ReplaceAllString(checked, "")
		}
		if words := unwanted.FindString(checked); words != "" {
			return nil, fmt.Errorf("%s has an unexpected license: its text has the words %q", one, words)
		}
		isExtra := slices.ContainsFunc(extras, func(words string) bool { return strings.Contains(text, words) })
		if len(inText) == 0 && !isExtra {
			return nil, fmt.Errorf("%s has a license text that is not known: %.80q", one, oneLine(text))
		}
		licenses = append(licenses, inText...)
	}
	slices.Sort(licenses)
	licenses = slices.Compact(licenses)
	for _, name := range strings.Split(strings.Trim(one.License, "()"), " AND ") {
		if name != "" && !slices.Contains(licenses, name) {
			return nil, fmt.Errorf("%s says that its license is %s, but its text is %s", one, one.License, strings.Join(licenses, " and "))
		}
	}
	return licenses, nil
}

// compose writes the text, and each license text only once, with the names of all libraries that have it.
func compose(own string, found []library) (text, summary string, err error) {
	users, order, problems := map[string][]string{}, []string{}, []error{}
	count := map[string]int{"MIT": 1}
	var table strings.Builder
	for _, one := range found {
		one = withoutOthers(one)
		licenses, err := settle(one)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		for _, license := range licenses {
			count[license]++
		}
		fmt.Fprintf(&table, "%s: %s\n", one, strings.Join(licenses, " AND "))
		for _, text := range one.Texts {
			if users[text] == nil {
				order = append(order, text)
			}
			if !slices.Contains(users[text], one.String()) {
				users[text] = append(users[text], one.String())
			}
		}
	}
	if err := errors.Join(problems...); err != nil {
		return "", "", err
	}
	licenses := slices.Sorted(maps.Keys(count))
	var all, short strings.Builder
	fmt.Fprintf(&all, "The licenses of knoten and of everything in it\n\nLicense expression: %s\n\nknoten itself:\n\n%s\n\n", strings.Join(licenses, " AND "), strings.TrimSpace(own))
	fmt.Fprintf(&all, "knoten holds these libraries, fonts and data by others, in the program or in its web pages:\n\n%s%s", table.String(), describePieces(found))
	for _, text := range order {
		fmt.Fprintf(&all, "\n%s\n%s\n\n%s\n", strings.Repeat("=", 80), strings.Join(users[text], "\n"), text)
	}
	for _, license := range licenses {
		fmt.Fprintf(&short, "%-20s %d\n", license, count[license])
	}
	return all.String(), short.String(), nil
}

// describePieces names the pieces from web sites that the libraries hold, or returns nothing if they hold none.
func describePieces(found []library) string {
	var lines strings.Builder
	for _, piece := range webPieces {
		holders := slices.DeleteFunc(slices.Clone(piece.in), func(name string) bool {
			return !slices.ContainsFunc(found, func(one library) bool { return one.Name == name && one.Holder == "" })
		})
		if len(holders) > 0 {
			fmt.Fprintf(&lines, "- %s, in %s: %s\n", piece.what, strings.Join(holders, " and "), piece.address)
		}
	}
	if lines.Len() == 0 {
		return ""
	}
	return "\nA few pieces of some lines each come from answers and articles on web sites. The libraries that hold them name these addresses. " +
		"Answers on Stack Overflow and Stack Exchange are under CC BY-SA. For the others, no license is known.\n\n" + lines.String()
}
