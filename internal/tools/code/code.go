// Package code runs a short Python program, as a workflow's code step does.
//
// The program runs in a sandbox that keeps it to computing: it reaches no
// computer at all, writes only in a folder made for the call and thrown away
// after, and in the home folder reads only the folders its agent may read.
// Aether's data and stored credentials are out of reach, as for every
// sandboxed program. It gets its input on stdin and answers on stdout.
package code

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/sandbox"
	"aether/internal/tools/toolkit"
)

// Name is the tool's name. Only admins' agents may have it.
const Name = "run_python"

const (
	timeout   = 30 * time.Second
	maxCode   = 64 << 10
	maxInput  = 256 << 10
	maxOutput = 64 << 10
)

// interpreters are tried in order. /usr/bin/python3 comes last: without the
// command line tools it asks to install them instead of running.
var interpreters = []string{"/opt/homebrew/bin/python3", "/usr/local/bin/python3", "/usr/bin/python3"}

func python() (string, error) {
	for _, p := range interpreters {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("no Python 3 was found; install it, such as with brew install python")
}

// Tools returns run_python, with Aether's data folder in protected.
func Tools(protected string) []toolkit.Tool {
	return []toolkit.Tool{{
		Name: Name, Version: "1", ReadOnly: true, Quiet: true,
		Description: "Run a short Python 3 program to work something out, such as reshaping text or adding up numbers. " +
			"It gets `input` on stdin and its answer is what it prints. It has no network, cannot change any file, " +
			"and may read only the folders this agent may read. At most 30 seconds.",
		Params: []toolkit.Param{
			{Name: "code", Kind: "string", Required: true, Description: "The Python 3 program."},
			{Name: "input", Kind: "string", Description: "Text given to it on stdin."},
		},
		Context: func(a agent.Agent) string {
			if len(a.AllowedPaths) == 0 {
				return ""
			}
			names := make([]string, len(a.AllowedPaths))
			for i, folder := range a.AllowedPaths {
				names[i] = filepath.Base(folder)
			}
			return " It opens files by the names the other tools use, such as open(\"" + names[0] +
				"/notes.txt\"). Available folders: " + strings.Join(names, ", ") + "."
		},
		Timeout: timeout + 5*time.Second, MaxOutput: maxOutput,
		Run: func(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
			program, _ := args["code"].(string)
			input, _ := args["input"].(string)
			if strings.TrimSpace(program) == "" {
				return "", errors.New("code is empty")
			}
			if len(program) > maxCode || len(input) > maxInput {
				return "", fmt.Errorf("code is limited to %d KiB and input to %d KiB", maxCode>>10, maxInput>>10)
			}
			return run(ctx, protected, a.AllowedPaths, program, input)
		},
	}}
}

func run(ctx context.Context, protected string, readable []string, program, input string) (string, error) {
	interpreter, err := python()
	if err != nil {
		return "", err
	}
	work, err := os.MkdirTemp("", "aether-code-")
	if err != nil {
		return "", errors.New("could not make a folder for the program")
	}
	defer os.RemoveAll(work)
	if err := os.WriteFile(filepath.Join(work, "main.py"), []byte(program), 0o600); err != nil {
		return "", errors.New("could not write the program")
	}
	// The other tools name files from the folder's own name, such as
	// docs/a.txt, and so may the program. The links give it nothing more: the
	// sandbox looks at where they lead.
	for _, folder := range readable {
		if err := os.Symlink(folder, filepath.Join(work, filepath.Base(folder))); err != nil && !errors.Is(err, os.ErrExist) {
			return "", errors.New("could not prepare the program's folder")
		}
	}
	// It may read the Python it runs on, wherever that is installed.
	prefix := filepath.Dir(filepath.Dir(interpreter))
	if real, err := filepath.EvalSymlinks(interpreter); err == nil {
		prefix = filepath.Dir(filepath.Dir(real))
	}
	policy, err := sandbox.For(protected, sandbox.None, work)
	if err != nil {
		return "", errors.New("the sandbox could not be prepared")
	}
	policy.HideHome = true
	policy.Readable = append(append([]string{}, readable...), prefix)
	argv, err := policy.Wrap([]string{interpreter, "-I", "-B", "main.py"})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = work
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME"), "TMPDIR=" + work, "LANG=en_US.UTF-8", "PYTHONIOENCODING=utf-8"}
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr capped
	stdout.max, stderr.max = maxOutput, 4<<10
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A child it leaves running may hold its output open.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return "", errors.New("could not start Python")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return "", fmt.Errorf("the program ran longer than %s and was stopped", timeout)
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", fmt.Errorf("the program failed: %s", strings.TrimSpace(stderr.String()))
	}
	if stdout.cut {
		return stdout.String() + "\n[output cut]", nil
	}
	return stdout.String(), nil
}

// capped keeps the first max bytes written to it. It has no ReadFrom, so
// that every byte passes through Write.
type capped struct {
	buf bytes.Buffer
	max int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room < len(p) {
		c.cut = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *capped) String() string { return c.buf.String() }
