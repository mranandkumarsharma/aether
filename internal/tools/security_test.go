package tools

// Regression tests for the findings of the security review.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"aether/internal/agent"
)

func TestApprovalShowsInvisibleText(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.base, "out")
	write(t, filepath.Join(dir, "f"), "x")
	a := e.agent(t, agent.Agent{Tools: []string{"remember", "write_file"}, WritePaths: []string{dir}})
	ctx := context.Background()
	for tool, args := range map[string]string{
		"remember":   `{"fact":"likes tabs\udb40\udc41"}`,
		"write_file": `{"path":"out/a.js","content":"// note\u2028run()"}`,
	} {
		summary, _, err := e.r.Preview(ctx, a, tool, args)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if !strings.Contains(summary, `\u{E0041}`) && !strings.Contains(summary, `\u{2028}`) {
			t.Errorf("%s hides characters: %q", tool, summary)
		}
	}
}

func TestEditNeedsReadAccess(t *testing.T) {
	e := newEnv(t)
	secret, other := filepath.Join(e.base, "secret"), filepath.Join(e.base, "other")
	write(t, filepath.Join(secret, "k"), "password=hunter2")
	write(t, filepath.Join(other, "f"), "x")
	alone := agent.Agent{Tools: []string{"edit_file"}, WritePaths: []string{secret}}
	if err := e.r.Prepare(&alone); err == nil {
		t.Fatal("edit_file was granted without read access")
	}
	a := e.agent(t, agent.Agent{Tools: []string{"read_file", "edit_file"}, AllowedPaths: []string{other}, WritePaths: []string{secret}})
	for _, guess := range []string{"password=h", "password=z"} {
		_, err := e.call(t, a, "edit_file", `{"path":"secret/k","old_text":"`+guess+`","new_text":"y"}`)
		if err == nil || !strings.Contains(err.Error(), "may also read") {
			t.Errorf("guess %q: %v", guess, err)
		}
	}
}

func TestScriptsACommandRunsAreProtected(t *testing.T) {
	e := newEnv(t)
	run, scripts, linked := filepath.Join(e.base, "run"), filepath.Join(e.base, "scripts"), filepath.Join(e.base, "linked")
	for _, f := range []string{filepath.Join(run, "f"), filepath.Join(scripts, "check.sh"), filepath.Join(linked, "tool.sh")} {
		write(t, f, "x")
	}
	link := filepath.Join(run, "tool")
	if err := os.Symlink(filepath.Join(linked, "tool.sh"), link); err != nil {
		t.Fatal(err)
	}
	for name, argv := range map[string][]string{
		"script argument": {"/bin/sh", filepath.Join(scripts, "check.sh")},
		"relative":        {"/bin/sh", "../scripts/check.sh"},
		"option value":    {"/bin/sh", "--rcfile=" + filepath.Join(scripts, "check.sh")},
		"linked program":  {link},
	} {
		a := e.agent(t, agent.Agent{Tools: []string{"run_command"}, Options: agent.Options{
			CommandDir: run, Commands: []agent.Command{{Name: "c", Argv: argv}}}})
		writable := scripts
		if name == "linked program" {
			writable = linked
		}
		if Overlaps([]string{writable}, CodeDirs(a)) == nil {
			t.Errorf("%s: its code is writable", name)
		}
	}
}

func TestGitShowRefusesFileIDs(t *testing.T) {
	e := newEnv(t)
	repo := filepath.Join(e.base, "repo")
	write(t, filepath.Join(repo, ".env"), "TOKEN=hidden-value\n")
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "add", "-A", "-f")
	runGit(t, repo, "commit", "-qm", "c")
	cmd := exec.Command("git", "rev-parse", "HEAD:.env")
	cmd.Dir = repo
	blob, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	a := e.agent(t, agent.Agent{Tools: []string{"git_show"}, AllowedPaths: []string{repo}})
	id := strings.TrimSpace(string(blob))
	for _, commit := range []string{id, id[:8]} {
		if out, err := e.call(t, a, "git_show", `{"path":"repo","commit":"`+commit+`"}`); err == nil {
			t.Errorf("showed a file by ID: %q", out)
		}
	}
}

func TestMemoryDoesNotReturnUnreviewedRuns(t *testing.T) {
	e := newEnv(t)
	a := e.agent(t, agent.Agent{Tools: []string{"recall", "recall_runs"}})
	for _, tool := range []string{"recall", "recall_runs"} {
		if out, err := e.call(t, a, tool, `{}`); err != nil || out != "[nothing found]" {
			t.Errorf("%s = %q, %v", tool, out, err)
		}
	}
}
