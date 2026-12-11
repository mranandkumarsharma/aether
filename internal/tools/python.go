package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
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
	return hash(data), nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return filepath.IsAbs(path) && err == nil && info.Mode().IsRegular()
}

// prepareCustom validates an agent's Python tools, pins their source, and adds
// them to its permitted tools.
func (r *Runtime) prepareCustom(a *agent.Agent) error {
	if len(a.Custom) > maxCustomTools {
		return fmt.Errorf("at most %d Python tools", maxCustomTools)
	}
	seen := make(map[string]bool)
	for i := range a.Custom {
		c := &a.Custom[i]
		_, builtin := r.find(c.Name)
		switch {
		case !identifier.MatchString(c.Name) || builtin || seen[c.Name]:
			return fmt.Errorf("tool name %q is invalid or already in use", c.Name)
		case c.Description == "" || len(c.Description) > maxDescription:
			return fmt.Errorf("tool %q needs a description of at most %d bytes", c.Name, maxDescription)
		case c.TimeoutSeconds < 1 || c.TimeoutSeconds > maxTimeoutSeconds:
			return fmt.Errorf("tool %q: timeout must be 1 to %d seconds", c.Name, maxTimeoutSeconds)
		case len(c.Params) > maxParams:
			return fmt.Errorf("tool %q has too many parameters", c.Name)
		case !isFile(c.Python):
			return fmt.Errorf("tool %q: python must be an absolute path to an interpreter", c.Name)
		case !filepath.IsAbs(c.SDKPath) || !isFile(worker.Script(c.SDKPath)):
			return fmt.Errorf("tool %q: sdk_path does not contain the Aether SDK", c.Name)
		case !isFile(c.Module) || filepath.Ext(c.Module) != ".py":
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
		if err != nil || within(module, r.protected) {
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

// CodeDirs are the folders whose contents run as an agent's tools. No agent may
// have write access to them: it could rewrite the code that runs.
func CodeDirs(a agent.Agent) []string {
	out := protectedDirs(a)
	for _, g := range a.Options.MCP {
		out = append(out, g.CodeDirs...)
	}
	for _, c := range a.Custom {
		out = append(out,
			filepath.Dir(c.Module),
			filepath.Join(c.SDKPath, "aether"),
			// The environment holding the interpreter and its packages.
			filepath.Dir(filepath.Dir(c.Python)))
	}
	return out
}

// Overlaps returns an error if any write folder holds, or lies inside, code.
func Overlaps(writePaths, codeDirs []string) error {
	for _, w := range writePaths {
		for _, c := range codeDirs {
			if within(c, w) || within(w, c) {
				return fmt.Errorf("%w: write folder %q overlaps tool code in %q", agent.ErrInvalid, w, c)
			}
		}
	}
	return nil
}

// summarize shows a call exactly, escaping characters that could disguise it.
func summarize(heading string, args arguments) (string, error) {
	data, err := json.MarshalIndent(map[string]any(args), "", "  ")
	if err != nil {
		return "", errors.New("arguments cannot be shown")
	}
	var out strings.Builder
	out.WriteString(heading + "\n")
	for _, r := range string(data) {
		if hidden(r) {
			fmt.Fprintf(&out, "\\u%04x", r)
			continue
		}
		out.WriteRune(r)
	}
	return out.String(), nil
}

func (r *Runtime) pythonTool(c agent.CustomTool) tool {
	timeout := time.Duration(c.TimeoutSeconds) * time.Second
	t := tool{
		name: c.Name, version: c.ModuleHash, description: c.Description,
		readOnly: c.ReadOnly, timeout: timeout + grace, maxOutput: maxToolOutput,
	}
	for _, p := range c.Params {
		t.params = append(t.params, param{name: p.Name, kind: p.Type, description: p.Description, required: p.Required})
	}
	if !c.ReadOnly {
		t.preview = func(_ agent.Agent, args arguments) (string, string, error) {
			current, err := moduleHash(c.Module)
			if err != nil || current != c.ModuleHash {
				return "", "", errors.New("the tool file changed since the agent was registered")
			}
			summary, err := summarize("Run Python tool "+c.Name+" from "+c.Module, args)
			return summary, c.ModuleHash, err
		}
	}
	t.run = func(ctx context.Context, _ agent.Agent, args arguments, call execution.Call) (string, error) {
		if !c.ReadOnly && call.Precondition != c.ModuleHash {
			return "", errors.New("the approval does not match this tool's code")
		}
		select {
		case r.workers <- struct{}{}:
			defer func() { <-r.workers }()
		case <-ctx.Done():
			return "", errors.New("no worker was free in time; the tool was not started")
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		output, err := worker.Run(ctx, c.Python, worker.Request{
			InvocationID: call.InvocationID, Tool: c.Name, Arguments: args,
			Module: c.Module, ModuleHash: c.ModuleHash, SDKPath: c.SDKPath,
			MaxOutput: maxToolOutput, CPUSeconds: c.TimeoutSeconds,
		})
		var failure *worker.Error
		if errors.As(err, &failure) && failure.MayHaveRun && !c.ReadOnly {
			return "", fmt.Errorf("%w: %s", execution.ErrOutcomeUnknown, failure.Message)
		}
		return output, err
	}
	return t
}
