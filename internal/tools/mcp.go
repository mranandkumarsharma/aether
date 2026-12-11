package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/mcp"
)

const (
	mcpTimeout    = time.Minute
	maxSchema     = 32 << 10
	maxSchemaRefs = 16
	maxMCPGrants  = 20
)

var modelToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Servers looks up the MCP servers the user has added.
type Servers interface {
	MCPServer(ctx context.Context, name string) (mcp.Server, error)
}

// refuseLoading stops a schema from fetching files or addresses.
type refuseLoading struct{}

func (refuseLoading) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema references %q, which is not allowed", url)
}

func references(v any) int {
	n := 0
	switch v := v.(type) {
	case map[string]any:
		for key, value := range v {
			if key == "$ref" || key == "$dynamicRef" || key == "$recursiveRef" {
				n++
			}
			n += references(value)
		}
	case []any:
		for _, value := range v {
			n += references(value)
		}
	}
	return n
}

func compileSchema(raw []byte) (*jsonschema.Schema, error) {
	if len(raw) > maxSchema {
		return nil, errors.New("the schema is too large")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("the schema is not valid JSON")
	}
	// Chains of references can make validation take exponential time, and it
	// cannot be interrupted.
	if references(doc) > maxSchemaRefs {
		return nil, errors.New("the schema has too many references")
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(refuseLoading{})
	if err := c.AddResource("mem:///tool.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("mem:///tool.json")
}

// definitionHash covers everything a model is told about a tool, so a server
// cannot change what a tool claims after the user granted it.
func definitionHash(t mcp.Tool) (string, error) {
	var schema any
	if err := json.Unmarshal(t.InputSchema, &schema); err != nil {
		return "", errors.New("the tool's schema is not valid JSON")
	}
	// Re-encoding orders the keys, so formatting changes are ignored.
	data, err := json.Marshal([]any{t.Name, t.Description, schema})
	return hash(data), err
}

func (r *Runtime) startServer(ctx context.Context, s mcp.Server) (*mcp.Client, error) {
	secrets := make(map[string]string, len(s.Secrets))
	for name, item := range s.Secrets {
		value, err := r.Secret(ctx, item)
		if err != nil {
			return nil, fmt.Errorf("read secret %q: %w", item, err)
		}
		secrets[name] = value
	}
	return mcp.Start(ctx, s, secrets)
}

// CheckServer refuses a server given a folder that holds Aether's data, such
// as the home folder. It catches the plain mistake only: a server is not
// confined to what its arguments name.
func (r *Runtime) CheckServer(s mcp.Server) error {
	for _, arg := range s.Argv[1:] {
		if info, err := os.Stat(arg); err == nil && info.IsDir() && filepath.IsAbs(arg) && r.exposesData(arg) {
			return fmt.Errorf("%q holds Aether's data directory; give the server a narrower folder", arg)
		}
	}
	return nil
}

// serverHash covers what runs. The read-only list is checked separately, so
// that granting it again is not needed to tighten it.
func serverHash(s mcp.Server) string {
	data, err := json.Marshal([]any{s.Argv, s.Secrets})
	if err != nil {
		return ""
	}
	return hash(data)
}

// ServerTools starts a server and lists its tools.
func (r *Runtime) ServerTools(ctx context.Context, s mcp.Server) ([]mcp.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	client, err := r.startServer(ctx, s)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.Tools(ctx)
}

// PrepareMCP turns "server/tool" references into pinned grants on the agent.
func (r *Runtime) PrepareMCP(ctx context.Context, a *agent.Agent, refs []string) error {
	a.Options.MCP = nil
	if len(refs) > maxMCPGrants {
		return fmt.Errorf("%w: at most %d MCP tools", agent.ErrInvalid, maxMCPGrants)
	}
	listed := make(map[string][]mcp.Tool)
	for _, ref := range refs {
		serverName, toolName, ok := strings.Cut(ref, "/")
		if !ok || r.Servers == nil {
			return fmt.Errorf("%w: use server/tool, such as notes/search", agent.ErrInvalid)
		}
		server, err := r.Servers.MCPServer(ctx, serverName)
		if err != nil {
			return fmt.Errorf("%w: no MCP server named %q", agent.ErrInvalid, serverName)
		}
		if listed[serverName] == nil {
			if listed[serverName], err = r.ServerTools(ctx, server); err != nil {
				return fmt.Errorf("%w: MCP server %q: %w", agent.ErrInvalid, serverName, err)
			}
		}
		n := slices.IndexFunc(listed[serverName], func(t mcp.Tool) bool { return t.Name == toolName })
		if n < 0 {
			return fmt.Errorf("%w: server %q has no tool %q", agent.ErrInvalid, serverName, toolName)
		}
		t := listed[serverName][n]
		grant := agent.MCPTool{
			Name: serverName + "__" + toolName, Server: serverName, Tool: toolName,
			Description: truncate(t.Description, maxDescription), Schema: t.InputSchema,
			ReadOnly: slices.Contains(server.ReadOnly, toolName),
		}
		if !modelToolName.MatchString(grant.Name) {
			return fmt.Errorf("%w: tool name %q cannot be sent to a model", agent.ErrInvalid, grant.Name)
		}
		if _, builtin := r.find(grant.Name); builtin || slices.Contains(a.Tools, grant.Name) {
			return fmt.Errorf("%w: tool name %q is already in use", agent.ErrInvalid, grant.Name)
		}
		if _, err := compileSchema(t.InputSchema); err != nil {
			return fmt.Errorf("%w: tool %q: %w", agent.ErrInvalid, ref, err)
		}
		if grant.Hash, err = definitionHash(t); err != nil {
			return fmt.Errorf("%w: tool %q: %w", agent.ErrInvalid, ref, err)
		}
		// Nothing the server runs from may be writable by an agent.
		grant.ServerHash, grant.CodeDirs = serverHash(server), programDirs(server.Argv, "")
		a.Options.MCP = append(a.Options.MCP, grant)
		a.Tools = append(a.Tools, grant.Name)
	}
	return nil
}

// schemaArguments checks model-supplied arguments against a JSON Schema.
func schemaArguments(schema []byte, raw string) (arguments, error) {
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	compiled, err := compileSchema(schema)
	if err != nil {
		return nil, errors.New("the tool's schema cannot be used")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil || values == nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("arguments must be a single JSON object")
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil || compiled.Validate(doc) != nil {
		return nil, errors.New("arguments do not match the tool's schema")
	}
	return values, nil
}

func (r *Runtime) mcpTool(g agent.MCPTool) tool {
	t := tool{
		name: g.Name, version: g.Hash, description: g.Description, readOnly: g.ReadOnly,
		timeout: mcpTimeout + grace, maxOutput: maxToolOutput,
		schema:   g.Schema,
		validate: func(raw string) (arguments, error) { return schemaArguments(g.Schema, raw) },
		preview: func(_ agent.Agent, args arguments) (string, string, error) {
			summary, err := summarize("Call MCP tool "+g.Server+"/"+g.Tool, args)
			return summary, g.Hash, err
		},
	}
	t.run = func(ctx context.Context, _ agent.Agent, args arguments, call execution.Call) (string, error) {
		if !g.ReadOnly && call.Precondition != g.Hash {
			return "", errors.New("the approval does not match this tool")
		}
		if r.Servers == nil {
			return "", errors.New("MCP is not available")
		}
		server, err := r.Servers.MCPServer(ctx, g.Server)
		if err != nil {
			return "", fmt.Errorf("MCP server %q has been removed", g.Server)
		}
		if serverHash(server) != g.ServerHash {
			return "", errors.New("the server's program changed since this tool was granted; register the agent again")
		}
		if g.ReadOnly && !slices.Contains(server.ReadOnly, g.Tool) {
			return "", errors.New("this tool is no longer marked read-only; register the agent again")
		}
		select {
		case r.workers <- struct{}{}:
			defer func() { <-r.workers }()
		case <-ctx.Done():
			return "", errors.New("no worker was free in time; the tool was not started")
		}
		ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
		defer cancel()
		client, err := r.startServer(ctx, server)
		if err != nil {
			return "", err
		}
		defer client.Close()
		offered, err := client.Tools(ctx)
		if err != nil {
			return "", err
		}
		n := slices.IndexFunc(offered, func(t mcp.Tool) bool { return t.Name == g.Tool })
		if n >= 0 {
			if current, err := definitionHash(offered[n]); err != nil || current != g.Hash {
				n = -1
			}
		}
		if n < 0 {
			return "", errors.New("the server changed this tool since it was granted; register the agent again")
		}
		output, err := client.Call(ctx, g.Tool, args)
		redact := func(v string) string {
			for _, item := range server.Secrets {
				if secret, err := r.Secret(ctx, item); err == nil && secret != "" {
					v = strings.ReplaceAll(v, secret, "[redacted]")
				}
			}
			return v
		}
		output = redact(output)
		var failure *mcp.Error
		if errors.As(err, &failure) && failure.MayHaveRun && !g.ReadOnly {
			return "", fmt.Errorf("%w: %s", execution.ErrOutcomeUnknown, truncate(redact(failure.Message), 1000))
		}
		if err != nil {
			err = errors.New(redact(err.Error()))
		}
		return output, err
	}
	return t
}
