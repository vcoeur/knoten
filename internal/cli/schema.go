package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/vcoeur/knoten/internal/notes"
)

type schemaDocument struct {
	Commands    []commandDocument `json:"commands"`
	Flags       []flagDocument    `json:"flags"` // Of every command.
	Errors      []kindOfError     `json:"errors"`
	ErrorFields map[string]string `json:"error_fields"` // What some errors have besides error, message and code.
	Limits      map[string]int    `json:"limits"`
	Environment map[string]string `json:"environment"`
	Access      []string          `json:"access"`
}

type commandDocument struct {
	Name      string         `json:"name"`
	Arguments []string       `json:"arguments"` // In brackets if they can be left out.
	Summary   string         `json:"summary"`
	OwnerOnly bool           `json:"owner_only"`
	Flags     []flagDocument `json:"flags"`
}

type flagDocument struct {
	Name    string `json:"name"`
	Short   string `json:"short"` // Such as -o, or empty.
	Value   string `json:"value"` // Empty for a switch.
	Default string `json:"default"`
	Meaning string `json:"meaning"`
}

type kindOfError struct {
	Kind    string `json:"kind"`
	Code    int    `json:"code"`
	Meaning string `json:"meaning"`
}

func (p *program) schemaCommand(root *cobra.Command) *cobra.Command {
	return p.command("schema", "Describe every command, flag, error and limit, for programs", func(context.Context, caller, []string) (result, error) {
		document := schemaDocument{
			Commands: []commandDocument{}, Flags: describeFlags(root.PersistentFlags()), Errors: []kindOfError{}, ErrorFields: errorFields,
			Limits: map[string]int{
				"body_bytes": notes.MaxBodySize, "body_lines": notes.MaxLines, "body_words": notes.MaxTotalWords, "body_different_words": notes.MaxWords,
				"name_bytes": notes.MaxNameSize, "title_aliases_properties_bytes": notes.MaxDetailsSize,
				"links_tags_aliases_attachments": notes.MaxEntries, "page_results": notes.MaxPageSize, "batch_bytes": maxBatchSize,
			},
			Environment: map[string]string{}, Access: accessNames,
		}
		var text strings.Builder
		for _, command := range realCommands(root) {
			described := commandDocument{strings.TrimPrefix(command.CommandPath(), root.Name()+" "), strings.Fields(command.Use)[1:],
				command.Short, command.Annotations[isOwnerOnly] != "", describeFlags(command.LocalNonPersistentFlags())}
			document.Commands = append(document.Commands, described)
			fmt.Fprintf(&text, "%-36s %s\n", strings.Join(append([]string{described.Name}, described.Arguments...), " "), described.Summary)
		}
		for _, kind := range errorKinds {
			document.Errors = append(document.Errors, kindOfError{kind.name, kind.code, kind.meaning})
		}
		for _, variable := range variables {
			document.Environment[variable.name] = variable.meaning
		}
		return result{data: document, text: text.String() + "\n--json also shows the flags, the errors and the limits.\n"}, nil
	})
}

// realCommands returns the commands that do something, not those that hold others, are left out, or belong to the library.
func realCommands(parent *cobra.Command) (found []*cobra.Command) {
	for _, command := range parent.Commands() {
		if command.Annotations == nil {
			continue
		}
		if command.Annotations[isGroup] == "" {
			found = append(found, command)
		}
		found = append(found, realCommands(command)...)
	}
	return found
}

func describeFlags(flags *pflag.FlagSet) []flagDocument {
	described := []flagDocument{}
	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Name == "help" {
			return
		}
		value, meaning := pflag.UnquoteUsage(flag)
		short := ""
		if flag.Shorthand != "" {
			short = "-" + flag.Shorthand
		}
		described = append(described, flagDocument{"--" + flag.Name, short, value, flag.DefValue, meaning})
	})
	return described
}
