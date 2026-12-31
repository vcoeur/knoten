package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vcoeur/knoten/internal/notes"
	"github.com/vcoeur/knoten/internal/store"
)

const (
	databaseVariable = "KNOTEN_DATABASE"
	keyFileVariable  = "KNOTEN_KEY_FILE"
	agentVariable    = "KNOTEN_AGENT"
	accessVariable   = "KNOTEN_AGENT_ACCESS"
)

// variables are the environment variables that knoten reads, for the help and the schema.
var variables = []struct{ name, meaning string }{
	{databaseVariable, "where the database is, unless --database says it"},
	{store.KeyVariable, "the encryption key itself. It comes before any key file"},
	{keyFileVariable, "where the file with the encryption key is, unless --key-file says it"},
	{agentVariable, "act as the agent with this name. No flag can undo it"},
	{accessVariable, "the most that the agent may do: read, append or write"},
}

func describeVariables() string {
	var text strings.Builder
	text.WriteString("Environment variables:\n")
	for _, variable := range variables {
		fmt.Fprintf(&text, "  %-20s %s\n", variable.name, variable.meaning)
	}
	return strings.TrimSuffix(text.String(), "\n")
}

// caller is who runs the command.
type caller struct {
	viewer notes.Viewer
	agent  string // Empty for the owner.
	access string
}

var accessNames = []string{notes.ReadAccess.String(), notes.AppendAccess.String(), notes.WriteAccess.String()}

func parseAccess(source, name string) (notes.Access, error) {
	access, isKnown := notes.AccessNamed(name)
	if !isKnown {
		return 0, usageError("%s must be read, append or write, not %q", source, name)
	}
	return access, nil
}

// identifyCaller never lets a flag give more than the environment does. A variable that is set to nothing is an error:
// a script that failed to fill it in must not become the owner.
func (p *program) identifyCaller() (caller, error) {
	agent, isAgentFixed := os.LookupEnv(agentVariable)
	limit, isLimited := os.LookupEnv(accessVariable)
	if isAgentFixed && agent == "" {
		return caller{}, usageError("%s is set, but empty. Give it a name or unset it", agentVariable)
	}
	access := notes.WriteAccess
	var err error
	if isLimited {
		if access, err = parseAccess(accessVariable, limit); err != nil {
			return caller{}, err
		}
	}
	if p.agent.isSet {
		if isAgentFixed && p.agent.value != agent {
			return caller{}, usageError("%s already says that the agent is %q", agentVariable, agent)
		}
		agent = p.agent.value
	}
	if p.access.isSet {
		wanted, err := parseAccess("--access", p.access.value)
		if err != nil {
			return caller{}, err
		}
		if wanted > access {
			return caller{}, failed("forbidden", "--access %s is more than %s allows, which is %s", p.access.value, accessVariable, limit)
		}
		access = wanted
	}
	if agent == "" && !p.agent.isSet {
		if isLimited || p.access.isSet {
			return caller{}, usageError("an access is only for an agent: name it with --agent or %s", agentVariable)
		}
		return caller{viewer: notes.Owner(), access: "owner"}, nil
	}
	if !notes.IsAgentName(agent) {
		return caller{}, usageError("%q cannot be the name of an agent", agent)
	}
	return caller{notes.Agent(agent, access), agent, access.String()}, nil
}

// vault is an open database, used by one caller.
type vault struct {
	caller
	program *program
	store   *store.Store
	notes   *notes.Notebook
	path    string
	// hintsLeft limits the lookups that only make an error more helpful: each one reads every title.
	hintsLeft int
}

func (p *program) open(ctx context.Context, caller caller) (*vault, error) {
	path, err := p.databasePath()
	if err != nil {
		return nil, err
	}
	key, err := p.keyOf(path)
	if err != nil {
		return nil, err
	}
	database, err := store.Open(ctx, path, key)
	if errors.Is(err, store.ErrMissing) {
		err = fmt.Errorf("%w. `knoten init` creates one", err)
		if !p.database.isSet && hasPythonVersion() {
			err = fmt.Errorf("%w. The Python version of knoten was used here: `knoten import` then copies its notes into the new database, "+
				"see https://github.com/vcoeur/knoten/blob/main/next/markdown.md", err)
		}
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	notebook, err := notes.New(ctx, database)
	if err != nil {
		return nil, errors.Join(err, database.Close())
	}
	const mostHints = 5
	return &vault{caller, p, database, notebook, path, mostHints}, nil
}

// hasPythonVersion tells whether the index or the settings of the Python version are where it keeps them.
func hasPythonVersion() bool {
	return slices.ContainsFunc([]string{usualIndexPlace(), pythonSettingsPlace()}, func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular()
	})
}

// pythonSettingsPlace is where the Python version keeps its settings, or "" if that is unknown.
func pythonSettingsPlace() string {
	const name = ".env"
	if folder := os.Getenv("KNOTEN_CONFIG_DIR"); folder != "" {
		return filepath.Join(folder, name)
	}
	folder, err := os.UserConfigDir()
	if runtime.GOOS == "windows" {
		folder, err = os.UserCacheDir() // It uses the local folder for everything, and Go the one that moves with the user.
	}
	if err != nil {
		return ""
	}
	return filepath.Join(folder, "knoten", name)
}

func (p *program) databasePath() (string, error) {
	return choosePath("--database", p.database, databaseVariable, dataFolder, "knoten.db")
}

func (p *program) keyFilePath() (string, error) {
	for _, given := range []string{p.keyFile.value, os.Getenv(keyFileVariable)} {
		if looksLikeKey(strings.TrimSpace(given)) {
			return "", usageError("the place of the key file is wanted, not the key itself. Other programs may have seen this key")
		}
	}
	return choosePath("--key-file", p.keyFile, keyFileVariable, os.UserConfigDir, filepath.Join("knoten", "knoten.key"))
}

func choosePath(name string, flag optional, variable string, folder func() (string, error), file string) (string, error) {
	if flag.isSet {
		if flag.value == "" {
			return "", usageError("%s is empty", name)
		}
		return filepath.Abs(flag.value)
	}
	if path := os.Getenv(variable); path != "" {
		return filepath.Abs(path)
	}
	parent, err := folder()
	if err != nil {
		return "", fmt.Errorf("%w. Use %s or %s", err, name, variable)
	}
	return filepath.Join(parent, file), nil
}

// dataFolder is where programs keep the data of the user. The standard library only knows the one for settings.
func dataFolder() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if folder := os.Getenv("LOCALAPPDATA"); folder != "" {
			return filepath.Join(folder, "knoten"), nil
		}
		return "", errors.New("LOCALAPPDATA is not set")
	case "darwin":
		folder, err := os.UserConfigDir()
		return filepath.Join(folder, "knoten"), err
	}
	if folder := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(folder) {
		return filepath.Join(folder, "knoten"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "knoten"), err
}

// keyOf returns the key for a database, or none if it needs none. A file that cannot be read is left to store.Open,
// which explains the problem.
func (p *program) keyOf(path string) (store.Key, error) {
	if isEncrypted, err := store.IsEncrypted(path); err != nil || !isEncrypted {
		return store.Key{}, nil
	}
	key, err := store.KeyFromEnvironment()
	if err != nil || !key.IsZero() {
		return key, err
	}
	keyFile, err := p.keyFilePath()
	if err != nil {
		return store.Key{}, err
	}
	key, err = store.ReadKeyFile(keyFile)
	if errors.Is(err, fs.ErrNotExist) {
		return store.Key{}, failed(kindKey, "%s is encrypted, and there is no key at %s. Use --key-file, %s or %s",
			path, keyFile, keyFileVariable, store.KeyVariable)
	}
	if err != nil && kindOf(err).name != kindKey {
		return store.Key{}, &failure{kind: kindKey, cause: err}
	}
	return key, err
}
