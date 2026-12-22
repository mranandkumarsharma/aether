package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A rule lets a routine call run without asking; sending mail may not have
// one; and a rule removed asks again.
func TestARuleLetsARoutineCallRun(t *testing.T) {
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
	defer func() {
		daemon.Process.Kill()
		daemon.Wait()
	}()
	waitFor(t, "daemon health", func() bool { return healthy(addr) })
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
	must("agent", "create", "-name", "notetaker", "-model", "fake:call-notes_add", "-tools", "notes_add")
	if out, err := cli("rule", "add", "mail_send"); err == nil || !strings.Contains(out, "asks every time") {
		t.Fatalf("a rule for mail_send: %v %s", err, out)
	}
	if out, err := cli("rule", "add", "notes_add", "-agent", "someone"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	// A rule for another agent does not cover this one: it asks.
	go cli("run", "notetaker", `{"title":"one","body":"x"}`)
	waitFor(t, "a question", func() bool { return strings.Contains(must("execution", "list"), "WAITING_FOR_APPROVAL") })

	made := must("rule", "add", "notes_add", "-agent", "notetaker")
	id := regexp.MustCompile(`rule_\w+`).FindString(made)
	if out := must("run", "notetaker", `{"title":"two","body":"x"}`); !strings.Contains(out, "Made the note") && !strings.Contains(out, "test: would run") {
		t.Fatalf("with a rule: %s", out)
	}
	if out := must("rule", "list"); !strings.Contains(out, id+"  notes_add for notetaker") || !strings.Contains(out, "used 1 times") {
		t.Fatalf("list: %s", out)
	}
	must("rule", "remove", id)
	go cli("run", "notetaker", `{"title":"three","body":"x"}`)
	waitFor(t, "a second question", func() bool { return strings.Count(must("execution", "list"), "WAITING_FOR_APPROVAL") == 2 })
}
