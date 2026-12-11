package tools

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"

	"aether/internal/agent"
)

// What a built-in tool must be given.
const (
	needsNothing = iota
	needsRead
	needsWrite
	needsHosts
	needsCommands
	needsSkills
)

const (
	maxHosts    = 20
	maxCommands = 10
	maxArgv     = 30
)

var (
	hostName    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	commandName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)
)

// prepareOptions checks that every setting is used by some tool, that every
// tool has its settings, and that the settings are safe.
func (r *Runtime) prepareOptions(a *agent.Agent) error {
	used := make(map[int]bool)
	for _, name := range a.Tools {
		if t, ok := r.find(name); ok {
			used[t.needs] = true
		}
	}
	o := &a.Options
	if slices.Contains(a.Tools, "edit_file") && !slices.Contains(a.Tools, "read_file") {
		return errors.New("edit_file needs read_file, with the same folder in the allowed paths")
	}
	for _, rule := range []struct {
		need  int
		given bool
		what  string
	}{
		{needsRead, len(a.AllowedPaths) > 0, "tools that read files and allowed paths"},
		{needsWrite, len(a.WritePaths) > 0, "tools that change files and write paths"},
		{needsHosts, len(o.Hosts) > 0, "web_fetch and allowed hosts"},
		{needsCommands, len(o.Commands) > 0 || o.CommandDir != "", "run_command, commands, and a command folder"},
		{needsSkills, o.SkillsDir != "", "load_skill and a skills folder"},
	} {
		if used[rule.need] != rule.given {
			return fmt.Errorf("%s must be given together", rule.what)
		}
	}

	if len(o.Hosts) > maxHosts {
		return fmt.Errorf("at most %d hosts", maxHosts)
	}
	for i, h := range o.Hosts {
		h = strings.ToLower(h)
		if !hostName.MatchString(h) || net.ParseIP(h) != nil {
			return fmt.Errorf("%q is not a host name such as docs.example.com", o.Hosts[i])
		}
		o.Hosts[i] = h
	}

	if len(o.Commands) > maxCommands {
		return fmt.Errorf("at most %d commands", maxCommands)
	}
	var names []string
	for _, c := range o.Commands {
		switch {
		case !commandName.MatchString(c.Name) || slices.Contains(names, c.Name):
			return fmt.Errorf("command name %q is invalid or repeated", c.Name)
		case len(c.Argv) == 0 || len(c.Argv) > maxArgv || !isFile(c.Argv[0]):
			return fmt.Errorf("command %q must start with the absolute path of a program", c.Name)
		case strings.ContainsFunc(strings.Join(c.Argv, " "), hidden):
			return fmt.Errorf("command %q contains characters that are not allowed", c.Name)
		}
		names = append(names, c.Name)
	}
	if used[needsCommands] {
		if len(o.Commands) == 0 || o.CommandDir == "" {
			return errors.New("run_command needs both commands and a command folder")
		}
		dirs, err := r.allowedRoots([]string{o.CommandDir})
		if err != nil {
			return err
		}
		o.CommandDir = dirs[0]
	}
	if used[needsSkills] {
		dirs, err := r.allowedRoots([]string{o.SkillsDir})
		if err != nil {
			return err
		}
		o.SkillsDir = dirs[0]
		if len(skillNames(o.SkillsDir)) == 0 {
			return fmt.Errorf("no skills found in %q; expected <name>/%s", o.SkillsDir, skillFile)
		}
	}
	return nil
}

// protectedDirs are folders whose contents steer or run as part of the agent,
// beyond its Python tools.
func protectedDirs(a agent.Agent) []string {
	var out []string
	if a.Options.SkillsDir != "" {
		out = append(out, a.Options.SkillsDir)
	}
	if a.Options.CommandDir != "" {
		out = append(out, a.Options.CommandDir)
		for _, c := range a.Options.Commands {
			out = append(out, programDirs(c.Argv, a.Options.CommandDir)...)
		}
	}
	return out
}
