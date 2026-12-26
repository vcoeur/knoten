package cli

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/vcoeur/knoten/internal/exchange"
)

//go:embed skill/SKILL.md
var skillText string

// skillPlace is a folder where agents look for skills.
type skillPlace struct {
	name, meaning string
	inHome        bool // Otherwise in the current folder.
	folder        string
}

var skillPlaces = []skillPlace{
	{"user", "for every agent of this user, in ~/.config/agents/skills (the usual place)", true, ".config/agents/skills"},
	{"project", "for this folder, in .agents/skills", false, ".agents/skills"},
	{"claude", "for Claude Code, in ~/.claude/skills", true, ".claude/skills"},
}

func (s skillPlace) file() (string, error) {
	find := os.Getwd
	if s.inHome {
		find = os.UserHomeDir
	}
	parent, err := find()
	return filepath.Join(parent, filepath.FromSlash(s.folder), "knoten", "SKILL.md"), err
}

func (p *program) skillCommand() *cobra.Command {
	return p.groupCommand("skill", "Teach agents to use knoten", p.skillInstallCommand(), p.skillStatusCommand())
}

func (p *program) skillInstallCommand() *cobra.Command {
	isChosen := make([]bool, len(skillPlaces))
	var folder optional
	var isForced bool
	command := p.command("install", "Copy the skill for agents to a folder of skills", func(context.Context, caller, []string) (result, error) {
		chosen := skillPlaces[0]
		choices := 0
		for position, isThis := range isChosen {
			if isThis {
				chosen = skillPlaces[position]
				choices++
			}
		}
		if choices > 1 || choices == 1 && folder.isSet {
			return result{}, usageError("choose one place only")
		}
		if folder.isSet && folder.value == "" {
			return result{}, usageError("--dest is empty")
		}
		path, err := chosen.file()
		if folder.isSet {
			path, err = filepath.Abs(filepath.Join(folder.value, "SKILL.md"))
		}
		if err != nil {
			return result{}, err
		}
		return installSkill(path, isForced)
	})
	for position, place := range skillPlaces {
		command.Flags().BoolVar(&isChosen[position], place.name, false, place.meaning)
	}
	command.Flags().Var(&folder, "dest", "put SKILL.md in the folder `PATH`")
	command.Flags().BoolVar(&isForced, "force", false, "replace a skill that is already there")
	return command
}

func installSkill(path string, isForced bool) (result, error) {
	_, err := os.Lstat(path)
	isReplaced := err == nil
	if isReplaced && !isForced {
		return result{}, failed(kindExists, "%s already exists. --force replaces it", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return result{}, err
	}
	target := path
	if linked, err := filepath.EvalSymlinks(path); err == nil { // The link stays, and its file changes.
		target = linked
	}
	err = writeWhole(target, isForced, 0o644, func(file io.Writer) error {
		_, err := io.WriteString(file, skillText)
		return err
	})
	if err != nil {
		return result{}, err
	}
	document := struct {
		Path     string `json:"path"`
		Replaced bool   `json:"replaced"`
	}{path, isReplaced}
	return result{data: document, text: fmt.Sprintf("Installed %s\n", path)}, nil
}

type skillDocument struct {
	Place     string `json:"place"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
	Current   bool   `json:"current"` // It is the skill of this program.
}

func (p *program) skillStatusCommand() *cobra.Command {
	return p.command("status", "Show where the skill is installed, and whether it is the one of this version",
		func(context.Context, caller, []string) (result, error) {
			var found []skillDocument
			var text strings.Builder
			for _, place := range skillPlaces {
				path, err := place.file()
				if err != nil {
					return result{}, err
				}
				content, err := os.ReadFile(path)
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					return result{}, err
				}
				document := skillDocument{place.name, path, err == nil, err == nil && string(content) == skillText}
				state := "not installed"
				if document.Current {
					state = "current"
				} else if document.Installed {
					state = "another version"
				}
				fmt.Fprintf(&text, "%-8s %-16s %s\n", place.name, state, path)
				found = append(found, document)
			}
			return result{data: exchange.List[skillDocument]{Data: found, Total: len(found)}, text: text.String()}, nil
		})
}
