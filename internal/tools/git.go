package tools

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
)

var commitID = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

// hiddenFiles keeps committed files such as .env out of what git shows, the
// same files the file tools refuse.
var hiddenFiles = []string{".", ":(exclude,glob)**/.*", ":(exclude,glob)**/.*/**"}

func (r *Runtime) gitTools() []tool {
	return []tool{
		{
			name: "git_log", version: "1", readOnly: true, needs: needsRead,
			description: "List recent commits of a repository.",
			params: []param{
				{name: "path", kind: "string", required: true, description: "The repository's folder name."},
				{name: "limit", kind: "integer", description: "How many commits, up to 50."},
			},
			timeout: 20 * time.Second, maxOutput: maxToolOutput, run: r.gitLog,
		},
		{
			name: "git_show", version: "1", readOnly: true, needs: needsRead,
			description: "Show what one commit changed.",
			params: []param{
				{name: "path", kind: "string", required: true, description: "The repository's folder name."},
				{name: "commit", kind: "string", required: true, description: "A commit ID from git_log."},
			},
			timeout: 20 * time.Second, maxOutput: maxToolOutput, run: r.gitShow,
		},
	}
}

// git runs a read-only command on committed history. A repository's own
// settings can name programs to run, so those are switched off.
func (r *Runtime) git(ctx context.Context, a agent.Agent, args arguments, command ...string) (string, error) {
	name, _ := args["path"].(string)
	name = strings.TrimSuffix(name, "/")
	n := slices.Index(rootNames(a.AllowedPaths), name)
	if n < 0 {
		return "", fmt.Errorf("path must be one of: %s", strings.Join(rootNames(a.AllowedPaths), ", "))
	}
	dir := a.AllowedPaths[n]
	// Only a repository rooted at the allowed folder: one further up would
	// reveal files outside it.
	gitDir := filepath.Join(dir, ".git")
	if info, err := os.Lstat(gitDir); err != nil || !info.IsDir() {
		return "", errors.New("that folder is not a git repository")
	}
	if resolved, err := resolveDir(dir); err != nil || resolved != dir || r.exposesData(dir) {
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
	data, readErr := io.ReadAll(io.LimitReader(out, maxToolOutput+1))
	truncated := len(data) > maxToolOutput
	if truncated {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil || (waitErr != nil && !truncated) {
		return "", errors.New("git could not read that; check the commit ID")
	}
	text := strings.ToValidUTF8(string(data), "")
	if truncated {
		text = truncateString(text, maxToolOutput-64) + "\n[output cut off]"
	}
	if strings.TrimSpace(text) == "" {
		return "[nothing to show]", nil
	}
	return text, nil
}

func truncateString(s string, n int) string { return truncate(s, n) }

func (r *Runtime) gitLog(ctx context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	limit, _ := args["limit"].(int64)
	if limit < 1 || limit > 50 {
		limit = 20
	}
	return r.git(ctx, a, args, "log", "--max-count="+strconv.FormatInt(limit, 10),
		"--date=short", "--format=%h %ad %an: %s")
}

func (r *Runtime) gitShow(ctx context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	commit, _ := args["commit"].(string)
	// Only an ID, so the value can never be read as an option.
	if !commitID.MatchString(commit) {
		return "", errors.New("commit must be a commit ID")
	}
	command := []string{"show", "--no-ext-diff", "--no-textconv", "--date=short",
		"--format=%h %ad %an%n%B", "--stat", "--patch",
		// ^{commit} refuses the ID of a file or tree, which would show it whole.
		commit + "^{commit}", "--"}
	return r.git(ctx, a, args, append(command, hiddenFiles...)...)
}
