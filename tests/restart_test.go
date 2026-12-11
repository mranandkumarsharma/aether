// Package tests holds end-to-end tests that run the real binaries.
package tests

import (
	"bufio"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// shortHome returns a data directory whose socket path macOS accepts.
func shortHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ae-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func healthy(addr string) bool {
	res, err := http.Get("http://" + addr + "/v1/health")
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusOK
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Step 1 acceptance: a run survives killing and restarting the daemon.
func TestRunSurvivesDaemonKill(t *testing.T) {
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
	cli := func(args ...string) string {
		cmd := exec.Command(filepath.Join(bin, "aether"), args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("aether %v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	first := start()

	// A second daemon on the same data would recover live executions.
	second := exec.Command(filepath.Join(bin, "aetherd"))
	second.Env = append(env, "AETHER_ADDR="+freeAddr(t))
	if out, err := second.CombinedOutput(); err == nil || !strings.Contains(string(out), "another daemon") {
		t.Fatalf("second daemon: err = %v\n%s", err, out)
	}

	cli("agent", "create", "-name", "slow", "-model", "fake:sleep-2s")
	run := exec.Command(filepath.Join(bin, "aether"), "run", "slow", "survive this")
	run.Env = env
	stderr, err := run.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}

	// Kill only once the model request is in flight.
	// The client's first line is "execution <id>".
	line, err := bufio.NewReader(stderr).ReadString('\n')
	fields := strings.Fields(line)
	if err != nil || len(fields) != 2 {
		t.Fatalf("client output %q: %v", line, err)
	}
	id := fields[1]
	waitFor(t, "model request", func() bool {
		return strings.Contains(cli("execution", "inspect", id), "WAITING_FOR_MODEL")
	})
	if err := first.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	first.Wait()
	if err := run.Wait(); err == nil {
		t.Fatal("the waiting client should report that the daemon went away")
	}

	start()
	var out string
	waitFor(t, "completion", func() bool {
		out = cli("execution", "inspect", id)
		return strings.Contains(out, "COMPLETED")
	})
	for _, want := range []string{"echo: survive this", "execution.recovered"} {
		if !strings.Contains(out, want) {
			t.Errorf("inspect output lacks %q:\n%s", want, out)
		}
	}
}
