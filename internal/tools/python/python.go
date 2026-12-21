// Package python runs an agent's own Python functions in supervised workers.
package python

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/sandbox"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
	"aether/internal/worker"
)

const (
	maxWorkers        = 5
	maxCustomTools    = 20
	maxParams         = 20
	maxDescription    = 1 << 10
	maxModuleBytes    = 1 << 20
	maxTimeoutSeconds = 300
	// grace lets the worker be killed and drained before the runtime gives up.
	grace = 5 * time.Second
)

var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func moduleHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxModuleBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxModuleBytes {
		return "", errors.New("file is too large")
	}
	return toolkit.Hash(data), nil
}

// Prepare validates an agent's Python tools, pins their source, and adds them
// to its permitted tools. builtin reports names already taken.
func Prepare(guard *fsguard.Guard, a *agent.Agent, builtin func(name string) bool) error {
	if len(a.Custom) > maxCustomTools {
		return fmt.Errorf("at most %d Python tools", maxCustomTools)
	}
	seen := make(map[string]bool)
	for i := range a.Custom {
		c := &a.Custom[i]
		switch {
		case !identifier.MatchString(c.Name) || builtin(c.Name) || seen[c.Name]:
			return fmt.Errorf("tool name %q is invalid or already in use", c.Name)
		case c.Description == "" || len(c.Description) > maxDescription:
			return fmt.Errorf("tool %q needs a description of at most %d bytes", c.Name, maxDescription)
		case c.TimeoutSeconds < 1 || c.TimeoutSeconds > maxTimeoutSeconds:
			return fmt.Errorf("tool %q: timeout must be 1 to %d seconds", c.Name, maxTimeoutSeconds)
		case len(c.Params) > maxParams:
			return fmt.Errorf("tool %q has too many parameters", c.Name)
		case !fsguard.IsFile(c.Python):
			return fmt.Errorf("tool %q: python must be an absolute path to an interpreter", c.Name)
		case !filepath.IsAbs(c.SDKPath) || !fsguard.IsFile(worker.Script(c.SDKPath)):
			return fmt.Errorf("tool %q: sdk_path does not contain the Aether SDK", c.Name)
		case !fsguard.IsFile(c.Module) || filepath.Ext(c.Module) != ".py":
			return fmt.Errorf("tool %q: module must be an absolute path to a .py file", c.Name)
		}
		seen[c.Name] = true
		names := make(map[string]bool)
		for _, p := range c.Params {
			switch p.Type {
			case "string", "integer", "number", "boolean":
			default:
				return fmt.Errorf("tool %q: unsupported parameter type %q", c.Name, p.Type)
			}
			if !identifier.MatchString(p.Name) || names[p.Name] || len(p.Description) > maxDescription {
				return fmt.Errorf("tool %q has an invalid parameter", c.Name)
			}
			names[p.Name] = true
		}
		module, err := filepath.EvalSymlinks(c.Module)
		if err != nil || guard.Contains(module) {
			return fmt.Errorf("tool %q: module cannot be used", c.Name)
		}
		c.Module = module
		if c.ModuleHash, err = moduleHash(module); err != nil {
			return fmt.Errorf("tool %q: read module: %w", c.Name, err)
		}
		a.Tools = append(a.Tools, c.Name)
	}
	return nil
}

// CodeDirs are the folders whose contents run as an agent's Python tools.
func CodeDirs(a agent.Agent) []string {
	var out []string
	for _, c := range a.Custom {
		out = append(out,
			filepath.Dir(c.Module),
			filepath.Join(c.SDKPath, "aether"),
			// The environment holding the interpreter and its packages.
			filepath.Dir(filepath.Dir(c.Python)),
			filepath.Dir(filepath.Dir(fsguard.Evaluated(c.Python))))
	}
	return out
}

// Pool bounds the processes running at once.
type Pool chan struct{}

// NewPool returns a pool of the default size.
func NewPool() Pool { return make(Pool, maxWorkers) }

// Tool wraps one Python function as a tool run in its own process.
//
// The process runs in a sandbox: it may change only the folders its agent may
// change, never reads Aether's data (protected) or stored credentials, and
// reaches other computers only if the agent may use web sites. The sandbox
// cannot narrow that to the agent's sites.
func Tool(pool Pool, c agent.CustomTool, protected string) toolkit.Tool {
	timeout := time.Duration(c.TimeoutSeconds) * time.Second
	t := toolkit.Tool{
		Name: c.Name, Version: c.ModuleHash, Description: c.Description,
		ReadOnly: c.ReadOnly, Timeout: timeout + grace, MaxOutput: toolkit.MaxOutput,
	}
	for _, p := range c.Params {
		t.Params = append(t.Params, toolkit.Param{Name: p.Name, Kind: p.Type, Description: p.Description, Required: p.Required})
	}
	if !c.ReadOnly {
		t.Preview = func(_ agent.Agent, args toolkit.Args) (string, string, error) {
			current, err := moduleHash(c.Module)
			if err != nil || current != c.ModuleHash {
				return "", "", errors.New("the tool file changed since the agent was registered")
			}
			summary, err := toolkit.Summarize("Run Python tool "+c.Name+" from "+c.Module, args)
			return summary, c.ModuleHash, err
		}
	}
	t.Run = func(ctx context.Context, a agent.Agent, args toolkit.Args, call execution.Call) (string, error) {
		if !c.ReadOnly && call.Precondition != c.ModuleHash {
			return "", errors.New("the approval does not match this tool's code")
		}
		select {
		case pool <- struct{}{}:
			defer func() { <-pool }()
		case <-ctx.Done():
			return "", errors.New("no worker was free in time; the tool was not started")
		}
		network := sandbox.Loopback
		if len(a.Options.Hosts) > 0 {
			network = sandbox.Any
		}
		policy, err := sandbox.For(protected, network, slices.Clone(a.WritePaths)...)
		if err != nil {
			return "", errors.New("the tool's sandbox could not be prepared; the tool was not started")
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		output, err := worker.Run(ctx, c.Python, worker.Request{
			InvocationID: call.InvocationID, Tool: c.Name, Arguments: args,
			Module: c.Module, ModuleHash: c.ModuleHash, SDKPath: c.SDKPath,
			MaxOutput: toolkit.MaxOutput, CPUSeconds: c.TimeoutSeconds,
		}, &policy)
		var failure *worker.Error
		if errors.As(err, &failure) && failure.MayHaveRun && !c.ReadOnly {
			return "", fmt.Errorf("%w: %s", execution.ErrOutcomeUnknown, failure.Message)
		}
		return output, err
	}
	return t
}
