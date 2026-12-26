package code

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

func call(t *testing.T, a agent.Agent, program, input string) (string, error) {
	t.Helper()
	if _, err := python(); err != nil {
		t.Skip(err)
	}
	protected, _ := filepath.EvalSymlinks(t.TempDir())
	tool := Tools(protected)[0]
	return tool.Run(context.Background(), a, toolkit.Args{"code": program, "input": input}, execution.Call{})
}

func TestCodeComputesFromItsInput(t *testing.T) {
	out, err := call(t, agent.Agent{}, "import sys\nprint(sum(int(x) for x in sys.stdin.read().split()))", "1 2 3\n4")
	if err != nil || out != "10\n" {
		t.Fatalf("out = %q, %v", out, err)
	}
	if _, err := call(t, agent.Agent{}, "raise SystemExit('bad input')", ""); err == nil || !strings.Contains(err.Error(), "bad input") {
		t.Errorf("a failing program: %v", err)
	}
	out, err = call(t, agent.Agent{}, "print('x' * 200000)", "")
	if err != nil || !strings.HasSuffix(out, "[output cut]") || len(out) > maxOutput+20 {
		t.Errorf("long output: %d bytes, %v", len(out), err)
	}
}

// A program names files as the agent's other tools do. It still cannot change
// them, or get out of the folder through a name.
func TestCodeOpensFilesByTheNamesOtherToolsUse(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(home, ".aether-code-test-names-")
	if err != nil {
		t.Skip("cannot make a folder in the home folder:", err)
	}
	defer os.RemoveAll(base)
	docs := filepath.Join(base, "docs")
	if err := os.MkdirAll(filepath.Join(docs, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(docs, "logs", "a.log")
	os.WriteFile(log, []byte("E42\nok\nE42\n"), 0o600)
	os.WriteFile(filepath.Join(base, "secret.txt"), []byte("may not"), 0o600)
	a := agent.Agent{AllowedPaths: []string{docs}}

	out, err := call(t, a, `print(open("docs/logs/a.log").read().count("E42"))`, "")
	if err != nil || out != "2\n" {
		t.Errorf("out = %q, %v", out, err)
	}
	for _, program := range []string{
		`open("docs/logs/a.log", "w").write("x")`, `open("docs/new.txt", "w").write("x")`,
		`print(open("docs/../secret.txt").read())`, `import os; os.remove("docs/logs/a.log")`,
	} {
		if out, err := call(t, a, program, ""); err == nil {
			t.Errorf("%s: allowed, %q", program, out)
		}
	}
	if data, err := os.ReadFile(log); err != nil || string(data) != "E42\nok\nE42\n" {
		t.Errorf("the file is now %q, %v", data, err)
	}
	if entries, _ := os.ReadDir(docs); len(entries) != 1 {
		t.Errorf("the folder now holds %d entries", len(entries))
	}
	tool := Tools(t.TempDir())[0]
	if got := tool.Context(a); !strings.Contains(got, "docs") || strings.Contains(got, base) {
		t.Errorf("the model is told %q", got)
	}
	if got := tool.Context(agent.Agent{}); got != "" {
		t.Errorf("without folders the model is told %q", got)
	}
}

func TestCodeIsKeptToComputing(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	// A folder in the home folder that the agent may read, and one it may not.
	allowed, err := os.MkdirTemp(home, ".aether-code-test-allowed-")
	if err != nil {
		t.Skip("cannot make a folder in the home folder:", err)
	}
	defer os.RemoveAll(allowed)
	other, err := os.MkdirTemp(home, ".aether-code-test-other-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(other)
	os.WriteFile(filepath.Join(allowed, "a.txt"), []byte("may read"), 0o600)
	os.WriteFile(filepath.Join(other, "b.txt"), []byte("may not"), 0o600)
	a := agent.Agent{AllowedPaths: []string{allowed}}

	probe := `
import os, socket
def tryit(f):
    try:
        return str(f())
    except Exception as e:
        return type(e).__name__
print(tryit(lambda: open(os.path.join(` + "'" + allowed + "'" + `, "a.txt")).read()))
print(tryit(lambda: open(os.path.join(` + "'" + other + "'" + `, "b.txt")).read()))
print(tryit(lambda: open(os.path.join(` + "'" + allowed + "'" + `, "new.txt"), "w").write("x")))
print(tryit(lambda: socket.create_connection(("127.0.0.1", 9), timeout=2)))
`
	out, err := call(t, a, probe, "")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || lines[0] != "may read" || lines[1] != "PermissionError" || lines[2] != "PermissionError" || lines[3] != "PermissionError" {
		t.Errorf("probe = %q", lines)
	}
	if _, err := os.Stat(filepath.Join(allowed, "new.txt")); err == nil {
		t.Error("the program wrote a file")
	}
}

// A program may leave a child behind that holds its output open and is out of
// its process group. Its answer is still given at once.
func TestCodeDoesNotWaitForWhatItLeavesRunning(t *testing.T) {
	start := time.Now()
	out, err := call(t, agent.Agent{}, "import subprocess\nsubprocess.Popen(['/bin/sleep', '8'], start_new_session=True)\nprint('done')", "")
	if err != nil || out != "done\n" {
		t.Errorf("out = %q, %v", out, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("waited %s for the child", took)
	}
}
