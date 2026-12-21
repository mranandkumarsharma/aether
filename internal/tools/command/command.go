// Package command implements run_command.
package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/sandbox"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
)

const commandTimeout = 2 * time.Minute

// tail keeps the end of a command's output, where failures are reported.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if over := len(t.data) - (toolkit.MaxOutput - 256); over > 0 {
		t.data = append(t.data[:0], t.data[over:]...)
	}
	return len(p), nil
}

func findCommand(a agent.Agent, args toolkit.Args) (agent.Command, error) {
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

const (
	maxCommands = 10
	maxArgv     = 30
)

var commandName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)

// Prepare validates an agent's commands and the folder they run in.
func Prepare(guard *fsguard.Guard, a *agent.Agent) error {
	o := &a.Options
	if len(o.Commands) > maxCommands {
		return fmt.Errorf("at most %d commands", maxCommands)
	}
	var names []string
	for _, c := range o.Commands {
		switch {
		case !commandName.MatchString(c.Name) || slices.Contains(names, c.Name):
			return fmt.Errorf("command name %q is invalid or repeated", c.Name)
		case len(c.Argv) == 0 || len(c.Argv) > maxArgv || !fsguard.IsFile(c.Argv[0]):
			return fmt.Errorf("command %q must start with the absolute path of a program", c.Name)
		case strings.ContainsFunc(strings.Join(c.Argv, " "), toolkit.Hidden):
			return fmt.Errorf("command %q contains characters that are not allowed", c.Name)
		}
		names = append(names, c.Name)
	}
	if len(o.Commands) == 0 || o.CommandDir == "" {
		return errors.New("run_command needs both commands and a command folder")
	}
	dirs, err := guard.AllowedRoots([]string{o.CommandDir})
	if err != nil {
		return err
	}
	o.CommandDir = dirs[0]
	return nil
}

// CodeDirs are the folders whose contents the agent's commands run.
func CodeDirs(a agent.Agent) []string {
	if a.Options.CommandDir == "" {
		return nil
	}
	out := []string{a.Options.CommandDir}
	for _, c := range a.Options.Commands {
		out = append(out, fsguard.ProgramDirs(c.Argv, a.Options.CommandDir)...)
	}
	return out
}

type runner struct{ guard *fsguard.Guard }

// Tools returns run_command, which runs only commands the user wrote. The model
// chooses a name; it cannot supply or change an argument, and no shell is used.
func Tools(guard *fsguard.Guard) []toolkit.Tool {
	return []toolkit.Tool{runner{guard}.tool()}
}

func (r runner) tool() toolkit.Tool {
	return toolkit.Tool{
		Name: "run_command", Version: "1", Needs: toolkit.NeedsCommands,
		Context: func(a agent.Agent) string {
			var names []string
			for _, c := range a.Options.Commands {
				names = append(names, c.Name)
			}
			return " Commands: " + strings.Join(names, ", ") + "."
		},
		Description: "Run one of the user's prepared commands, such as tests. It runs in a sandbox: it can change files only in its folder and reach no other computer.",
		Params:      []toolkit.Param{{Name: "name", Kind: "string", Required: true}},
		Timeout:     commandTimeout, MaxOutput: toolkit.MaxOutput,
		Preview: func(a agent.Agent, args toolkit.Args) (string, string, error) {
			c, err := findCommand(a, args)
			if err != nil {
				return "", "", err
			}
			return fmt.Sprintf("Run command %q in %s:\n%s", c.Name, a.Options.CommandDir, strings.Join(c.Argv, " ")),
				toolkit.Hash([]byte(describe(c, a.Options.CommandDir))), nil
		},
		Run: r.runCommand,
	}
}

func (r runner) runCommand(ctx context.Context, a agent.Agent, args toolkit.Args, call execution.Call) (string, error) {
	c, err := findCommand(a, args)
	if err != nil {
		return "", err
	}
	dir := a.Options.CommandDir
	if call.Precondition != toolkit.Hash([]byte(describe(c, dir))) {
		return "", errors.New("the approval does not match this command")
	}
	if resolved, err := fsguard.ResolveDir(dir); err != nil || resolved != dir || r.guard.Exposes(dir) {
		return "", errors.New("the command folder is no longer available")
	}

	// Whatever the program does, it stays within the sandbox.
	policy, err := sandbox.For(r.guard.Protected(), sandbox.Loopback, dir)
	if err != nil {
		return "", errors.New("the command sandbox could not be prepared")
	}
	argv, err := policy.Wrap(c.Argv)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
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
