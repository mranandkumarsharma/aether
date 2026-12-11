// Package git implements git_log and git_show, without running repository settings.
package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
)

var commitID = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

// hiddenFiles keeps committed files such as .env out of what git shows, the
// same files the file tools refuse.
var hiddenFiles = []string{".", ":(exclude,glob)**/.*", ":(exclude,glob)**/.*/**"}

type history struct{ guard *fsguard.Guard }

// Tools returns the tools that read committed history in allowed folders.
func Tools(guard *fsguard.Guard) []toolkit.Tool {
	h := history{guard}
	tools := []toolkit.Tool{
		{
			Name: "git_log", Version: "1", ReadOnly: true, Needs: toolkit.NeedsRead,
			Description: "List recent commits of a repository.",
			Params: []toolkit.Param{
				{Name: "path", Kind: "string", Required: true, Description: "The repository's folder name."},
				{Name: "limit", Kind: "integer", Description: "How many commits, up to 50."},
			},
			Timeout: 20 * time.Second, MaxOutput: toolkit.MaxOutput, Run: h.gitLog,
		},
		{
			Name: "git_show", Version: "1", ReadOnly: true, Needs: toolkit.NeedsRead,
			Description: "Show what one commit changed.",
			Params: []toolkit.Param{
				{Name: "path", Kind: "string", Required: true, Description: "The repository's folder name."},
				{Name: "commit", Kind: "string", Required: true, Description: "A commit ID from git_log."},
			},
			Timeout: 20 * time.Second, MaxOutput: toolkit.MaxOutput, Run: h.gitShow,
		},
	}
	for i := range tools {
		tools[i].Context = func(a agent.Agent) string { return fsguard.FolderList(a.AllowedPaths) }
	}
	return tools
}

// git runs a read-only command on committed history. A repository's own
// settings can name programs to run, so those are switched off.
func (h history) git(ctx context.Context, a agent.Agent, args toolkit.Args, command ...string) (string, error) {
	name, _ := args["path"].(string)
	name = strings.TrimSuffix(name, "/")
	n := slices.Index(fsguard.RootNames(a.AllowedPaths), name)
	if n < 0 {
		return "", fmt.Errorf("path must be one of: %s", strings.Join(fsguard.RootNames(a.AllowedPaths), ", "))
	}
	dir := a.AllowedPaths[n]
	// Only a repository rooted at the allowed folder: one further up would
	// reveal files outside it.
	gitDir := filepath.Join(dir, ".git")
	if info, err := os.Lstat(gitDir); err != nil || !info.IsDir() {
		return "", errors.New("that folder is not a git repository")
	}
	if resolved, err := fsguard.ResolveDir(dir); err != nil || resolved != dir || h.guard.Exposes(dir) {
		return "", errors.New("that folder is no longer available")
	}
	path, err := exec.LookPath("git")
	if err != nil {
		return "", errors.New("git is not installed")
	}
	full := append([]string{
		"--no-pager", "--git-dir=" + gitDir, "--work-tree=" + dir,
		"-c", "protocol.allow=never", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "log.showSignature=false",
	}, command...)
	cmd := exec.CommandContext(ctx, path, full...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=/var/empty",
		// A partial clone must not run a transport to fetch missing objects.
		"GIT_NO_LAZY_FETCH=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0",
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", errors.New("git could not be started")
	}
	if err := cmd.Start(); err != nil {
		return "", errors.New("git could not be started")
	}
	data, readErr := io.ReadAll(io.LimitReader(out, toolkit.MaxOutput+1))
	truncated := len(data) > toolkit.MaxOutput
	if truncated {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil || (waitErr != nil && !truncated) {
		return "", errors.New("git could not read that; check the commit ID")
	}
	text := strings.ToValidUTF8(string(data), "")
	if truncated {
		text = toolkit.Truncate(text, toolkit.MaxOutput-64) + "\n[output cut off]"
	}
	if strings.TrimSpace(text) == "" {
		return "[nothing to show]", nil
	}
	return text, nil
}

func (h history) gitLog(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	limit, _ := args["limit"].(int64)
	if limit < 1 || limit > 50 {
		limit = 20
	}
	return h.git(ctx, a, args, "log", "--max-count="+strconv.FormatInt(limit, 10),
		"--date=short", "--format=%h %ad %an: %s")
}

func (h history) gitShow(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	commit, _ := args["commit"].(string)
	// Only an ID, so the value can never be read as an option.
	if !commitID.MatchString(commit) {
		return "", errors.New("commit must be a commit ID")
	}
	command := []string{"show", "--no-ext-diff", "--no-textconv", "--date=short",
		"--format=%h %ad %an%n%B", "--stat", "--patch",
		// ^{commit} refuses the ID of a file or tree, which would show it whole.
		commit + "^{commit}", "--"}
	return h.git(ctx, a, args, append(command, hiddenFiles...)...)
}
