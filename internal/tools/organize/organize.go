// Package organize implements make_folder, move_file, and trash_file. A person
// approves each change, and nothing is ever overwritten or deleted for good.
package organize

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
)

const (
	// absent is the precondition for creating something.
	absent = "absent"
	// maxTrashNames bounds the search for a free name in the Trash.
	maxTrashNames = 100
)

// Trash is where removed files go; tests point it elsewhere.
type Trash struct{ Dir string }

// NewTrash is the user's own Trash.
func NewTrash() *Trash {
	home, err := os.UserHomeDir()
	if err != nil {
		return &Trash{}
	}
	return &Trash{Dir: filepath.Join(home, ".Trash")}
}

type organizer struct {
	guard *fsguard.Guard
	trash *Trash
}

// Tools returns the tools that rearrange files in an agent's write folders.
func Tools(guard *fsguard.Guard, trash *Trash) []toolkit.Tool {
	o := organizer{guard, trash}
	text := func(name, description string) toolkit.Param {
		return toolkit.Param{Name: name, Kind: "string", Required: true, Description: description}
	}
	tools := []toolkit.Tool{
		{
			Name: "make_folder", Version: "1",
			Description: "Create an empty folder inside an available folder. The folder it goes in must already exist.",
			Params:      []toolkit.Param{text("path", "New folder such as \"drafts/reports\".")},
			Run:         o.makeFolder, Preview: o.previewFolder,
		},
		{
			Name: "move_file", Version: "1",
			Description: "Move or rename one file. It never replaces an existing file.",
			Params: []toolkit.Param{
				text("from", "File to move, such as \"drafts/note.md\"."),
				text("to", "Its new path including the file name, such as \"drafts/old/note.md\"."),
			},
			Run: o.moveFile, Preview: o.previewMove,
		},
		{
			Name: "trash_file", Version: "1",
			Description: "Move one file to the Trash, where the user can recover it.",
			Params:      []toolkit.Param{text("path", "File such as \"drafts/note.md\".")},
			Run:         o.trashFile, Preview: o.previewTrash,
		},
	}
	for i := range tools {
		tools[i].Needs = toolkit.NeedsWrite
		tools[i].Timeout, tools[i].MaxOutput = 10*time.Second, toolkit.MaxOutput
		tools[i].Context = func(a agent.Agent) string { return fsguard.FolderList(a.WritePaths) }
	}
	return tools
}

// place is a name inside an open folder. Changes are made relative to that
// folder, so replacing a parent with a link cannot redirect them.
type place struct {
	dir  *os.File
	name string
	// info is nil when nothing has that name.
	info fs.FileInfo
}

func (p place) close() { p.dir.Close() }

func (p place) fd() int { return int(p.dir.Fd()) }

// at resolves a model-supplied path inside one of the folders. The caller
// closes the result.
func (o organizer) at(folders []string, request string) (place, error) {
	var none place
	if strings.ContainsFunc(request, func(r rune) bool { return r == '\n' || r == '\t' || toolkit.Hidden(r) }) {
		return none, errors.New("path contains characters that are not allowed")
	}
	if strings.HasSuffix(request, "/") || !strings.Contains(request, "/") {
		return none, errors.New("path must name something inside an available folder")
	}
	root, name, err := o.guard.Open(folders, request, true)
	if err != nil {
		return none, err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		info = nil
	} else if err != nil {
		return none, fsguard.ErrNotFound
	}
	dir, err := root.Open(path.Dir(name))
	if err != nil {
		return none, errors.New("the folder for this does not exist")
	}
	return place{dir, path.Base(name), info}, nil
}

// file is at for an existing regular file.
func (o organizer) file(folders []string, request string) (place, error) {
	p, err := o.at(folders, request)
	if err != nil {
		return p, err
	}
	if p.info == nil || !p.info.Mode().IsRegular() {
		p.close()
		return place{}, errors.New("there is no file with that name; only files can be moved or removed")
	}
	return p, nil
}

// identity changes if the file is replaced or written to, without reading it.
func identity(info fs.FileInfo) string {
	var device, inode uint64
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		device, inode = uint64(s.Dev), s.Ino
	}
	return toolkit.Hash(fmt.Appendf(nil, "%d:%d:%d:%d", device, inode, info.Size(), info.ModTime().UnixNano()))
}

// ---- make_folder

func (o organizer) newFolder(a agent.Agent, args toolkit.Args) (place, string, error) {
	request, _ := args["path"].(string)
	p, err := o.at(a.WritePaths, request)
	if err == nil && p.info != nil {
		p.close()
		err = errors.New("something with that name already exists")
	}
	return p, request, err
}

func (o organizer) previewFolder(a agent.Agent, args toolkit.Args) (string, string, error) {
	p, request, err := o.newFolder(a, args)
	if err != nil {
		return "", "", err
	}
	p.close()
	return "Create folder " + request, absent, nil
}

func (o organizer) makeFolder(ctx context.Context, a agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
	p, request, err := o.newFolder(a, args)
	if err != nil {
		return "", err
	}
	defer p.close()
	if c.Precondition != absent {
		return "", errors.New("the approval does not match this change")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := unix.Mkdirat(p.fd(), p.name, 0o755); err != nil {
		return "", errors.New("the folder could not be created")
	}
	return "created " + request, nil
}

// ---- move_file

type move struct {
	from, to         place
	fromName, toName string
}

func (m move) close() { m.from.close(); m.to.close() }

func (o organizer) move(a agent.Agent, args toolkit.Args) (move, error) {
	var m move
	m.fromName, _ = args["from"].(string)
	m.toName, _ = args["to"].(string)
	var err error
	if m.from, err = o.file(a.WritePaths, m.fromName); err != nil {
		return move{}, err
	}
	// Moving a file somewhere readable would read it by another route.
	folder := a.WritePaths[slices.Index(fsguard.RootNames(a.WritePaths), strings.SplitN(m.fromName, "/", 2)[0])]
	if !slices.Contains(a.AllowedPaths, folder) {
		m.from.close()
		return move{}, errors.New("move_file only moves files out of folders this agent may also read")
	}
	if m.to, err = o.at(a.WritePaths, m.toName); err != nil {
		m.from.close()
		return move{}, err
	}
	if m.to.info != nil {
		m.close()
		return move{}, errors.New("something with the new name already exists")
	}
	return m, nil
}

func (o organizer) previewMove(a agent.Agent, args toolkit.Args) (string, string, error) {
	m, err := o.move(a, args)
	if err != nil {
		return "", "", err
	}
	defer m.close()
	return fmt.Sprintf("Move file %s (%d bytes)\nto %s", m.fromName, m.from.info.Size(), m.toName),
		identity(m.from.info), nil
}

func (o organizer) moveFile(ctx context.Context, a agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
	m, err := o.move(a, args)
	if err != nil {
		return "", err
	}
	defer m.close()
	if c.Precondition != identity(m.from.info) {
		return "", errors.New("the file changed after you were asked; nothing was moved")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// RENAME_EXCL fails, rather than replaces, if the new name was taken since.
	switch err := unix.RenameatxNp(m.from.fd(), m.from.name, m.to.fd(), m.to.name, unix.RENAME_EXCL); {
	case errors.Is(err, unix.EEXIST):
		return "", errors.New("something with the new name already exists")
	case errors.Is(err, unix.EXDEV):
		return "", errors.New("files cannot be moved between disks; nothing was moved")
	case err != nil:
		return "", errors.New("the file could not be moved")
	}
	return "moved " + m.fromName + " to " + m.toName, nil
}

// ---- trash_file

func (o organizer) previewTrash(a agent.Agent, args toolkit.Args) (string, string, error) {
	request, _ := args["path"].(string)
	p, err := o.file(a.WritePaths, request)
	if err != nil {
		return "", "", err
	}
	defer p.close()
	return fmt.Sprintf("Move to the Trash: %s (%d bytes)", request, p.info.Size()), identity(p.info), nil
}

func (o organizer) trashFile(ctx context.Context, a agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
	request, _ := args["path"].(string)
	p, err := o.file(a.WritePaths, request)
	if err != nil {
		return "", err
	}
	defer p.close()
	if c.Precondition != identity(p.info) {
		return "", errors.New("the file changed after you were asked; nothing was removed")
	}
	// The Trash is named by path and never opened: macOS lets a program move
	// files into it but not look inside.
	if !filepath.IsAbs(o.trash.Dir) {
		return "", errors.New("the Trash is not available; nothing was removed")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	extension := path.Ext(p.name)
	stem := strings.TrimSuffix(p.name, extension)
	name := p.name
	// Like Finder, a taken name gets a number.
	for n := 2; n <= maxTrashNames; n++ {
		err = unix.RenameatxNp(p.fd(), p.name, unix.AT_FDCWD, filepath.Join(o.trash.Dir, name), unix.RENAME_EXCL)
		if !errors.Is(err, unix.EEXIST) {
			break
		}
		name = fmt.Sprintf("%s %d%s", stem, n, extension)
	}
	switch {
	case errors.Is(err, unix.EXDEV):
		return "", errors.New("that file is on another disk, so it cannot go to the Trash; nothing was removed")
	case errors.Is(err, unix.EPERM), errors.Is(err, unix.EACCES):
		return "", errors.New("macOS did not allow the move to the Trash; nothing was removed")
	case err != nil:
		return "", errors.New("the file could not be moved to the Trash; nothing was removed")
	}
	return "moved " + request + " to the Trash", nil
}

// Observe reports what is there now, to help a person reconcile an unknown
// outcome. It returns "" for tools of other kinds.
func Observe(guard *fsguard.Guard, a agent.Agent, tool string, args toolkit.Args) string {
	o := organizer{guard: guard}
	there := func(argument string) string {
		request, _ := args[argument].(string)
		p, err := o.at(a.WritePaths, request)
		if err != nil {
			return request + " cannot be inspected"
		}
		defer p.close()
		if p.info == nil {
			return request + " does not exist"
		}
		return request + " exists"
	}
	switch tool {
	case "make_folder", "trash_file":
		return there("path")
	case "move_file":
		return there("from") + "; " + there("to")
	}
	return ""
}
