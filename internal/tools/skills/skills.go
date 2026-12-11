// Package skills implements load_skill: instructions an agent loads on demand.
package skills

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
)

// A skill pack is a folder <skills>/<name>/SKILL.md of instructions that an
// agent loads when it needs them.

const (
	skillFile     = "SKILL.md"
	maxSkills     = 20
	maxSkillBytes = 8 << 10
)

func readSkill(dir, name string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errors.New("the skills folder is not available")
	}
	defer root.Close()
	file := path.Join(name, skillFile)
	for _, p := range []string{name, file} {
		if info, err := root.Lstat(p); err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return "", errors.New("no such skill")
		}
	}
	f, err := root.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.New("no such skill")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSkillBytes))
	if err != nil {
		return "", errors.New("the skill could not be read")
	}
	return strings.ToValidUTF8(string(data), ""), nil
}

func skillNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && len(names) < maxSkills {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), skillFile)); err == nil {
				names = append(names, e.Name())
			}
		}
	}
	slices.Sort(names)
	return names
}

// skillSummary is the first line that is not a heading or a separator.
func skillSummary(text string) string {
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "description:"))
		if line != "" && !strings.HasPrefix(line, "#") && line != "---" {
			return toolkit.Truncate(line, 160)
		}
	}
	return ""
}

func skillList(dir string) string {
	var lines []string
	for _, name := range skillNames(dir) {
		text, err := readSkill(dir, name)
		if err == nil {
			lines = append(lines, name+" ("+skillSummary(text)+")")
		}
	}
	return strings.Join(lines, "; ")
}

// Prepare validates an agent's skills folder.
func Prepare(guard *fsguard.Guard, a *agent.Agent) error {
	dirs, err := guard.AllowedRoots([]string{a.Options.SkillsDir})
	if err != nil {
		return err
	}
	a.Options.SkillsDir = dirs[0]
	if len(skillNames(a.Options.SkillsDir)) == 0 {
		return fmt.Errorf("no skills found in %q; expected <name>/%s", a.Options.SkillsDir, skillFile)
	}
	return nil
}

// Tools returns load_skill.
func Tools() []toolkit.Tool {
	return []toolkit.Tool{loadSkill()}
}

func loadSkill() toolkit.Tool {
	return toolkit.Tool{
		Name: "load_skill", Version: "1", ReadOnly: true, Needs: toolkit.NeedsSkills,
		Context:     func(a agent.Agent) string { return " Skills: " + skillList(a.Options.SkillsDir) + "." },
		Description: "Load instructions for a kind of task. Load the matching skill before doing that task.",
		Params:      []toolkit.Param{{Name: "name", Kind: "string", Required: true, Description: "The skill's name."}},
		Timeout:     10 * time.Second, MaxOutput: maxSkillBytes,
		Run: func(_ context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
			name, _ := args["name"].(string)
			if !slices.Contains(skillNames(a.Options.SkillsDir), name) {
				return "", fmt.Errorf("name must be one of: %s", strings.Join(skillNames(a.Options.SkillsDir), ", "))
			}
			return readSkill(a.Options.SkillsDir, name)
		},
	}
}
