package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Step 2 of v0.3: a three-step run survives a daemon kill without repeating a
// step.
func TestWorkflowSurvivesDaemonKill(t *testing.T) {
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
	start := func() *exec.Cmd {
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
		return daemon
	}
	cli := func(args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(bin, "aether"), args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) string {
		out, err := cli(args...)
		if err != nil {
			t.Fatalf("aether %v: %v\n%s", args, err, out)
		}
		return out
	}

	first := start()
	must("agent", "create", "-name", "quick", "-model", "fake:echo")
	must("agent", "create", "-name", "slow", "-model", "fake:sleep-3s")
	file := filepath.Join(t.TempDir(), "flow.json")
	flow := `{"name":"three","steps":[
	  {"id":"a","type":"agent","agent":"quick","input":"A {{input}}"},
	  {"id":"b","type":"agent","agent":"slow","input":"B {{steps.a.output}}"},
	  {"id":"c","type":"agent","agent":"quick","input":"C {{steps.b.output}}"}]}`
	if err := os.WriteFile(file, []byte(flow), 0o600); err != nil {
		t.Fatal(err)
	}
	must("workflow", "add", file)
	go cli("workflow", "run", "three", "go")

	waitFor(t, "the second step to be in flight", func() bool {
		return strings.Contains(must("execution", "list"), "WAITING_FOR_MODEL")
	})
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	first.Wait()
	start()

	var list string
	waitFor(t, "all three steps", func() bool {
		list = must("execution", "list")
		return strings.Count(list, "COMPLETED") == 3
	})
	if n := strings.Count(list, "exec_"); n != 3 {
		t.Fatalf("%d executions for 3 steps:\n%s", n, list)
	}
	// The list shows each input's first line; the last carries every step.
	if !strings.Contains(list, "C echo: B echo: A go") {
		t.Fatalf("outputs were not passed on:\n%s", list)
	}
}
