// Package tools is the Tool Runtime: it owns the tool registry, argument
// validation, permission checks, timeouts, and output limits.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
)

type param struct {
	name        string
	kind        string // "string" or "integer"
	description string
	required    bool
}

type tool struct {
	name        string
	version     string
	description string
	params      []param
	// Read-only tools may be repeated after a crash. Tools with side effects
	// need the approval flow and are not supported yet.
	readOnly  bool
	timeout   time.Duration
	maxOutput int
	run       func(ctx context.Context, a agent.Agent, args arguments) (string, error)
}

// arguments holds validated values: string or int64.
type arguments map[string]any

type Runtime struct {
	tools []tool
	// protected is a directory no tool may read: Aether's own data.
	protected string
}

var _ execution.Tools = (*Runtime)(nil)

// New returns a runtime with the built-in file tools. protected is Aether's
// data directory, which must exist.
func New(protected string) (*Runtime, error) {
	resolved, err := resolveDir(protected)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	r := &Runtime{protected: resolved}
	r.tools = r.fileTools()
	return r, nil
}

func (r *Runtime) find(name string) (tool, bool) {
	for _, t := range r.tools {
		if t.name == name {
			return t, true
		}
	}
	return tool{}, false
}

// Prepare validates an agent's permissions and canonicalizes its paths.
func (r *Runtime) Prepare(a *agent.Agent) error {
	seen := make(map[string]bool)
	for _, name := range a.Tools {
		if _, ok := r.find(name); !ok {
			return fmt.Errorf("%w: unknown tool %q", agent.ErrInvalid, name)
		}
		if seen[name] {
			return fmt.Errorf("%w: tool %q is listed twice", agent.ErrInvalid, name)
		}
		seen[name] = true
	}
	// Every built-in tool reads files.
	if (len(a.Tools) == 0) != (len(a.AllowedPaths) == 0) {
		return fmt.Errorf("%w: file tools and allowed paths must be given together", agent.ErrInvalid)
	}
	paths, err := r.allowedRoots(a.AllowedPaths)
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	a.AllowedPaths = paths
	return nil
}

// Definitions describes the agent's permitted tools to a model.
func (r *Runtime) Definitions(a agent.Agent) []inference.ToolDefinition {
	var out []inference.ToolDefinition
	for _, name := range a.Tools {
		t, ok := r.find(name)
		if !ok {
			continue
		}
		properties := map[string]any{}
		required := []string{}
		for _, p := range t.params {
			properties[p.name] = map[string]string{"type": p.kind, "description": p.description}
			if p.required {
				required = append(required, p.name)
			}
		}
		schema, err := json.Marshal(map[string]any{
			"type": "object", "properties": properties,
			"required": required, "additionalProperties": false,
		})
		if err != nil {
			continue // Unreachable: the schema holds only strings and slices.
		}
		// Only folder names are sent, not their location on this machine.
		description := t.description + " Available folders: " + strings.Join(rootNames(a.AllowedPaths), ", ") + "."
		out = append(out, inference.ToolDefinition{Name: t.name, Description: description, Parameters: schema})
	}
	return out
}

func (r *Runtime) Info(name string) (string, bool, bool) {
	t, ok := r.find(name)
	return t.version, t.readOnly, ok
}

func (r *Runtime) Permitted(a agent.Agent, name string) bool {
	_, ok := r.find(name)
	return ok && slices.Contains(a.Tools, name)
}

func (r *Runtime) Validate(name, raw string) error {
	t, ok := r.find(name)
	if !ok {
		return fmt.Errorf("unknown tool %q", name)
	}
	_, err := t.parse(raw)
	return err
}

// parse checks model-supplied arguments against the tool's parameters.
func (t tool) parse(raw string) (arguments, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("arguments must be a single JSON object")
	}

	out := arguments{}
	for _, p := range t.params {
		v := values[p.name]
		delete(values, p.name)
		switch v := v.(type) {
		case nil:
			if p.required {
				return nil, fmt.Errorf("argument %q is required", p.name)
			}
			continue
		case string:
			if p.kind == "string" {
				out[p.name] = v
				continue
			}
		case json.Number:
			if n, err := v.Int64(); err == nil && p.kind == "integer" {
				out[p.name] = n
				continue
			}
		}
		return nil, fmt.Errorf("argument %q must be of type %s", p.name, p.kind)
	}
	if len(values) > 0 {
		return nil, errors.New("unknown argument")
	}
	return out, nil
}

// Invoke checks permission and arguments, then runs the tool within its time
// and output limits.
func (r *Runtime) Invoke(ctx context.Context, a agent.Agent, name, raw string) (string, error) {
	if !r.Permitted(a, name) {
		return "", errors.New("this agent is not allowed to use that tool")
	}
	t, _ := r.find(name)
	args, err := t.parse(raw)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	type result struct {
		output string
		err    error
	}
	// A blocked filesystem call cannot be interrupted, so it is abandoned.
	done := make(chan result, 1)
	go func() {
		output, err := t.run(ctx, a, args)
		done <- result{output, err}
	}()
	select {
	case res := <-done:
		return truncate(res.output, t.maxOutput), res.err
	case <-ctx.Done():
		return "", fmt.Errorf("tool did not finish: %w", ctx.Err())
	}
}

// truncate shortens s to at most limit bytes on a character boundary.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
