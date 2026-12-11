package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// A person typing into the dashboard writes ~/folder and program names; these
// become the absolute paths the rest of Aether requires.

func expandHome(path string) string {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok && path != "~" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, rest)
}

// expandProgram resolves a program name with the daemon's PATH, and ~ in every
// argument. Names that cannot be resolved are left to fail validation.
func expandProgram(argv []string) {
	for i := range argv {
		argv[i] = expandHome(argv[i])
	}
	if len(argv) > 0 && !filepath.IsAbs(argv[0]) {
		if found, err := exec.LookPath(argv[0]); err == nil && filepath.IsAbs(found) {
			argv[0] = found
		}
	}
}

func expandAgentPaths(req *CreateAgentRequest) {
	for _, list := range [][]string{req.AllowedPaths, req.WritePaths} {
		for i := range list {
			list[i] = expandHome(list[i])
		}
	}
	req.CommandDir, req.SkillsDir = expandHome(req.CommandDir), expandHome(req.SkillsDir)
	for _, c := range req.Commands {
		expandProgram(c.Argv)
	}
}
