package tests

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An evaluation grades real runs, and leaves nothing running or approved.
func TestEval(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binaries")
	}
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", bin+string(os.PathSeparator), "./cmd/...")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	addr := freeAddr(t)
	env := append(os.Environ(), "AETHER_HOME="+shortHome(t), "AETHER_ADDR="+addr, "AETHER_TEST_MODELS=1")
	daemon := exec.Command(filepath.Join(bin, "aetherd"))
	daemon.Env = env
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		daemon.Process.Kill()
		daemon.Wait()
	})
	waitFor(t, "daemon health", func() bool { return healthy(addr) })
	cli := func(args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(bin, "aether"), args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for name, model := range map[string]string{"echo": "fake:echo", "slow": "fake:sleep-20s"} {
		if out, err := cli("agent", "create", "-name", name, "-model", model); err != nil {
			t.Fatalf("create: %v\n%s", err, out)
		}
	}

	dir := t.TempDir()
	suite := filepath.Join(dir, "suite.json")
	write := func(text string) {
		if err := os.WriteFile(suite, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"cases":[{"name":"says it back","input":"heron","expect":{"contains":["HERON"]}},
		{"name":"wrong","input":"x","expect":{"contains":["otter"]}}]}`)
	report := filepath.Join(dir, "report.json")
	out, err := cli("eval", "-agent", "echo", "-repeat", "2", "-json", report, suite)
	if err == nil || !strings.Contains(out, "2/4") || !strings.Contains(out, "2 of 4 attempts failed") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	var results []map[string]any
	data, err := os.ReadFile(report)
	if err != nil || json.Unmarshal(data, &results) != nil || len(results) != 4 {
		t.Fatalf("report: %v %s", err, data)
	}
	if out, err := cli("eval", "-agent", "echo", "-json", report, suite); err == nil || !strings.Contains(out, "write report") {
		t.Fatalf("an existing report must not be replaced: %s", out)
	}

	write(`{"cases":[{"name":"too slow","input":"x","timeout_seconds":1,"expect":{"contains":["x"]}}]}`)
	if out, err := cli("eval", "-agent", "slow", suite); err == nil || !strings.Contains(out, "TIMEOUT") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if out, err := cli("execution", "list"); err != nil || strings.Contains(out, "RUNNING") {
		t.Fatalf("a timed-out run was left running:\n%s", out)
	}
	if out, err := cli("eval", "-agent", "nobody", suite); err == nil || !strings.Contains(out, "no agent named") {
		t.Fatalf("unknown agent: %s", out)
	}
}
