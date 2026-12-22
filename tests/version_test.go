package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The doctor says when the daemon running is not the build of the command
// line, such as after a rebuild without a restart.
func TestDoctorSeesAnOldDaemon(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binaries")
	}
	bin := t.TempDir()
	stamp := func(version, pkg string) {
		build := exec.Command("go", "build", "-ldflags", "-X aether/internal/config.Stamp="+version, "-o", bin+string(os.PathSeparator), pkg)
		build.Dir = ".."
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
	}
	stamp("1.0.0", "./cmd/aetherd")
	stamp("1.0.1", "./cmd/aether")
	addr := freeAddr(t)
	env := append(os.Environ(), "AETHER_HOME="+shortHome(t), "AETHER_ADDR="+addr, "AETHER_TEST_MODELS=1",
		"GROQ_API_KEY=gsk_not_real", "GEMINI_API_KEY=not-real")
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
	cli := func(args ...string) string {
		cmd := exec.Command(filepath.Join(bin, "aether"), args...)
		cmd.Env = env
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := cli("version"); out != "aether 1.0.1\naetherd (running) 1.0.0\n" {
		t.Errorf("version: %q", out)
	}
	if out := cli("doctor"); !strings.Contains(out, "FIX  The Aether running is 1.0.0, but this aether is 1.0.1") {
		t.Errorf("doctor:\n%s", out)
	}
	if out, err := exec.Command(filepath.Join(bin, "aetherd"), "-version").Output(); err != nil || string(out) != "aetherd 1.0.0\n" {
		t.Errorf("aetherd -version: %q %v", out, err)
	}
}
