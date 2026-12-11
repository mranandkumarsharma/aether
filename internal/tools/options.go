package tools

import (
	"errors"
	"fmt"
	"slices"

	"aether/internal/agent"
	"aether/internal/tools/command"
	"aether/internal/tools/skills"
	"aether/internal/tools/toolkit"
	"aether/internal/tools/web"
)

// prepareOptions checks that every setting is used by some tool and every tool
// has its settings, then lets each kind of tool validate its own.
func (r *Runtime) prepareOptions(a *agent.Agent) error {
	used := make(map[toolkit.Need]bool)
	for _, name := range a.Tools {
		if t, ok := r.find(name); ok {
			used[t.Needs] = true
		}
	}
	o := &a.Options
	if slices.Contains(a.Tools, "edit_file") && !slices.Contains(a.Tools, "read_file") {
		return errors.New("edit_file needs read_file, with the same folder in the allowed paths")
	}
	if slices.Contains(a.Tools, "move_file") && len(a.AllowedPaths) == 0 {
		return errors.New("move_file needs a tool that reads files, with the same folder in the allowed paths")
	}
	for _, rule := range []struct {
		need  toolkit.Need
		given bool
		what  string
	}{
		{toolkit.NeedsRead, len(a.AllowedPaths) > 0, "tools that read files and allowed paths"},
		{toolkit.NeedsWrite, len(a.WritePaths) > 0, "tools that change files and write paths"},
		{toolkit.NeedsHosts, len(o.Hosts) > 0, "web_fetch and allowed hosts"},
		{toolkit.NeedsCommands, len(o.Commands) > 0 || o.CommandDir != "", "run_command, commands, and a command folder"},
		{toolkit.NeedsSkills, o.SkillsDir != "", "load_skill and a skills folder"},
	} {
		if used[rule.need] != rule.given {
			return fmt.Errorf("%s must be given together", rule.what)
		}
	}
	if err := web.Prepare(a); err != nil {
		return err
	}
	if used[toolkit.NeedsCommands] {
		if err := command.Prepare(r.guard, a); err != nil {
			return err
		}
	}
	if used[toolkit.NeedsSkills] {
		return skills.Prepare(r.guard, a)
	}
	return nil
}
