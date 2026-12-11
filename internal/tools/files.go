package tools

import (
	"bytes"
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
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
)

const (
	// readChunk is kept small because every result is sent to the model again
	// on each later call, and provider token limits are tight.
	readChunk       = 6 << 10
	maxToolOutput   = 8 << 10
	maxListed       = 200
	maxScanned      = 2000
	maxAllowedPaths = 10
	maxMatches      = 20
	maxSnippet      = 200
	maxSearchedFile = 2 << 20
	maxQuery        = 200
)

func (r *Runtime) fileTools() []tool {
	return []tool{
		{
			name: "list_files", version: "1", readOnly: true, needs: needsRead,
			description: "List the files in a folder.",
			params: []param{{name: "path", kind: "string",
				description: "Folder such as \"docs\" or \"docs/guides\". Omit to list the available folders."}},
			timeout: 10 * time.Second, maxOutput: maxToolOutput, run: r.listFiles,
		},
		{
			name: "read_file", version: "1", readOnly: true, needs: needsRead,
			description: "Read part of a text file.",
			params: []param{
				{name: "path", kind: "string", required: true, description: "File such as \"docs/readme.md\"."},
				{name: "offset", kind: "integer", description: "Byte position to start from. Defaults to 0."},
			},
			timeout: 10 * time.Second, maxOutput: maxToolOutput, run: r.readFile,
		},
		{
			name: "search_files", version: "1", readOnly: true, needs: needsRead,
			description: "Find lines containing some text, ignoring case. Use this to locate information in large files. " +
				"Each match gives the offset to pass to read_file.",
			params: []param{
				{name: "query", kind: "string", required: true, description: "A word or short phrase to find."},
				{name: "path", kind: "string", description: "Folder or file to search. Omit to search every available folder."},
			},
			timeout: 20 * time.Second, maxOutput: maxToolOutput, run: r.searchFiles,
		},
	}
}

func resolveDir(dir string) (string, error) {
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

// within reports whether child is parent or lies inside it. It compares files
// rather than names, so it holds on case-insensitive filesystems.
func within(child, parent string) bool {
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

func (r *Runtime) exposesData(dir string) bool {
	return within(dir, r.protected) || within(r.protected, dir)
}

// allowedRoots canonicalizes the directories an agent may read. Each is known
// to the model by its folder name, which must therefore be unique.
func (r *Runtime) allowedRoots(paths []string) ([]string, error) {
	if len(paths) > maxAllowedPaths {
		return nil, fmt.Errorf("at most %d allowed paths", maxAllowedPaths)
	}
	out := []string{}
	for _, p := range paths {
		dir, err := resolveDir(p)
		if err != nil {
			return nil, fmt.Errorf("allowed path %q: %w", p, err)
		}
		if r.exposesData(dir) {
			return nil, fmt.Errorf("allowed path %q would expose Aether's data directory", p)
		}
		name := filepath.Base(dir)
		if strings.HasPrefix(name, ".") || name == string(filepath.Separator) {
			return nil, fmt.Errorf("allowed path %q: hidden and root directories cannot be allowed", p)
		}
		if slices.Contains(rootNames(out), name) {
			return nil, fmt.Errorf("two allowed paths are both named %q", name)
		}
		out = append(out, dir)
	}
	return out, nil
}

func rootNames(paths []string) []string {
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	return names
}

var errNotFound = errors.New("no such file or folder")

// open resolves a model-supplied path such as "docs/a.md" inside an allowed
// directory. It refuses hidden names and symbolic links. The returned name is
// relative to the root, which the caller must close.
func (r *Runtime) open(a agent.Agent, request string) (*os.Root, string, error) {
	return r.openIn(a.AllowedPaths, request, false)
}

// openIn is open for a given set of directories. missingLeaf allows the final
// name not to exist yet; its folder must.
func (r *Runtime) openIn(paths []string, request string, missingLeaf bool) (*os.Root, string, error) {
	segments := strings.Split(strings.TrimSuffix(request, "/"), "/")
	for _, s := range segments {
		if s == "" || strings.HasPrefix(s, ".") {
			return nil, "", errors.New("path must be relative to an available folder, without hidden names or \"..\"")
		}
	}
	n := slices.Index(rootNames(paths), segments[0])
	if n < 0 {
		return nil, "", fmt.Errorf("path must start with one of: %s", strings.Join(rootNames(paths), ", "))
	}
	dir := paths[n]
	// The directory may have been replaced since the agent was created.
	if resolved, err := resolveDir(dir); err != nil || resolved != dir || r.exposesData(dir) {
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
			return nil, "", errNotFound
		}
	}
	return root, name, nil
}

func (r *Runtime) listFiles(ctx context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	request, _ := args["path"].(string)
	if request == "" || request == "." {
		return strings.Join(rootNames(a.AllowedPaths), "/\n") + "/", nil
	}
	root, name, err := r.open(a, request)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errNotFound
	}
	defer dir.Close()
	entries, err := dir.ReadDir(maxScanned)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("not a folder that can be listed")
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })

	var lines []string
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if strings.HasPrefix(e.Name(), ".") || e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		if len(lines) == maxListed {
			lines = append(lines, "[more entries not shown]")
			break
		}
		switch info, err := e.Info(); {
		case err != nil:
		case info.IsDir():
			lines = append(lines, e.Name()+"/")
		case info.Mode().IsRegular():
			lines = append(lines, fmt.Sprintf("%s (%d bytes)", e.Name(), info.Size()))
		}
	}
	if len(lines) == 0 {
		return "[empty folder]", nil
	}
	return strings.Join(lines, "\n"), nil
}

func (r *Runtime) readFile(_ context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	request, _ := args["path"].(string)
	offset, _ := args["offset"].(int64)
	if offset < 0 {
		return "", errors.New("offset must not be negative")
	}
	root, name, err := r.open(a, request)
	if err != nil {
		return "", err
	}
	defer root.Close()
	// O_NONBLOCK stops a named pipe from hanging the open.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", errNotFound
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("not a regular file")
	}
	if offset > info.Size() {
		return "", fmt.Errorf("offset is past the end of the file (%d bytes)", info.Size())
	}

	// A few extra bytes allow the chunk to end on a character boundary.
	data := make([]byte, readChunk+utf8.UTFMax)
	n, err := f.ReadAt(data, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("the file could not be read")
	}
	data = data[:n]
	for len(data) > 0 && offset > 0 && !utf8.RuneStart(data[0]) {
		data, offset = data[1:], offset+1
	}
	more := len(data) > readChunk
	if more {
		end := readChunk
		for end > 0 && !utf8.RuneStart(data[end]) {
			end--
		}
		data = data[:end]
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("not a text file")
	}
	if !more {
		return string(data), nil
	}
	next := offset + int64(len(data))
	return fmt.Sprintf("%s\n[%d bytes remain; call read_file with offset %d to continue]",
		data, info.Size()-next, next), nil
}

func (r *Runtime) searchFiles(ctx context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	query, _ := args["query"].(string)
	if query == "" || len(query) > maxQuery {
		return "", fmt.Errorf("query must be 1 to %d bytes", maxQuery)
	}
	targets := rootNames(a.AllowedPaths)
	if request, _ := args["path"].(string); request != "" && request != "." {
		targets = []string{request}
	}

	s := search{query: bytes.ToLower([]byte(query))}
	for _, target := range targets {
		if err := r.searchIn(ctx, a, target, &s); err != nil {
			return "", err
		}
	}
	if len(s.matches) == 0 {
		s.matches = []string{"[no matches]"}
	}
	if s.truncated {
		s.matches = append(s.matches, "[search stopped early; use a narrower query or path]")
	}
	return strings.Join(s.matches, "\n"), nil
}

type search struct {
	query     []byte
	matches   []string
	files     int
	truncated bool
}

// searchIn walks one folder or file, applying the same refusals as read_file.
func (r *Runtime) searchIn(ctx context.Context, a agent.Agent, target string, s *search) error {
	root, start, err := r.open(a, target)
	if err != nil {
		return err
	}
	defer root.Close()
	prefix := strings.Split(strings.TrimSuffix(target, "/"), "/")[0]

	return fs.WalkDir(root.FS(), start, func(name string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // An unreadable entry does not fail the whole search.
		}
		if name != start && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// Symbolic links and named pipes are not regular files.
		if !d.Type().IsRegular() {
			return nil
		}
		if s.files++; s.files > maxScanned || len(s.matches) >= maxMatches {
			s.truncated = true
			return fs.SkipAll
		}
		s.searchFile(root, name, path.Join(prefix, name))
		return nil
	})
}

func (s *search) searchFile(root *os.Root, name, shown string) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSearchedFile {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSearchedFile))
	if err != nil || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return
	}
	offset := 0
	for line := range bytes.Lines(data) {
		if at := bytes.Index(bytes.ToLower(line), s.query); at >= 0 {
			if len(s.matches) >= maxMatches {
				s.truncated = true
				return
			}
			// Show the part of a long line that holds the match.
			from := min(max(at-maxSnippet/2, 0), len(line))
			snippet := strings.ToValidUTF8(string(line[from:min(from+maxSnippet, len(line))]), "")
			s.matches = append(s.matches,
				fmt.Sprintf("%s (offset %d): %s", shown, offset, strings.TrimSpace(snippet)))
		}
		offset += len(line)
	}
}
