package tools

import (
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
)

const commandTimeout = 2 * time.Minute

// tail keeps the end of a command's output, where failures are reported.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if over := len(t.data) - (maxToolOutput - 256); over > 0 {
		t.data = append(t.data[:0], t.data[over:]...)
	}
	return len(p), nil
}

func findCommand(a agent.Agent, args arguments) (agent.Command, error) {
	name, _ := args["name"].(string)
	var names []string
	for _, c := range a.Options.Commands {
		if c.Name == name {
			return c, nil
		}
		names = append(names, c.Name)
	}
	return agent.Command{}, fmt.Errorf("name must be one of: %s", strings.Join(names, ", "))
}

// describe pins exactly what an approval allows.
func describe(c agent.Command, dir string) string {
	return fmt.Sprintf("%q in %s", c.Argv, dir)
}

// commandTool runs only commands the user wrote. The model chooses a name; it
// cannot supply or change any argument, and no shell is involved.
func (r *Runtime) commandTool() tool {
	return tool{
		name: "run_command", version: "1", needs: needsCommands,
		description: "Run one of the user's prepared commands, such as tests. The user must approve each run.",
		params:      []param{{name: "name", kind: "string", required: true, description: "Which command to run."}},
		timeout:     commandTimeout, maxOutput: maxToolOutput,
		preview: func(a agent.Agent, args arguments) (string, string, error) {
			c, err := findCommand(a, args)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("Run command %q in %s:\n%s", c.Name, a.Options.CommandDir, strings.Join(c.Argv, " ")),
				hash([]byte(describe(c, a.Options.CommandDir))), nil
		},
		run: r.runCommand,
	}
}

func (r *Runtime) runCommand(ctx context.Context, a agent.Agent, args arguments, call execution.Call) (string, error) {
	c, err := findCommand(a, args)
	if err != nil {
		return "", err
	}
	dir := a.Options.CommandDir
	if call.Precondition != hash([]byte(describe(c, dir))) {
		return "", errors.New("the approval does not match this command")
	}
	if resolved, err := resolveDir(dir); err != nil || resolved != dir || r.exposesData(dir) {
		return "", errors.New("the command folder is no longer available")
	}

	cmd := exec.Command(c.Argv[0], c.Argv[1:]...)
	cmd.Dir = dir
	// The daemon's own variables, which may hold keys, are not passed on.
	cmd.Env = []string{
		"PATH=" + filepath.Dir(c.Argv[0]) + ":" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.Getenv("TMPDIR"), "LANG=" + os.Getenv("LANG"),
	}
	var output tail
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return "", errors.New("the command could not be started")
	}
	kill := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		kill() // Stops anything it left running.
	case <-ctx.Done():
		kill()
		<-done
		return "", fmt.Errorf("%w: the command ran out of time and was stopped", execution.ErrOutcomeUnknown)
	}

	var exit *exec.ExitError
	status := 0
	switch {
	case errors.As(err, &exit):
		status = exit.ExitCode()
	case err != nil && !errors.Is(err, exec.ErrWaitDelay):
		return "", fmt.Errorf("%w: the command did not finish cleanly", execution.ErrOutcomeUnknown)
	}
	// A failing test run is a result, not a failure of the tool.
	return fmt.Sprintf("exit status %d\n%s", status, strings.ToValidUTF8(string(output.data), "")), nil
}
