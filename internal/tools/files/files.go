// Package files implements list_files, find_files, read_file, and search_files.
package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
)

const (
	// readChunk is kept small because every result is sent to the model again
	// on each later call, and provider token limits are tight.
	readChunk       = 6 << 10
	maxListed       = 200
	maxScanned      = 2000
	maxMatches      = 20
	maxSnippet      = 200
	maxSearchedFile = 2 << 20
	maxQuery        = 200
	maxFound        = 100
	// Names are cheap to look at, so more are scanned than file contents.
	maxNames = 20000
)

type files struct{ guard *fsguard.Guard }

// Tools returns the tools that read files within an agent's allowed folders.
func Tools(guard *fsguard.Guard) []toolkit.Tool {
	ft := files{guard}
	context := func(a agent.Agent) string { return fsguard.FolderList(a.AllowedPaths) }
	tools := []toolkit.Tool{
		{
			Name: "list_files", Version: "1", ReadOnly: true, Needs: toolkit.NeedsRead,
			Description: "List the files in a folder.",
			Params: []toolkit.Param{{Name: "path", Kind: "string",
				Description: "Folder such as \"docs\" or \"docs/guides\". Omit to list the available folders."}},
			Timeout: 10 * time.Second, MaxOutput: toolkit.MaxOutput, Run: ft.listFiles,
		},
		{
			Name: "find_files", Version: "1", ReadOnly: true, Needs: toolkit.NeedsRead,
			Description: "Find files and folders by name, ignoring case.",
			Params: []toolkit.Param{
				{Name: "name", Kind: "string", Required: true, Description: "Part of a name, or a pattern such as \"*.pdf\"."},
				{Name: "path", Kind: "string", Description: "Folder to look in. Omit to look in every available folder."},
			},
			Timeout: 20 * time.Second, MaxOutput: toolkit.MaxOutput, Run: ft.findFiles,
		},
		{
			Name: "read_file", Version: "1", ReadOnly: true, Needs: toolkit.NeedsRead,
			Description: "Read part of a text file.",
			Params: []toolkit.Param{
				{Name: "path", Kind: "string", Required: true, Description: "File such as \"docs/readme.md\"."},
				{Name: "offset", Kind: "integer", Description: "Byte position to start from. Defaults to 0."},
			},
			Timeout: 10 * time.Second, MaxOutput: toolkit.MaxOutput, Run: ft.readFile,
		},
		{
			Name: "search_files", Version: "1", ReadOnly: true, Needs: toolkit.NeedsRead,
			Description: "Find lines containing some text, ignoring case. Use this to locate information in large files. " +
				"Each match gives the offset to pass to read_file.",
			Params: []toolkit.Param{
				{Name: "query", Kind: "string", Required: true, Description: "A word or short phrase to find."},
				{Name: "path", Kind: "string", Description: "Folder or file to search. Omit to search every available folder."},
			},
			Timeout: 20 * time.Second, MaxOutput: toolkit.MaxOutput, Run: ft.searchFiles,
		},
	}
	for i := range tools {
		tools[i].Context = context
	}
	return tools
}

func (ft files) listFiles(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	request, _ := args["path"].(string)
	if request == "" || request == "." {
		return strings.Join(fsguard.RootNames(a.AllowedPaths), "/\n") + "/", nil
	}
	root, name, err := ft.guard.Open(a.AllowedPaths, request, false)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fsguard.ErrNotFound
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

func (ft files) readFile(_ context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	request, _ := args["path"].(string)
	offset, _ := args["offset"].(int64)
	if offset < 0 {
		return "", errors.New("offset must not be negative")
	}
	root, name, err := ft.guard.Open(a.AllowedPaths, request, false)
	if err != nil {
		return "", err
	}
	defer root.Close()
	// O_NONBLOCK stops a named pipe from hanging the open.
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fsguard.ErrNotFound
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

func (ft files) searchFiles(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	query, _ := args["query"].(string)
	if query == "" || len(query) > maxQuery {
		return "", fmt.Errorf("query must be 1 to %d bytes", maxQuery)
	}
	targets := fsguard.RootNames(a.AllowedPaths)
	if request, _ := args["path"].(string); request != "" && request != "." {
		targets = []string{request}
	}

	s := search{query: bytes.ToLower([]byte(query))}
	for _, target := range targets {
		if err := ft.searchIn(ctx, a, target, &s); err != nil {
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

// walk visits what is under one folder or file, with the same refusals as
// read_file. shown is the path as a model would write it.
func (ft files) walk(ctx context.Context, a agent.Agent, target string,
	visit func(root *os.Root, name, shown string, d fs.DirEntry) error) error {
	root, start, err := ft.guard.Open(a.AllowedPaths, target, false)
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
			return nil // An unreadable entry does not fail the whole walk.
		}
		if name != start && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		return visit(root, name, path.Join(prefix, name), d)
	})
}

func (ft files) searchIn(ctx context.Context, a agent.Agent, target string, s *search) error {
	return ft.walk(ctx, a, target, func(root *os.Root, name, shown string, d fs.DirEntry) error {
		// Symbolic links and named pipes are not regular files.
		if !d.Type().IsRegular() {
			return nil
		}
		if s.files++; s.files > maxScanned || len(s.matches) >= maxMatches {
			s.truncated = true
			return fs.SkipAll
		}
		s.searchFile(root, name, shown)
		return nil
	})
}

func (ft files) findFiles(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	wanted, _ := args["name"].(string)
	if wanted == "" || len(wanted) > maxQuery {
		return "", fmt.Errorf("name must be 1 to %d bytes", maxQuery)
	}
	wanted = strings.ToLower(wanted)
	matches := func(name string) bool { return strings.Contains(name, wanted) }
	if strings.ContainsAny(wanted, "*?[") {
		if _, err := path.Match(wanted, ""); err != nil {
			return "", errors.New("that pattern is not valid")
		}
		matches = func(name string) bool {
			ok, _ := path.Match(wanted, name)
			return ok
		}
	}
	targets := fsguard.RootNames(a.AllowedPaths)
	if request, _ := args["path"].(string); request != "" && request != "." {
		targets = []string{request}
	}

	var found []string
	scanned, truncated := 0, false
	for _, target := range targets {
		err := ft.walk(ctx, a, target, func(_ *os.Root, name, shown string, d fs.DirEntry) error {
			if scanned++; scanned > maxNames || len(found) >= maxFound {
				truncated = true
				return fs.SkipAll
			}
			// The folder being searched is not a result.
			if name == "." || !(d.IsDir() || d.Type().IsRegular()) || !matches(strings.ToLower(d.Name())) {
				return nil
			}
			if d.IsDir() {
				shown += "/"
			}
			found = append(found, shown)
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	if len(found) == 0 {
		found = []string{"[no matches]"}
	}
	if truncated {
		found = append(found, "[search stopped early; use a narrower name or path]")
	}
	return strings.Join(found, "\n"), nil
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
