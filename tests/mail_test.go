package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/imap/imaptest"
)

// An agent finds a mail by its sender and reads it, from a stand-in mail server,
// and the mail is as unread as before.
func TestAnAgentReadsMail(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binaries")
	}
	now := time.Now()
	box := imaptest.New(t,
		imaptest.Text(101, now.Add(-90*24*time.Hour), "Isha Singh <isha@example.com>", "The offer", "Can we meet on Friday?"),
		imaptest.Text(102, now.Add(-time.Hour), "News <news@example.com>", "Today", "Nothing much."))
	box.AnyLogin = true
	bin := t.TempDir()
	build := exec.Command("go", "build", "-o", bin+string(os.PathSeparator), "./cmd/...")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	addr := freeAddr(t)
	env := append(os.Environ(), "AETHER_HOME="+shortHome(t), "AETHER_ADDR="+addr, "AETHER_TEST_MODELS=1", "AETHER_IMAP_ADDR="+box.Addr)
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
	must := func(args ...string) string {
		cmd := exec.Command(filepath.Join(bin, "aether"), args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("aether %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	must("agent", "create", "-name", "finder", "-model", "fake:call-mail_list", "-tools", "mail_list")
	must("agent", "create", "-name", "opener", "-model", "fake:call-mail_read", "-tools", "mail_read")
	if out := must("run", "finder", `{"from":"Isha Singh"}`); !strings.Contains(out, "#101") || !strings.Contains(out, "The offer (unread)") || strings.Contains(out, "#102") {
		t.Errorf("list: %s", out)
	}
	if out := must("run", "opener", `{"id":101}`); !strings.Contains(out, "Can we meet on Friday?") || !strings.Contains(out, "It is from outside") {
		t.Errorf("read: %s", out)
	}
	for _, c := range box.Commands() {
		if !strings.HasPrefix(c, "LOGIN") && c != "EXAMINE INBOX" && !strings.HasPrefix(c, "UID SEARCH ") && !strings.HasPrefix(c, "UID FETCH ") && c != "LOGOUT" {
			t.Errorf("the server was told %q", c)
		}
	}
}
