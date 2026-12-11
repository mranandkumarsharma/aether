// Package tools is the Tool Runtime: it owns the tool registry, argument
// validation, permission checks, timeouts, and output limits.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/text"
)

type param struct {
	name        string
	kind        string // "string", "integer", "number", or "boolean"
	description string
	required    bool
}

type tool struct {
	name        string
	version     string
	description string
	params      []param
	// Read-only tools may be repeated after a crash. Any other tool needs
	// approval for each call, and is never repeated automatically.
	readOnly  bool
	timeout   time.Duration
	maxOutput int
	run       func(ctx context.Context, a agent.Agent, args arguments, c execution.Call) (string, error)
	// needs is what the agent must be given to use this tool.
	needs int
	// ask requires approval for a read-only tool in some configurations.
	ask func(a agent.Agent) bool
	// schema and validate replace params for tools with their own JSON Schema.
	schema   json.RawMessage
	validate func(raw string) (arguments, error)
	// preview is required for tools that need approval.
	preview func(a agent.Agent, args arguments) (summary, precondition string, err error)
}

// arguments holds validated values: string, int64, float64, or bool.
type arguments map[string]any

type Runtime struct {
	tools []tool
	// protected is a directory no tool may read: Aether's own data.
	protected string
	// workers bounds the Python processes running at once.
	workers chan struct{}
	memory  Memory
	web     *http.Client

	// Servers and Secret enable MCP tools. They are set once, before use.
	Servers Servers
	Secret  func(ctx context.Context, item string) (string, error)
}

// needsApproval reports whether each call must be approved by a person.
func (t tool) needsApproval(a agent.Agent) bool {
	return !t.readOnly || (t.ask != nil && t.ask(a))
}

var _ execution.Tools = (*Runtime)(nil)

// New returns a runtime with the built-in file tools. protected is Aether's
// data directory, which must exist.
func New(protected string, memory Memory) (*Runtime, error) {
	resolved, err := resolveDir(protected)
	if err != nil {
		return nil, fmt.Errorf("resolve data directory: %w", err)
	}
	r := &Runtime{protected: resolved, workers: make(chan struct{}, maxWorkers), memory: memory, web: webClient()}
	r.tools = slices.Concat(r.fileTools(), r.writeTools(), r.memoryTools(), r.gitTools(),
		[]tool{r.webTool(), r.commandTool(), r.skillTool()})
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

// lookup finds a tool among the built-ins and the agent's own.
func (r *Runtime) lookup(a agent.Agent, name string) (tool, bool) {
	if t, ok := r.find(name); ok {
		return t, true
	}
	for _, c := range a.Custom {
		if c.Name == name {
			return r.pythonTool(c), true
		}
	}
	for _, g := range a.Options.MCP {
		if g.Name == name {
			return r.mcpTool(g), true
		}
	}
	return tool{}, false
}

// Prepare validates an agent's permissions and canonicalizes its paths.
func (r *Runtime) Prepare(a *agent.Agent) error {
	if err := r.prepareCustom(a); err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	seen := make(map[string]bool)
	for _, name := range a.Tools {
		if _, ok := r.lookup(*a, name); !ok {
			return fmt.Errorf("%w: unknown tool %q", agent.ErrInvalid, name)
		}
		if seen[name] {
			return fmt.Errorf("%w: tool %q is listed twice", agent.ErrInvalid, name)
		}
		seen[name] = true
	}
	if err := r.prepareOptions(a); err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	readable, err := r.allowedRoots(a.AllowedPaths)
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	writable, err := r.allowedRoots(a.WritePaths)
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalid, err)
	}
	// One folder name must never mean two places.
	for _, w := range writable {
		for _, p := range readable {
			if filepath.Base(w) == filepath.Base(p) && w != p {
				return fmt.Errorf("%w: two allowed paths are both named %q", agent.ErrInvalid, filepath.Base(w))
			}
		}
	}
	a.AllowedPaths, a.WritePaths = readable, writable
	return nil
}

// Definitions describes the agent's permitted tools to a model.
func (r *Runtime) Definitions(a agent.Agent) []inference.ToolDefinition {
	var out []inference.ToolDefinition
	for _, name := range a.Tools {
		t, ok := r.lookup(a, name)
		if !ok {
			continue
		}
		properties := map[string]any{}
		required := []string{}
		for _, p := range t.params {
			property := map[string]string{"type": p.kind}
			if p.description != "" {
				property["description"] = p.description
			}
			properties[p.name] = property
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
		if t.schema != nil {
			schema = t.schema
		}
		description := t.description
		switch t.needs {
		// Only folder names are sent, not their location on this machine.
		case needsRead:
			description += " Available folders: " + strings.Join(rootNames(a.AllowedPaths), ", ") + "."
		case needsWrite:
			description += " Available folders: " + strings.Join(rootNames(a.WritePaths), ", ") + "."
		case needsHosts:
			description += " Allowed sites: " + strings.Join(a.Options.Hosts, ", ") + "."
		case needsCommands:
			var names []string
			for _, c := range a.Options.Commands {
				names = append(names, c.Name)
			}
			description += " Commands: " + strings.Join(names, ", ") + "."
		case needsSkills:
			description += " Skills: " + skillList(a.Options.SkillsDir) + "."
		}
		if t.needsApproval(a) {
			// Otherwise models ask in their reply and never call the tool.
			description += " Call it directly: the user is asked to approve before anything happens, " +
				"so do not ask for confirmation yourself."
		}
		out = append(out, inference.ToolDefinition{Name: t.name, Description: description, Parameters: schema})
	}
	return out
}

func (r *Runtime) Info(a agent.Agent, name string) (string, bool, bool, bool) {
	t, ok := r.lookup(a, name)
	return t.version, t.readOnly, ok && t.needsApproval(a), ok
}

func (r *Runtime) Permitted(a agent.Agent, name string) bool {
	_, ok := r.lookup(a, name)
	return ok && slices.Contains(a.Tools, name)
}

func (r *Runtime) Validate(a agent.Agent, name, raw string) error {
	t, ok := r.lookup(a, name)
	if !ok {
		return fmt.Errorf("unknown tool %q", name)
	}
	_, err := t.parse(raw)
	return err
}

// parse checks model-supplied arguments against the tool's parameters.
func (t tool) parse(raw string) (arguments, error) {
	if t.validate != nil {
		return t.validate(raw)
	}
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
		case bool:
			if p.kind == "boolean" {
				out[p.name] = v
				continue
			}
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
			if n, err := v.Float64(); err == nil && p.kind == "number" {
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

// check applies permission and argument rules to a call.
func (r *Runtime) check(a agent.Agent, name, raw string) (tool, arguments, error) {
	if !r.Permitted(a, name) {
		return tool{}, nil, errors.New("this agent is not allowed to use that tool")
	}
	t, _ := r.lookup(a, name)
	args, err := t.parse(raw)
	return t, args, err
}

// Preview describes the change a call would make.
func (r *Runtime) Preview(ctx context.Context, a agent.Agent, name, raw string) (string, string, error) {
	t, args, err := r.check(a, name, raw)
	if err != nil {
		return "", "", err
	}
	if t.preview == nil {
		return "", "", fmt.Errorf("tool %q has nothing to approve", name)
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	summary, precondition, err := t.preview(a, args)
	// The one place summaries are made safe to read, for every tool.
	return text.Reveal(summary), precondition, err
}

// Invoke checks permission and arguments, then runs the tool within its time
// and output limits.
func (r *Runtime) Invoke(ctx context.Context, a agent.Agent, c execution.Call) (string, error) {
	t, args, err := r.check(a, c.Name, c.Arguments)
	if err != nil {
		return "", err
	}
	// Fail closed: an approved call carries the precondition it recorded.
	if t.needsApproval(a) && c.Precondition == "" {
		return "", errors.New("this call was not approved")
	}
	if err := ctx.Err(); err != nil {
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
		output, err := t.run(ctx, a, args, c)
		done <- result{output, err}
	}()
	select {
	case res := <-done:
		return truncate(res.output, t.maxOutput), res.err
	case <-ctx.Done():
		if !t.readOnly {
			// The abandoned goroutine may still make the change.
			return "", fmt.Errorf("%w: tool did not finish: %w", execution.ErrOutcomeUnknown, ctx.Err())
		}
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
