package fsguard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ProgramDirs returns the folders holding a program and everything its
// arguments name: scripts, libraries, and settings. An agent that could write
// there could change what runs. Both a link's folder and its target's count.
// Relative arguments are resolved against dir.
func ProgramDirs(argv []string, dir string) []string {
	var out []string
	add := func(path string) {
		if !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	for _, arg := range argv {
		// Options such as --config=file name a path after the sign.
		if _, value, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(arg, "-") {
			arg = value
		}
		if !filepath.IsAbs(arg) {
			if dir == "" {
				continue
			}
			arg = filepath.Join(dir, arg)
		}
		for _, path := range []string{filepath.Clean(arg), Evaluated(arg)} {
			info, err := os.Stat(path)
			switch {
			case err != nil:
			case info.IsDir():
				add(path)
			default:
				add(filepath.Dir(path))
			}
		}
	}
	return out
}

// Evaluated follows links, returning path unchanged if it cannot.
func Evaluated(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}
