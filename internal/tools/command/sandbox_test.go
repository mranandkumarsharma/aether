package command

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// run runs a shell line in the sandbox, as a command would be run.
func run(t *testing.T, p places, line string) (string, error) {
	t.Helper()
	argv, err := sandboxed(p, []string{"/bin/sh", "-c", line})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = p.work
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func real(t *testing.T, dir string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestTheSandboxKeepsACommandToItsFolder(t *testing.T) {
	root := real(t, t.TempDir())
	p := places{work: root + "/work", tmp: root + "/tmp", home: root + "/home", aether: root + "/home/.aether"}
	for _, dir := range []string{p.work, p.tmp, p.home + "/.ssh", p.aether, root + "/elsewhere"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(p.aether+"/token", []byte("secret token"), 0o600)
	os.WriteFile(p.home+"/.ssh/id_ed25519", []byte("private key"), 0o600)
	os.WriteFile(root+"/elsewhere/readme.txt", []byte("readable"), 0o600)

	// Its own folder and the temporary folder are its to change.
	if out, err := run(t, p, "echo built > out.txt && echo scratch > "+p.tmp+"/x && cat out.txt"); err != nil || out != "built\n" {
		t.Fatalf("writing in its folder: %q, %v", out, err)
	}
	// Elsewhere it may read, but not write.
	if out, err := run(t, p, "cat "+root+"/elsewhere/readme.txt"); err != nil || out != "readable" {
		t.Errorf("reading elsewhere: %q, %v", out, err)
	}
	if _, err := run(t, p, "echo changed > "+root+"/elsewhere/readme.txt"); err == nil {
		t.Error("a command wrote outside its folder")
	}
	if b, _ := os.ReadFile(root + "/elsewhere/readme.txt"); string(b) != "readable" {
		t.Errorf("the file outside was changed: %q", b)
	}
	// Aether's data and the user's keys are out of reach, even to read.
	for _, secret := range []string{p.aether + "/token", p.home + "/.ssh/id_ed25519"} {
		if out, err := run(t, p, "cat "+secret); err == nil || strings.Contains(out, "secret token") || strings.Contains(out, "private key") {
			t.Errorf("a command read %s: %q", secret, out)
		}
	}
	if _, err := run(t, p, "echo x > "+p.aether+"/planted"); err == nil {
		t.Error("a command wrote into Aether's data")
	}
}

func TestTheSandboxReachesOnlyThisMac(t *testing.T) {
	root := real(t, t.TempDir())
	p := places{work: root, tmp: root, home: root, aether: root + "/aether"}
	// A test may start and reach a server of its own on the loopback address.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	if out, err := run(t, p, "/usr/bin/nc -z -G 3 127.0.0.1 "+strconv.Itoa(port)); err != nil {
		t.Errorf("reaching a local server: %q, %v", out, err)
	}
	// Another computer is refused at once, whether or not it could be reached.
	out, err := run(t, p, "/usr/bin/nc -v -z -G 3 1.1.1.1 443")
	if err == nil || !strings.Contains(out, "not permitted") {
		t.Errorf("reaching another computer: %q, %v", out, err)
	}
}
