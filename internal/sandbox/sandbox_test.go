package sandbox

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// run runs a shell line in the sandbox, in the first writable folder.
func run(t *testing.T, p Policy, line string) (string, error) {
	t.Helper()
	argv, err := p.Wrap([]string{"/bin/sh", "-c", line})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = p.Writable[0]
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
	p := Policy{Writable: []string{root + "/work", root + "/also"}, Tmp: root + "/tmp", Home: root + "/home", Protected: root + "/home/.aether"}
	for _, dir := range []string{root + "/work", root + "/also", p.Tmp, p.Home + "/.ssh", p.Protected, root + "/elsewhere"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(p.Protected+"/token", []byte("secret token"), 0o600)
	os.WriteFile(p.Home+"/.ssh/id_ed25519", []byte("private key"), 0o600)
	os.WriteFile(root+"/elsewhere/readme.txt", []byte("readable"), 0o600)

	// Its folders and the temporary folder are its to change.
	if out, err := run(t, p, "echo built > out.txt && echo scratch > "+p.Tmp+"/x && echo too > "+root+"/also/y && cat out.txt"); err != nil || out != "built\n" {
		t.Fatalf("writing in its folders: %q, %v", out, err)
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
	for _, secret := range []string{p.Protected + "/token", p.Home + "/.ssh/id_ed25519"} {
		if out, err := run(t, p, "cat "+secret); err == nil || strings.Contains(out, "secret token") || strings.Contains(out, "private key") {
			t.Errorf("a command read %s: %q", secret, out)
		}
	}
	if _, err := run(t, p, "echo x > "+p.Protected+"/planted"); err == nil {
		t.Error("a command wrote into Aether's data")
	}
}

func TestTheSandboxReachesOnlyThisMac(t *testing.T) {
	root := real(t, t.TempDir())
	p := Policy{Writable: []string{root}, Tmp: root, Home: root, Protected: root + "/aether"}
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
	// With Any, the sandbox does not refuse it. Whether the network answers
	// does not matter: only that the refusal is not the sandbox's.
	p.Network = Any
	if out, _ := run(t, p, "/usr/bin/nc -v -z -G 2 1.1.1.1 443"); strings.Contains(out, "not permitted") {
		t.Errorf("Any still refused: %q", out)
	}
}

func TestForFindsRealFolders(t *testing.T) {
	root := real(t, t.TempDir())
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	p, err := For(link, Loopback, link)
	if err != nil {
		t.Fatal(err)
	}
	if p.Protected != root || p.Writable[0] != root || !filepath.IsAbs(p.Home) || !filepath.IsAbs(p.Tmp) {
		t.Errorf("policy = %+v", p)
	}
	if _, err := (Policy{Writable: []string{"relative"}, Home: root, Tmp: root, Protected: root}).Wrap([]string{"/bin/true"}); err == nil {
		t.Error("a relative folder was taken")
	}
}

func TestHideHomeAndNoNetwork(t *testing.T) {
	root := real(t, t.TempDir())
	p := Policy{Writable: []string{root + "/work"}, Readable: []string{root + "/home/shared"}, Tmp: root + "/tmp",
		Home: root + "/home", Protected: root + "/aether", Network: None, HideHome: true}
	for _, dir := range []string{root + "/work", root + "/tmp", root + "/home/private", root + "/home/shared", p.Protected} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(root+"/home/private/notes.txt", []byte("private"), 0o600)
	os.WriteFile(root+"/home/shared/data.txt", []byte("shared"), 0o600)
	if out, err := run(t, p, "cat "+root+"/home/shared/data.txt"); err != nil || out != "shared" {
		t.Errorf("reading a readable folder: %q, %v", out, err)
	}
	if out, err := run(t, p, "cat "+root+"/home/private/notes.txt"); err == nil || !strings.Contains(out, "not permitted") {
		t.Errorf("read the rest of home: %q", out)
	}
	if out, err := run(t, p, "echo x > y && cat y"); err != nil || out != "x\n" {
		t.Errorf("its own folder: %q, %v", out, err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	if out, err := run(t, p, "/usr/bin/nc -v -z -G 2 127.0.0.1 "+port); err == nil || !strings.Contains(out, "not permitted") {
		t.Errorf("None reached loopback: %q, %v", out, err)
	}
}

// What a sandboxed program asks other programs to do for it is done outside
// the sandbox, so the ways of asking are closed too.
func TestNothingIsAskedOfProgramsOutside(t *testing.T) {
	for name, network := range map[string]Network{"loopback": Loopback, "any": Any, "none": None} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// A short path: a socket's may be at most 104 bytes.
			root, err := os.MkdirTemp("/private/tmp", "aether-sbx")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(root) })
			p := Policy{Writable: []string{root + "/work"}, Tmp: root + "/tmp", Home: root + "/home", Protected: root + "/aether", Network: network}
			outside, err := os.MkdirTemp(real(t, t.TempDir()), "outside")
			if err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{root + "/work/Probe.app/Contents/MacOS", p.Tmp, p.Home, p.Protected} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			// An app it opens would run outside. This one shows nothing.
			os.WriteFile(root+"/work/Probe.app/Contents/Info.plist", []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleExecutable</key><string>probe</string><key>CFBundleIdentifier</key><string>test.aether.probe</string>
<key>CFBundlePackageType</key><string>APPL</string><key>LSBackgroundOnly</key><true/></dict></plist>`), 0o600)
			os.WriteFile(root+"/work/Probe.app/Contents/MacOS/probe", []byte("#!/bin/sh\ntouch '"+outside+"/escaped'\n"), 0o700)
			if out, err := run(t, p, "/usr/bin/open -g -j Probe.app"); err == nil {
				t.Errorf("a program outside was started: %q", out)
			}

			// Settings steer programs that run outside, and another program writes them.
			domain := "test.aether.sandbox-" + strconv.Itoa(os.Getpid()) + name
			run(t, p, "/usr/bin/defaults write "+domain+" key value")
			if exec.Command("/usr/bin/defaults", "read", domain, "key").Run() == nil {
				t.Error("a setting outside was written")
				exec.Command("/usr/bin/defaults", "delete", domain).Run()
				if home, err := os.UserHomeDir(); err == nil {
					os.Remove(home + "/Library/Preferences/" + domain + ".plist")
				}
			}

			// A program listening on a socket file, such as an SSH agent.
			l, err := net.Listen("unix", p.Tmp+"/s")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			if out, err := run(t, p, "/usr/bin/nc -w 2 -U "+p.Tmp+"/s </dev/null"); err == nil {
				t.Errorf("a socket file was reached: %q", out)
			}

			// Other programs are not its to stop; its own are.
			other := exec.Command("/bin/sleep", "20")
			if err := other.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { other.Process.Kill(); other.Wait() }()
			if out, err := run(t, p, "kill "+strconv.Itoa(other.Process.Pid)); err == nil {
				t.Errorf("another program was stopped: %q", out)
			}
			if out, err := run(t, p, "/bin/sleep 20 & kill $! && echo stopped"); err != nil || !strings.Contains(out, "stopped") {
				t.Errorf("stopping its own child: %q, %v", out, err)
			}

			// Text written to a terminal can be typed into it.
			argv, err := p.Wrap([]string{"/bin/sh", "-c", "echo typed > /dev/tty"})
			if err != nil {
				t.Fatal(err)
			}
			out, _ := exec.Command("/usr/bin/script", append([]string{"-q", "/dev/null"}, argv...)...).CombinedOutput()
			if strings.Contains(string(out), "typed\r") || !strings.Contains(string(out), "not permitted") {
				t.Errorf("the terminal was written to: %q", out)
			}
			if _, err := os.Stat(outside + "/escaped"); err == nil {
				t.Error("a program outside the sandbox ran")
			}
		})
	}
}
