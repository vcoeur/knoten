package cli

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestAccessOfAgents(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body", "[[Secret]]")
	h.create("Secret", "--hidden", "--body", "wood [[Tree]]")
	h.create("Buried", "--hidden")
	h.succeed("delete", "Buried")
	readers, writers, owners := []string{"read", "append", "write"}, []string{"write"}, []string{}
	appenders := []string{"append", "write"}
	for _, test := range []struct {
		allowed   []string
		arguments []string
	}{
		{readers, []string{"read", "Tree"}}, {readers, []string{"list"}}, {readers, []string{"search", "Tree"}}, {readers, []string{"history", "Tree"}},
		{readers, []string{"trash"}}, {readers, []string{"status"}}, {readers, []string{"duplicates"}}, {readers, []string{"schema"}}, {readers, []string{"schema", "commands"}}, {readers, []string{"problems"}},
		{readers, []string{"list", "--type", "x", "--property", "a=b"}}, {readers, []string{"version"}}, {readers, []string{"export", "files"}},
		{appenders, []string{"append", "Tree", "--body", "x"}}, {appenders, []string{"create", "NEW"}}, {appenders, []string{"upload", h.write("a.txt", "x")}},
		{appenders, []string{"inbox", "add", "thought"}},
		{writers, []string{"edit", "Tree", "--from", "REVISION", "--body", "y"}}, {writers, []string{"rename", "Tree", "Tree"}}, {writers, []string{"delete", "Tree"}},
		{writers, []string{"restore", "Tree"}}, {writers, []string{"revert", "Tree", "REVISION"}},
		{owners, []string{"create", "Mine", "--hidden"}}, {owners, []string{"hide", "Tree"}}, {owners, []string{"unhide", "Tree"}}, {owners, []string{"purge", "Tree", "--yes"}},
		{owners, []string{"attachments", "clean", "--yes"}}, {owners, []string{"backup", "copy.db"}}, {owners, []string{"backup", "restore", "copy.db", "--yes"}},
		{owners, []string{"check"}}, {owners, []string{"repair"}}, {owners, []string{"compact"}}, {owners, []string{"init", "--database", "new.db"}},
		{owners, []string{"convert"}}, {owners, []string{"convert", "--dry-run"}}, {owners, []string{"import", "files"}}, {owners, []string{"export", "files", "--include-hidden"}},
		{owners, []string{"connect", "x", "--yes"}}, {owners, []string{"sync"}}, {owners, []string{"sync", "status"}}, {owners, []string{"disconnect"}},
		{owners, []string{"device", "add"}}, {owners, []string{"device", "list"}}, {owners, []string{"device", "remove", "laptop"}},
	} {
		for _, access := range accessNames {
			arguments := slices.Clone(test.arguments)
			for position, argument := range arguments {
				switch argument {
				case "REVISION":
					arguments[position] = h.revision("Tree")
				case "NEW":
					arguments[position] = "By " + access
				}
			}
			got := h.with(agentVariable+"=helper", accessVariable+"="+access).run(append(arguments, "--json")...)
			if slices.Contains(test.allowed, access) {
				if got.code != 0 {
					t.Errorf("%s with %s access: %s", got.command, access, got.output)
				}
			} else if got.requireKind("forbidden"); got.code != exitUserError {
				t.Errorf("%s with %s access: exit code %d", got.command, access, got.code)
			}
		}
	}
	h.json("history", "Tree").require("data.0.author", "agent:helper")
	h.succeed("check")
}

// The core proves that hidden notes stay hidden. This only checks that every command passes on who is asking.
func TestCommandsHideNotesFromAgents(t *testing.T) {
	h := newVault(t)
	h.create("Tree", "--body", "[[Secret one]]")
	secret := h.create("Secret one", "--hidden", "--kind", "entity", "--set-property", "type=person", "--body", "wood #concealed [[Tree]] [[Nowhere]]")
	buried := h.create("Secret two", "--hidden")
	h.succeed("delete", buried)
	h.create("Twin", "--hidden")
	h.createMisfit("Secret oak", "--hidden", "--set-property", "authors=[[Secret one]]", "--body", "concealed wood")
	agent := h.with(agentVariable + "=helper")
	agent.create("Twin")
	for _, arguments := range [][]string{{"read", "Secret one"}, {"read", secret}, {"read", buried}, {"history", secret}, {"links", secret}, {"backlinks", secret},
		{"graph", secret}, {"append", secret, "--body", "x"}, {"delete", secret}, {"rename", secret, "x"}, {"restore", buried}, {"restore", "Secret two"},
		{"edit", secret, "--from", "R", "--body", "x"}} {
		agent.requireFailure("not_found", arguments...)
	}
	for _, arguments := range [][]string{{"list"}, {"search", "wood"}, {"backlinks", "Tree"}, {"graph", "Tree"}, {"unresolved"}, {"tags"}, {"kinds"}, {"duplicates"}, {"trash"}, {"status"}, {"problems"},
		{"list", "--type", "person"}, {"list", "--property", "url=oak"}, {"search", "wood", "--property", "authors=Secret one"}} {
		got := agent.run(append(arguments, "--json")...)
		for _, trace := range []string{secret, buried, "concealed", "Nowhere", "Secret two", `"entity"`} {
			if strings.Contains(got.output, trace) {
				t.Errorf("%s shows %q: %s", got.command, trace, got.output)
			}
		}
		if owned := h.run(append(arguments, "--json")...); owned.output == got.output {
			t.Errorf("%s: the owner gets the same, so this test proves nothing", got.command)
		}
	}
	for user, count := range map[*home]string{h: "1", agent: "0"} {
		schema := user.json("schema")
		for _, path := range []string{"kinds.0.notes", "kinds.0.types.4.notes", "kinds.3.notes", "kinds.3.types.1.notes"} { // Sources, web, entities and persons.
			schema.require(path, count)
		}
	}
}

func TestWhoIsAsking(t *testing.T) {
	h := newVault(t)
	agent := h.with(agentVariable + "=helper")
	agent.json("status").require("access", "write")
	agent.json("status", "--agent", "helper", "--access", "read").require("access", "read")
	h.json("status", "--agent", "flagged", "--access", "append").require("agent", "flagged")
	h.with(accessVariable+"=read").json("status", "--agent", "flagged").require("access", "read")
	limited := h.with(agentVariable+"=helper", accessVariable+"=append")
	limited.json("status").require("access", "append")
	limited.json("status", "--access", "read").require("access", "read")
	limited.requireFailure("forbidden", "status", "--access", "write")
	for _, test := range []*home{h.with(agentVariable + "="), h.with(accessVariable + "=read"), h.with(agentVariable+"=a", accessVariable+"="),
		h.with(agentVariable+"=a", accessVariable+"=owner"), h.with(agentVariable + "=two\nlines")} {
		test.requireFailure("usage", "status")
		test.requireFailure("usage", "version")
	}
	for _, name := range []string{"", "other", "owner"} {
		agent.requireFailure("usage", "status", "--agent", name)
	}
}

func TestSkill(t *testing.T) {
	h := newHome(t)
	path := h.json("skill", "install").text("path")
	if want := h.path("home/.config/agents/skills/knoten/SKILL.md"); path != want {
		t.Errorf("installed at %s, want %s", path, want)
	}
	h.json("skill", "install", "--claude").require("path", h.path("home/.claude/skills/knoten/SKILL.md"))
	h.json("skill", "install", "--dest", h.path("skills")).require("path", h.path("skills/SKILL.md"))
	h.requireFailure("exists", "skill", "install")
	h.write("home/.config/agents/skills/knoten/SKILL.md", "changed by the user")
	found := h.json("skill", "status")
	found.require("data.0.current", "false")
	found.require("data.0.installed", "true")
	h.json("skill", "install", "--force").require("replaced", "true")
	h.requireFailure("usage", "skill", "install", "--dest", "")
	h.json("skill", "status").require("data.0.current", "true")
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A linked skill stays linked.
	shared, linked := h.write("shared.md", "old"), h.path("linked/SKILL.md")
	if err := errors.Join(os.Mkdir(h.path("linked"), 0o700), os.Symlink(shared, linked)); err != nil {
		t.Fatal(err)
	}
	h.json("skill", "install", "--dest", h.path("linked"), "--force")
	if info, err := os.Lstat(linked); err != nil || info.Mode()&os.ModeSymlink == 0 || h.readFile(shared) != skillText {
		t.Errorf("the link was replaced: %v, %v", info, err)
	}
}

// The texts for people and agents must not name a command, a flag or an error that does not exist.
func TestSkillAndGuideMatchTheCommands(t *testing.T) {
	h := newHome(t)
	schema := h.json("schema", "commands")
	flags := map[string]bool{"--help": true, "--version": true, "--wait": true} // The first two are of no command, the third is of an editor.
	names := map[string]bool{"help": true}
	collectFlags := func(list any) {
		for _, flag := range list.([]any) {
			flags[flag.(map[string]any)["name"].(string)] = true
		}
	}
	collectFlags(schema.get("flags"))
	guide := h.readFile("../../docs/commands.md")
	for _, item := range schema.get("commands").([]any) {
		command := item.(map[string]any)
		name := command["name"].(string)
		names[name] = true
		collectFlags(command["flags"])
		if !strings.Contains(guide, "`knoten "+name) {
			t.Errorf("docs/commands.md does not describe %s", name)
		}
	}
	for _, item := range schema.get("errors").([]any) {
		if kind := item.(map[string]any)["kind"].(string); !strings.Contains(guide, "`"+kind+"`") {
			t.Errorf("docs/commands.md does not describe the error %s", kind)
		}
	}
	for name := range schema.get("error_fields").(map[string]any) {
		if name != "id" && !strings.Contains(guide, "`"+name+"`") {
			t.Errorf("docs/commands.md does not describe the field %s of errors", name)
		}
	}
	shorts := []any{}
	for _, item := range schema.get("commands").([]any) {
		if command := item.(map[string]any); command["name"] == "download" {
			for _, flag := range command["flags"].([]any) {
				shorts = append(shorts, flag.(map[string]any)["short"])
			}
		}
	}
	if !slices.Contains(shorts, any("-o")) {
		t.Errorf("the schema gives download the short flags %v", shorts)
	}
	for source, text := range map[string]string{"the skill": skillText, "docs/commands.md": guide} {
		for _, flag := range regexp.MustCompile(`--[a-z][a-z-]*`).FindAllString(text, -1) {
			if !flags[flag] {
				t.Errorf("%s names the flag %s, which does not exist", source, flag)
			}
		}
		for _, match := range regexp.MustCompile("(?m)(?:^|`|=\\w+ )knoten ([a-z]+)( [a-z]+)?").FindAllStringSubmatch(text, -1) {
			if !names[match[1]] && !names[match[1]+match[2]] {
				t.Errorf("%s names the command %q, which does not exist", source, match[0])
			}
		}
	}
	for _, needed := range []string{"KNOTEN_AGENT", "--json", "--from", "--body-file", "not protection", "agreement", "conflict", "`text_file`", "`batch_file`"} {
		if !strings.Contains(skillText, needed) {
			t.Errorf("the skill does not mention %s", needed)
		}
	}
}
