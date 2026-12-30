// Package browser shows a web address in a browser of this computer: in a window of its own if a browser of the Chromium family
// is installed, and with the usual opener of the system otherwise. It starts programs from fixed places, never through a shell.
package browser

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrNoBrowser means that this computer has no way to show a web address.
var ErrNoBrowser = errors.New("no browser was found")

// ErrNoDisplay means that the program runs without a screen, for example over SSH.
var ErrNoDisplay = errors.New("there is no display here")

// Show opens an address in a browser, and tells whether it has a window of its own there. The address can hold a secret: it is
// passed on as one argument, and no error repeats it.
func Show(address string) (hasOwnWindow bool, err error) {
	if parsed, err := url.Parse(address); err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
		return false, errors.New("only an address that starts with http:// or https:// can be shown")
	}
	found, err := thisComputer().find(address)
	if err != nil {
		return false, err
	}
	return found.hasOwnWindow, found.start()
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

// command is a program to start.
type command struct {
	program      string
	arguments    []string
	hasOwnWindow bool
}

func (c computer) find(address string) (command, error) {
	if c.system != "windows" && c.system != "darwin" && c.variable("DISPLAY") == "" && c.variable("WAYLAND_DISPLAY") == "" {
		return command{}, ErrNoDisplay // The opener would start a browser for terminals.
	}
	if program, isFound := c.findWithAppMode(); isFound {
		return command{program, []string{"--app=" + address}, true}, nil
	}
	switch c.system {
	case "windows":
		root := c.variable("SystemRoot")
		if root == "" {
			return command{}, fmt.Errorf("%w: SystemRoot is not set", ErrNoBrowser)
		}
		// What the shell of Windows does with a link, without the rules of cmd.exe for special characters.
		return command{filepath.Join(root, "System32", "rundll32.exe"), []string{"url.dll,FileProtocolHandler", address}, false}, nil
	case "darwin":
		return command{"/usr/bin/open", []string{address}, false}, nil
	}
	opener, err := c.findInPath("xdg-open")
	if err != nil {
		return command{}, fmt.Errorf("%w: neither a browser of the Chromium family nor xdg-open is installed", ErrNoBrowser)
	}
	return command{opener, []string{address}, false}, nil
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
func (c command) start() error {
	process := exec.Command(c.program, c.arguments...)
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
			return fmt.Errorf("%w: %s failed: %w", ErrNoBrowser, filepath.Base(c.program), err)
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
