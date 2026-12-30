// Package browser shows a web address in a browser of this computer: in a window of its own if a browser of the Chromium family
// is installed, and with the usual opener of the system otherwise. It starts programs from fixed places on macOS and Windows and
// from the search path on Linux, never through a shell.
package browser

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// ErrNoBrowser means that this computer has no way to show a web address.
var ErrNoBrowser = errors.New("no browser was found")

// ErrNoDisplay means that the program runs without a screen, for example over SSH.
var ErrNoDisplay = errors.New("there is no display here")

// Program is a program of this computer that can show a web address: a browser, or the opener of the system.
type Program struct {
	path         string
	arguments    []string // Those before the address.
	HasOwnWindow bool     // False if the usual browser shows the address, in a tab.
}

// Find looks for the program and starts nothing, so that a caller learns that nothing can be shown before it prepares an
// address to show.
func Find() (Program, error) {
	return thisComputer().find()
}

// Show opens an address in the program. The address can hold a secret: it is passed on as one argument, and no error repeats it.
func (p Program) Show(address string) error {
	if parsed, err := url.Parse(address); err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
		return errors.New("only an address that starts with http:// or https:// can be shown")
	}
	return p.start(address)
}

// computer is what finding a browser needs to know. Tests describe other systems with it.
type computer struct {
	system     string // As runtime.GOOS.
	variable   func(name string) string
	findInPath func(name string) (string, error)
	isFile     func(path string) bool
}

func thisComputer() computer {
	return computer{system: runtime.GOOS, variable: os.Getenv, findInPath: exec.LookPath, isFile: func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular()
	}}
}

// The browsers that can show a page in a window without tabs and without an address bar, with --app. The first one found is used.
var (
	namesOnLinux = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable", "brave-browser"}
	appsOnMac    = []string{"Google Chrome", "Chromium", "Microsoft Edge", "Brave Browser"}
	// Below the folders for programs, which these variables name.
	filesOnWindows = []string{"Google/Chrome/Application/chrome.exe", "Microsoft/Edge/Application/msedge.exe",
		"BraveSoftware/Brave-Browser/Application/brave.exe", "Chromium/Application/chrome.exe"}
	programFoldersOnWindows = []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"}
)

func (c computer) find() (Program, error) {
	if c.system != "windows" && c.system != "darwin" && c.variable("DISPLAY") == "" && c.variable("WAYLAND_DISPLAY") == "" {
		return Program{}, ErrNoDisplay // The opener would start a browser for terminals.
	}
	if program, isFound := c.findWithAppMode(); isFound {
		return Program{path: program, HasOwnWindow: true}, nil
	}
	switch c.system {
	case "windows":
		root := c.variable("SystemRoot")
		if root == "" {
			return Program{}, fmt.Errorf("%w: SystemRoot is not set", ErrNoBrowser)
		}
		// What the shell of Windows does with a link, without the rules of cmd.exe for special characters.
		return Program{path: filepath.Join(root, "System32", "rundll32.exe"), arguments: []string{"url.dll,FileProtocolHandler"}}, nil
	case "darwin":
		return Program{path: "/usr/bin/open"}, nil
	}
	opener, err := c.findInPath("xdg-open")
	if err != nil {
		return Program{}, fmt.Errorf("%w: neither a browser of the Chromium family nor xdg-open is installed", ErrNoBrowser)
	}
	return Program{path: opener}, nil
}

// argumentsFor puts the address in one argument: a browser with a window of its own takes it in --app.
func (p Program) argumentsFor(address string) []string {
	if p.HasOwnWindow {
		return []string{"--app=" + address}
	}
	return append(slices.Clone(p.arguments), address)
}

func (c computer) findWithAppMode() (string, bool) {
	switch c.system {
	case "windows":
		for _, file := range filesOnWindows {
			for _, variable := range programFoldersOnWindows {
				program := filepath.Join(c.variable(variable), filepath.FromSlash(file))
				if c.variable(variable) != "" && c.isFile(program) {
					return program, true
				}
			}
		}
	case "darwin":
		folders := []string{"/Applications"}
		if home := c.variable("HOME"); home != "" {
			folders = append(folders, filepath.Join(home, "Applications"))
		}
		for _, app := range appsOnMac {
			for _, folder := range folders {
				if program := filepath.Join(folder, app+".app", "Contents", "MacOS", app); c.isFile(program) {
					return program, true
				}
			}
		}
	default:
		for _, name := range namesOnLinux {
			if program, err := c.findInPath(name); err == nil {
				return program, true
			}
		}
	}
	return "", false
}

// earlyEnd is how long a program gets to fail before it counts as started. Tests make it shorter.
var earlyEnd = 2 * time.Second

// start does not wait for the browser to close. An opener ends at once, and a browser that was not running stays.
func (p Program) start(address string) error {
	process := exec.Command(p.path, p.argumentsFor(address)...)
	process.Env = withoutKnoten(os.Environ())
	process.SysProcAttr = apartFromTerminal()
	if err := process.Start(); err != nil {
		return fmt.Errorf("%w: %w", ErrNoBrowser, err)
	}
	ended := make(chan error, 1)
	go func() { ended <- process.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			return fmt.Errorf("%w: %s failed: %w", ErrNoBrowser, filepath.Base(p.path), err)
		}
	case <-time.After(earlyEnd):
	}
	return nil
}

// withoutKnoten leaves out the variables of knoten, one of which can hold the encryption key: the browser would pass them on to
// every program that it starts.
func withoutKnoten(environment []string) []string {
	kept := make([]string, 0, len(environment))
	for _, variable := range environment {
		if !strings.HasPrefix(strings.ToUpper(variable), "KNOTEN_") {
			kept = append(kept, variable)
		}
	}
	return kept
}
