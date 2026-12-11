package tools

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
			return truncate(line, 160)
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

func (r *Runtime) skillTool() tool {
	return tool{
		name: "load_skill", version: "1", readOnly: true, needs: needsSkills,
		description: "Load instructions for a kind of task. Load the matching skill before doing that task.",
		params:      []param{{name: "name", kind: "string", required: true, description: "The skill's name."}},
		timeout:     10 * time.Second, maxOutput: maxSkillBytes,
		run: func(_ context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
			name, _ := args["name"].(string)
			if !slices.Contains(skillNames(a.Options.SkillsDir), name) {
				return "", fmt.Errorf("name must be one of: %s", strings.Join(skillNames(a.Options.SkillsDir), ", "))
			}
			return readSkill(a.Options.SkillsDir, name)
		},
	}
}
