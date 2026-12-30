package browser

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	actAsBrowser = "BROWSER_TEST_RECORD" // The file in which the test program writes what a browser would get.
	exitCode     = "BROWSER_TEST_EXIT"
	stayOpen     = "BROWSER_TEST_STAY"
)

// The test program starts itself again in the place of a browser, so no test opens a window.
func TestMain(m *testing.M) {
	if record := os.Getenv(actAsBrowser); record != "" {
		lines := append(slices.Clone(os.Args[1:]), "environment:")
		for _, variable := range os.Environ() {
			if strings.HasPrefix(variable, "KNOTEN_") {
				lines = append(lines, variable)
			}
		}
		if err := os.WriteFile(record, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
			os.Exit(1)
		}
		if os.Getenv(stayOpen) != "" {
			time.Sleep(3 * time.Second)
		}
		code, _ := strconv.Atoi(os.Getenv(exitCode))
		os.Exit(code)
	}
	os.Exit(m.Run())
}

const address = "http://127.0.0.1:7979/login?code=SECRETCODE"

// describe returns a computer with these variables, programs in the search path, and files.
func describe(system string, variables map[string]string, existing ...string) computer {
	return computer{system: system, variable: func(name string) string { return variables[name] },
		findInPath: func(name string) (string, error) {
			if slices.Contains(existing, name) {
				return filepath.Join("/usr/bin", name), nil
			}
			return "", errors.New("not found")
		},
		isFile: func(path string) bool { return slices.Contains(existing, path) }}
}

func TestFind(t *testing.T) {
	screen := map[string]string{"WAYLAND_DISPLAY": "wayland-0"}
	windows := map[string]string{"SystemRoot": `C:\Windows`, "ProgramFiles": `C:\Program Files`, "ProgramFiles(x86)": `C:\Program Files (x86)`, "LocalAppData": `C:\Users\someone\AppData\Local`}
	edge := filepath.Join(`C:\Program Files (x86)`, "Microsoft", "Edge", "Application", "msedge.exe")
	chromeOfUser := filepath.Join(`C:\Users\someone\AppData\Local`, "Google", "Chrome", "Application", "chrome.exe")
	chromeOnMac := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	braveOfUser := "/Users/someone/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"
	inOwnWindow, inATab := []string{"--app=" + address}, []string{address}
	for name, test := range map[string]struct {
		computer     computer
		path         string
		arguments    []string // With the address.
		hasOwnWindow bool
	}{
		"Linux with Chromium":            {describe("linux", screen, "xdg-open", "chromium"), "/usr/bin/chromium", inOwnWindow, true},
		"Linux with Chrome and Chromium": {describe("linux", map[string]string{"DISPLAY": ":0"}, "chromium", "google-chrome"), "/usr/bin/google-chrome", inOwnWindow, true},
		"Linux with another browser":     {describe("linux", screen, "xdg-open", "firefox"), "/usr/bin/xdg-open", inATab, false},
		"macOS with Chrome":              {describe("darwin", nil, chromeOnMac), chromeOnMac, inOwnWindow, true},
		"macOS with Brave of one user":   {describe("darwin", map[string]string{"HOME": "/Users/someone"}, braveOfUser), braveOfUser, inOwnWindow, true},
		"macOS with another browser":     {describe("darwin", nil), "/usr/bin/open", inATab, false},
		"Windows with Edge":              {describe("windows", windows, edge), edge, inOwnWindow, true},
		"Windows with Chrome and Edge":   {describe("windows", windows, edge, chromeOfUser), chromeOfUser, inOwnWindow, true},
		"Windows with another browser": {describe("windows", windows),
			filepath.Join(`C:\Windows`, "System32", "rundll32.exe"), []string{"url.dll,FileProtocolHandler", address}, false},
	} {
		got, err := test.computer.find()
		if err != nil || got.path != test.path || !slices.Equal(got.argumentsFor(address), test.arguments) || got.HasOwnWindow != test.hasOwnWindow {
			t.Errorf("%s: got %+v with %q, %v, want %s with %q", name, got, got.argumentsFor(address), err, test.path, test.arguments)
		}
	}
	for name, test := range map[string]struct {
		computer computer
		want     error
	}{
		"Linux over SSH":            {describe("linux", nil, "xdg-open", "chromium"), ErrNoDisplay},
		"Linux without an opener":   {describe("linux", screen, "firefox"), ErrNoBrowser},
		"Windows without its place": {describe("windows", nil), ErrNoBrowser},
	} {
		if got, err := test.computer.find(); !errors.Is(err, test.want) {
			t.Errorf("%s: got %+v, %v, want %v", name, got, err, test.want)
		}
	}
}

// What is not a web address never reaches a program: it could be read as an option or as a file.
func TestShowRefusesOtherAddresses(t *testing.T) {
	record := filepath.Join(t.TempDir(), "shown")
	t.Setenv(actAsBrowser, record)
	for _, refused := range []string{"", "--version", "file:///etc/passwd", "/etc/passwd", "127.0.0.1:7979", "javascript:alert(1)", "http://", "http://%zz/SECRETCODE"} {
		if err := (Program{path: os.Args[0]}).Show(refused); err == nil || strings.Contains(err.Error(), "SECRETCODE") {
			t.Errorf("%q: got %v", refused, err)
		}
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a program was started: %v", err)
	}
}

func TestStart(t *testing.T) {
	earlyEnd = 300 * time.Millisecond
	record := filepath.Join(t.TempDir(), "shown")
	t.Setenv(actAsBrowser, record)
	t.Setenv("KNOTEN_KEY", "the key of the notes")
	t.Setenv("KNOTEN_DATABASE", "/somewhere/notes.db")
	shown := Program{path: os.Args[0], HasOwnWindow: true}
	if err := shown.Show(address); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(record); err != nil || string(got) != "--app="+address+"\nenvironment:" {
		t.Errorf("the browser got %q, %v", got, err)
	}

	t.Setenv(exitCode, "3")
	err := shown.Show(address)
	if !errors.Is(err, ErrNoBrowser) || !strings.Contains(err.Error(), "exit status 3") || strings.Contains(err.Error(), "SECRETCODE") {
		t.Errorf("a browser that fails: got %v", err)
	}
	err = Program{path: filepath.Join(t.TempDir(), "missing")}.Show(address)
	if !errors.Is(err, ErrNoBrowser) || strings.Contains(err.Error(), "SECRETCODE") {
		t.Errorf("a browser that is not there: got %v", err)
	}

	t.Setenv(stayOpen, "1")
	started := time.Now()
	if err := shown.Show(address); err != nil || time.Since(started) > 30*time.Second {
		t.Errorf("a browser that stays open: got %v after %v", err, time.Since(started))
	}
}
