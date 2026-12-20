// Package fsguard is the filesystem boundary for tools: which folders an agent
// may reach, how a model's path is resolved inside them, and which folders must
// never be writable. It depends only on the standard library.
package fsguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const maxAllowedPaths = 10

// Guard keeps tools out of one protected folder: Aether's own data.
type Guard struct {
	protected string
}

// New returns a guard. protected must exist.
func New(protected string) (*Guard, error) {
	resolved, err := ResolveDir(protected)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	return &Guard{protected: resolved}, nil
}

// ResolveDir returns the real location of an existing absolute directory.
func ResolveDir(dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errors.New("path must be absolute")
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("path is not a directory")
	}
	return resolved, nil
}

// IsFile reports whether path is an existing regular file, given absolutely.
func IsFile(path string) bool {
	info, err := os.Stat(path)
	return filepath.IsAbs(path) && err == nil && info.Mode().IsRegular()
}

// Within reports whether child is parent or lies inside it. It compares files
// rather than names, so it holds on case-insensitive filesystems.
func Within(child, parent string) bool {
	want, err := os.Stat(parent)
	if err != nil {
		return false
	}
	for {
		if got, err := os.Stat(child); err == nil && os.SameFile(got, want) {
			return true
		}
		next := filepath.Dir(child)
		if next == child {
			return false
		}
		child = next
	}
}

// Exposes reports whether access to dir would reach the protected folder.
func (g *Guard) Exposes(dir string) bool {
	return Within(dir, g.protected) || Within(g.protected, dir)
}

// Contains reports whether path lies inside the protected folder.
func (g *Guard) Contains(path string) bool { return Within(path, g.protected) }

// Protected is Aether's data directory, by its real location.
func (g *Guard) Protected() string { return g.protected }

// AllowedRoots canonicalizes the directories an agent may use. Each is known
// to the model by its folder name, which must therefore be unique.
func (g *Guard) AllowedRoots(paths []string) ([]string, error) {
	if len(paths) > maxAllowedPaths {
		return nil, fmt.Errorf("at most %d allowed paths", maxAllowedPaths)
	}
	out := []string{}
	for _, p := range paths {
		dir, err := ResolveDir(p)
		if err != nil {
			return nil, fmt.Errorf("allowed path %q: %w", p, err)
		}
		if g.Exposes(dir) {
			return nil, fmt.Errorf("allowed path %q would expose Aether's data directory", p)
		}
		name := filepath.Base(dir)
		if strings.HasPrefix(name, ".") || name == string(filepath.Separator) {
			return nil, fmt.Errorf("allowed path %q: hidden and root directories cannot be allowed", p)
		}
		if slices.Contains(RootNames(out), name) {
			return nil, fmt.Errorf("two allowed paths are both named %q", name)
		}
		out = append(out, dir)
	}
	return out, nil
}

// RootNames are the names by which a model refers to allowed folders.
func RootNames(paths []string) []string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return names
}

// FolderList tells a model which folders it may name. Only names are sent, not
// their location on this machine.
func FolderList(paths []string) string {
	return " Available folders: " + strings.Join(RootNames(paths), ", ") + "."
}

// ErrNotFound is shown to a model for anything it may not or cannot reach.
var ErrNotFound = errors.New("no such file or folder")

// ErrOutside refuses a path that tries to leave the allowed folders or name a
// hidden file.
var ErrOutside = errors.New("path must be relative to an available folder, without hidden names or \"..\"")

// Open resolves a model-supplied path such as "docs/a.md" inside one of the
// allowed directories. It refuses hidden names and symbolic links. missingLeaf
// allows the final name not to exist yet; its folder must. The returned name is
// relative to the root, which the caller must close.
func (g *Guard) Open(paths []string, request string, missingLeaf bool) (*os.Root, string, error) {
	segments := strings.Split(strings.TrimSuffix(request, "/"), "/")
	for _, s := range segments {
		if s == "" || strings.HasPrefix(s, ".") {
			return nil, "", ErrOutside
		}
	}
	n := slices.Index(RootNames(paths), segments[0])
	if n < 0 {
		return nil, "", fmt.Errorf("path must start with one of: %s", strings.Join(RootNames(paths), ", "))
	}
	dir := paths[n]
	// The directory may have been replaced since the agent was created.
	if resolved, err := ResolveDir(dir); err != nil || resolved != dir || g.Exposes(dir) {
		return nil, "", errors.New("that folder is no longer available")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", errors.New("that folder is no longer available")
	}

	name := "."
	for n, s := range segments[1:] {
		name = path.Join(name, s)
		info, err := root.Lstat(name)
		if missingLeaf && n == len(segments)-2 && errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil || info.Mode()&fs.ModeSymlink != 0 {
			root.Close()
			return nil, "", ErrNotFound
		}
	}
	return root, name, nil
}
