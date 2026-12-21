// Package worker runs one Python tool call in its own supervised process. The
// protocol is documented in contracts/worker.md. It depends only on the
// standard library, and supports macOS.
//
// A separate process is not a sandbox: the tool can do whatever the user can.
package worker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"aether/internal/sandbox"
)

const (
	// ProtocolVersion is sent with every request.
	ProtocolVersion = 1
	maxReplyBytes   = 256 << 10
	// drainTime bounds reading what a killed worker had already written.
	drainTime = time.Second
)

// Script is the worker's entry point within the SDK directory.
func Script(sdkPath string) string { return filepath.Join(sdkPath, "aether", "_worker.py") }

type Request struct {
	Protocol     int            `json:"protocol"`
	InvocationID string         `json:"invocation_id"`
	Tool         string         `json:"tool"`
	Arguments    map[string]any `json:"arguments"`
	Module       string         `json:"module"`
	// ModuleHash is the registered SHA-256; the worker runs nothing else.
	ModuleHash string `json:"module_hash"`
	MaxOutput  int    `json:"max_output"`
	CPUSeconds int    `json:"cpu_seconds"`
	SDKPath    string `json:"sdk_path"`
}

type reply struct {
	Event   string `json:"event"`
	Outcome string `json:"outcome"`
	Output  string `json:"output"`
	Error   string `json:"error"`
}

// Error describes a failed call.
type Error struct {
	Message string
	// MayHaveRun is true if the function started and may have had effects.
	MayHaveRun bool
}

func (e *Error) Error() string { return e.Message }

// environment is what a tool process inherits. The daemon's own variables,
// which may hold provider keys, are not passed on.
func environment() []string {
	out := []string{"AETHER_IN_WORKER=1"}
	for _, name := range []string{"PATH", "HOME", "LANG", "LC_ALL", "TMPDIR"} {
		if v, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+v)
		}
	}
	return out
}

// Run starts a process, calls the function once, and kills the process and
// its children before returning. ctx bounds the whole call. The process runs
// inside policy's sandbox; only tests of this package pass none.
func Run(ctx context.Context, python string, req Request, policy *sandbox.Policy) (string, error) {
	notStarted := func(format string, args ...any) (string, error) {
		return "", &Error{Message: fmt.Sprintf(format, args...)}
	}
	req.Protocol = ProtocolVersion
	line, err := json.Marshal(req)
	if err != nil {
		return notStarted("the call could not be encoded")
	}
	if err := ctx.Err(); err != nil {
		return notStarted("the tool was not started: %v", err)
	}

	results, resultsWriter, err := os.Pipe()
	if err != nil {
		return notStarted("could not create a pipe for the tool process")
	}
	defer results.Close()

	// -I ignores PYTHON* variables and keeps the current and script folders
	// off the import path. -B writes no bytecode next to the user's code.
	argv := []string{python, "-I", "-B", Script(req.SDKPath)}
	if policy != nil {
		if argv, err = policy.Wrap(argv); err != nil {
			return notStarted("%v", err)
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = environment()
	cmd.Dir = filepath.Dir(req.Module)
	// The result channel is descriptor 3, so printing cannot corrupt it.
	cmd.ExtraFiles = []*os.File{resultsWriter}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Held open while the daemon lives; the worker exits when it closes.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		resultsWriter.Close()
		return notStarted("could not create a pipe for the tool process")
	}
	err = cmd.Start()
	resultsWriter.Close()
	if err != nil {
		return notStarted("could not start Python for this tool")
	}
	kill := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	defer func() {
		kill() // The group may hold children the function started.
		stdin.Close()
		_ = cmd.Wait()
	}()

	done := make(chan struct{})
	var started bool
	var final *reply
	go func() {
		defer close(done)
		reader := bufio.NewReader(io.LimitReader(results, maxReplyBytes))
		for final == nil {
			data, err := reader.ReadBytes('\n')
			var r reply
			if err == nil && json.Unmarshal(data, &r) == nil {
				if r.Event == "started" {
					started = true
				} else if r.Outcome != "" {
					final = &r
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// A worker that exits early surfaces as a missing reply.
	go func() { _, _ = stdin.Write(append(line, '\n')) }()

	select {
	case <-done:
	case <-ctx.Done():
		kill()
		_ = results.SetReadDeadline(time.Now().Add(drainTime))
		<-done
	}

	switch {
	case final != nil && final.Outcome == "ok":
		return final.Output, nil
	case final != nil && final.Outcome == "failed":
		// The tool reports that nothing happened.
		return "", &Error{Message: final.Error}
	case final != nil:
		return "", &Error{Message: final.Error, MayHaveRun: started}
	case ctx.Err() != nil:
		return "", &Error{Message: "the tool ran out of time and was stopped", MayHaveRun: started}
	default:
		return "", &Error{Message: "the tool process exited without a result", MayHaveRun: started}
	}
}
