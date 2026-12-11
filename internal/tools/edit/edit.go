// Package edit implements write_file and edit_file with atomic replacement.
package edit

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
	maxWriteBytes = 12 << 10
	// maxReplaceBytes keeps the whole difference small enough to review.
	maxReplaceBytes = 16 << 10
	absent          = "absent"
)

type writer struct{ guard *fsguard.Guard }

// Tools returns the tools that change files, each change approved by a person.
func Tools(guard *fsguard.Guard) []toolkit.Tool {
	w := writer{guard}
	context := func(a agent.Agent) string { return fsguard.FolderList(a.WritePaths) }
	path := toolkit.Param{Name: "path", Kind: "string", Required: true, Description: "File such as \"drafts/note.md\"."}
	tools := []toolkit.Tool{
		{
			Name: "write_file", Version: "1", Needs: toolkit.NeedsWrite,
			Description: "Create a text file, or replace all of its contents. The user must approve each change. " +
				"The folder it goes in must already exist.",
			Params: []toolkit.Param{path,
				{Name: "content", Kind: "string", Required: true, Description: "The complete new contents of the file."}},
			Timeout: 10 * time.Second, MaxOutput: toolkit.MaxOutput,
			Run: w.writeFile, Preview: w.previewWrite,
		},
		{
			Name: "edit_file", Version: "1", Needs: toolkit.NeedsWrite,
			Description: "Change part of a text file by replacing one piece of text with another. " +
				"The user must approve each change.",
			Params: []toolkit.Param{path,
				{Name: "old_text", Kind: "string", Required: true, Description: "Exact text to replace; it must appear once."},
				{Name: "new_text", Kind: "string", Required: true, Description: "What to put in its place."}},
			Timeout: 10 * time.Second, MaxOutput: toolkit.MaxOutput,
			Run: w.writeFile, Preview: w.previewWrite,
		},
	}
	for i := range tools {
		tools[i].Context = context
	}
	return tools
}

type target struct {
	root *os.Root
	name string
	// shown is the path as the model wrote it.
	shown  string
	exists bool
	old    []byte
	mode   fs.FileMode
}

func (t target) precondition() string {
	if !t.exists {
		return absent
	}
	return toolkit.Hash(t.old)
}

// target opens a writable location and works out the file's new contents, from
// either "content" or an "old_text" replacement. The caller closes its root.
func (w writer) target(a agent.Agent, args toolkit.Args) (target, string, error) {
	request, _ := args["path"].(string)
	content, whole := args["content"].(string)
	before, _ := args["old_text"].(string)
	after, _ := args["new_text"].(string)
	unsafe := func(s string) bool { return !utf8.ValidString(s) || strings.ContainsFunc(s, toolkit.Hidden) }
	var t target
	switch {
	case unsafe(content) || unsafe(after):
		return t, "", errors.New("content must be plain text without control or text-direction characters")
	case strings.ContainsFunc(request, func(c rune) bool { return c == '\n' || c == '\t' || toolkit.Hidden(c) }):
		return t, "", errors.New("path contains characters that are not allowed")
	case strings.HasSuffix(request, "/") || !strings.Contains(request, "/"):
		return t, "", errors.New("path must name a file inside an available folder")
	}

	root, name, err := w.guard.Open(a.WritePaths, request, true)
	if err != nil {
		return t, "", err
	}
	t = target{root: root, name: name, shown: request, mode: 0o644}
	fail := func(err error) (target, string, error) {
		root.Close()
		return target{}, "", err
	}
	if err := t.load(); err != nil {
		return fail(err)
	}
	if !whole {
		// Its errors say whether text is present, which is reading.
		folder := a.WritePaths[slices.Index(fsguard.RootNames(a.WritePaths), strings.SplitN(request, "/", 2)[0])]
		switch {
		case !slices.Contains(a.AllowedPaths, folder):
			return fail(errors.New("edit_file only changes folders this agent may also read"))
		case !t.exists:
			return fail(errors.New("there is no file to edit"))
		case before == "" || strings.Count(string(t.old), before) != 1:
			return fail(errors.New("old_text must appear exactly once in the file"))
		}
		content = strings.Replace(string(t.old), before, after, 1)
	}
	if len(content) > maxReplaceBytes || (whole && len(content) > maxWriteBytes) {
		return fail(fmt.Errorf("content must be at most %d bytes", maxWriteBytes))
	}
	return t, content, nil
}

// load reads what is there now.
func (t *target) load() error {
	t.exists, t.old = false, nil
	info, err := t.root.Lstat(t.name)
	if errors.Is(err, fs.ErrNotExist) {
		if parent, err := t.root.Stat(path.Dir(t.name)); err != nil || !parent.IsDir() {
			return errors.New("the folder for this file does not exist")
		}
		return nil
	}
	switch {
	case err != nil || !info.Mode().IsRegular():
		return errors.New("only a regular file can be replaced")
	case info.Mode().Perm()&0o111 != 0:
		return errors.New("executable files cannot be changed")
	case info.Size() > maxReplaceBytes:
		return fmt.Errorf("files larger than %d bytes cannot be replaced", maxReplaceBytes)
	}
	f, err := t.root.OpenFile(t.name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return errors.New("the file could not be read")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReplaceBytes+1))
	if err != nil || len(data) > maxReplaceBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return errors.New("only a small text file can be replaced")
	}
	t.exists, t.old, t.mode = true, data, info.Mode().Perm()
	return nil
}

func (w writer) previewWrite(a agent.Agent, args toolkit.Args) (string, string, error) {
	t, content, err := w.target(a, args)
	if err != nil {
		return "", "", err
	}
	defer t.root.Close()
	header := fmt.Sprintf("Create new file %s (%d bytes)", t.shown, len(content))
	if t.exists {
		if string(t.old) == content {
			return "", "", errors.New("the file already has that content")
		}
		header = fmt.Sprintf("Replace file %s (%d bytes now, %d bytes after)", t.shown, len(t.old), len(content))
	}
	return header + "\n" + diff(string(t.old), content), t.precondition(), nil
}

// writeFile replaces the file atomically: it holds either the old or the new
// contents, never part of each. An error other than ErrOutcomeUnknown means
// that nothing changed.
func (w writer) writeFile(ctx context.Context, a agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
	t, content, err := w.target(a, args)
	if err != nil {
		return "", err
	}
	defer t.root.Close()
	changed := errors.New("the file changed after approval was requested; nothing was written")
	if t.precondition() != c.Precondition {
		return "", changed
	}

	// The temporary name is hidden, so no tool can see or target it.
	temp := path.Join(path.Dir(t.name), ".aether-"+c.InvocationID)
	f, err := t.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, t.mode)
	if err != nil {
		return "", errors.New("the folder cannot be written to")
	}
	defer t.root.Remove(temp) // Fails harmlessly after a rename.
	_, err = f.WriteString(content)
	if t.exists {
		err = errors.Join(err, f.Chmod(t.mode))
	}
	if errors.Join(err, f.Sync(), f.Close()) != nil || ctx.Err() != nil {
		return "", errors.New("the new contents could not be saved; nothing was written")
	}

	if c.Precondition == absent {
		// Link, unlike rename, refuses to replace a file that has appeared.
		if err := t.root.Link(temp, t.name); err != nil {
			return "", changed
		}
	} else {
		if err := t.load(); err != nil || t.precondition() != c.Precondition {
			return "", changed
		}
		if err := t.root.Rename(temp, t.name); err != nil {
			return "", errors.New("the file could not be replaced; nothing was written")
		}
	}

	dir, err := t.root.Open(path.Dir(t.name))
	if err == nil {
		err = errors.Join(dir.Sync(), dir.Close())
	}
	if err != nil {
		return "", fmt.Errorf("%w: the file was written but may not survive a power failure", execution.ErrOutcomeUnknown)
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(content), t.shown), nil
}

// Observe reports how a file compares with what a call meant to write, to help
// a person reconcile an unknown outcome.
func Observe(guard *fsguard.Guard, a agent.Agent, name string, args toolkit.Args) string {
	// Only the file tools have a file to compare.
	if name != "write_file" && name != "edit_file" {
		return ""
	}
	w := writer{guard}
	if before, ok := args["old_text"].(string); ok {
		return w.observeEdit(a, args, before)
	}
	target, content, err := w.target(a, args)
	if err != nil {
		return "the file cannot be inspected: " + err.Error()
	}
	defer target.root.Close()
	switch {
	case !target.exists:
		return "the file does not exist"
	case string(target.old) == content:
		return "the file currently has the requested contents"
	default:
		return "the file does not have the requested contents"
	}
}

// observeEdit looks for the old and new text, since a finished edit can no
// longer be recomputed from the old text.
func (w writer) observeEdit(a agent.Agent, args toolkit.Args, before string) string {
	request, _ := args["path"].(string)
	after, _ := args["new_text"].(string)
	root, name, err := w.guard.Open(a.WritePaths, request, false)
	if err != nil {
		return "the file cannot be inspected: " + err.Error()
	}
	defer root.Close()
	t := target{root: root, name: name}
	if err := t.load(); err != nil || !t.exists {
		return "the file cannot be inspected"
	}
	switch old := string(t.old); {
	case strings.Contains(old, after) && !strings.Contains(old, before):
		return "the file appears to contain the edit"
	case strings.Contains(old, before):
		return "the file still contains the old text"
	default:
		return "the file contains neither the old nor the new text"
	}
}

// diff shows removed and added lines, with three lines of context. Both inputs
// are small enough for a direct longest-common-subsequence comparison.
func diff(old, new string) string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	a, b := split(old), split(new)
	const maxCells = 4 << 20
	var lines []string
	if (len(a)+1)*(len(b)+1) > maxCells {
		for _, l := range a {
			lines = append(lines, "-"+l)
		}
		for _, l := range b {
			lines = append(lines, "+"+l)
		}
	} else {
		// common[i][j] is the length of the shared subsequence of a[i:], b[j:].
		common := make([][]int, len(a)+1)
		for i := range common {
			common[i] = make([]int, len(b)+1)
		}
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					common[i][j] = common[i+1][j+1] + 1
				} else {
					common[i][j] = max(common[i+1][j], common[i][j+1])
				}
			}
		}
		for i, j := 0, 0; i < len(a) || j < len(b); {
			switch {
			case i < len(a) && j < len(b) && a[i] == b[j]:
				lines = append(lines, " "+a[i])
				i, j = i+1, j+1
			case i < len(a) && (j == len(b) || common[i+1][j] >= common[i][j+1]):
				lines = append(lines, "-"+a[i])
				i++
			default:
				lines = append(lines, "+"+b[j])
				j++
			}
		}
	}

	const context = 3
	keep := make([]bool, len(lines))
	for i, l := range lines {
		if l[0] != ' ' {
			for j := max(i-context, 0); j <= min(i+context, len(lines)-1); j++ {
				keep[j] = true
			}
		}
	}
	var out []string
	for i, l := range lines {
		switch {
		case keep[i]:
			out = append(out, l)
		case i == 0 || keep[i-1]:
			out = append(out, "...")
		}
	}
	if len(a) > 0 && len(b) > 0 && strings.HasSuffix(old, "\n") != strings.HasSuffix(new, "\n") {
		out = append(out, "(the newline at the end of the file changes)")
	}
	return strings.Join(out, "\n")
}
