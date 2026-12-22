// Package mcptool offers granted MCP server tools, pinned and approval-gated.
package mcptool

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
	"aether/internal/sandbox"
	"aether/internal/tools/fsguard"
	"aether/internal/tools/toolkit"
)

const (
	maxDescription = 1 << 10
	// grace lets a stopped server be cleaned up before the runtime gives up.
	grace         = 5 * time.Second
	mcpTimeout    = time.Minute
	maxSchema     = 32 << 10
	maxSchemaRefs = 16
	maxMCPGrants  = 20
)

var modelToolName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Client turns grants of MCP tools into tools. Slots bounds the processes
// running at once, and is shared with Python tools.
type Client struct {
	Servers Servers
	Secret  func(ctx context.Context, item string) (string, error)
	Slots   chan struct{}
	// Dialects is shared, so that what was learnt about a server is kept.
	Dialects *mcp.Dialects
	// Sessions is shared, so that a run's servers are kept between its calls.
	Sessions *Sessions
	// Protected is Aether's data folder, which no server may read or write.
	Protected string
}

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
	return toolkit.Hash(data), err
}

func (c *Client) startServer(ctx context.Context, s mcp.Server) (*mcp.Client, error) {
	secrets := make(map[string]string, len(s.Secrets))
	if len(s.Secrets) > 0 && c.Secret == nil {
		return nil, errors.New("secrets are not available")
	}
	for name, item := range s.Secrets {
		value, err := c.Secret(ctx, item)
		if err != nil {
			return nil, fmt.Errorf("read secret %q: %w", item, err)
		}
		secrets[name] = value
	}
	policy, err := serverPolicy(c.Protected, s)
	if err != nil {
		return nil, errors.New("the server's sandbox could not be prepared")
	}
	return mcp.Start(ctx, s, secrets, c.Dialects, &policy)
}

// serverPolicy is what a server may do. It may reach other computers, as many
// servers must, but may change only the folders named on its command line,
// such as a file server's folder, besides the temporary folders and caches;
// and it never reads Aether's data or stored credentials.
func serverPolicy(protected string, s mcp.Server) (sandbox.Policy, error) {
	var writable []string
	for _, arg := range s.Argv[1:] {
		if info, err := os.Stat(arg); err == nil && info.IsDir() && filepath.IsAbs(arg) {
			writable = append(writable, filepath.Clean(arg))
		}
	}
	return sandbox.For(protected, sandbox.Any, writable...)
}

// CheckServer refuses a server given a folder that holds Aether's data, such
// as the home folder. It catches the plain mistake only: a server is not
// confined to what its arguments name.
func CheckServer(guard *fsguard.Guard, s mcp.Server) error {
	for _, arg := range s.Argv[1:] {
		if info, err := os.Stat(arg); err == nil && info.IsDir() && filepath.IsAbs(arg) && guard.Exposes(arg) {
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
	return toolkit.Hash(data)
}

// ServerTools starts a server and lists its tools.
func (c *Client) ServerTools(ctx context.Context, s mcp.Server) ([]mcp.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	client, err := c.startServer(ctx, s)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	return client.Tools(ctx)
}

// Grant turns "server/tool" references into pinned grants on the agent. builtin
// reports names already taken.
func (c *Client) Grant(ctx context.Context, a *agent.Agent, refs []string, builtin func(name string) bool) error {
	a.Options.MCP = nil
	if len(refs) > maxMCPGrants {
		return fmt.Errorf("%w: at most %d MCP tools", agent.ErrInvalid, maxMCPGrants)
	}
	listed := make(map[string][]mcp.Tool)
	for _, ref := range refs {
		serverName, toolName, ok := strings.Cut(ref, "/")
		if !ok || c.Servers == nil {
			return fmt.Errorf("%w: use server/tool, such as notes/search", agent.ErrInvalid)
		}
		server, err := c.Servers.MCPServer(ctx, serverName)
		if err != nil {
			return fmt.Errorf("%w: no MCP server named %q", agent.ErrInvalid, serverName)
		}
		if listed[serverName] == nil {
			if listed[serverName], err = c.ServerTools(ctx, server); err != nil {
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
			Description: toolkit.Truncate(t.Description, maxDescription), Schema: t.InputSchema,
			ReadOnly: slices.Contains(server.ReadOnly, toolName),
		}
		if !modelToolName.MatchString(grant.Name) {
			return fmt.Errorf("%w: tool name %q cannot be sent to a model", agent.ErrInvalid, grant.Name)
		}
		if builtin(grant.Name) || slices.Contains(a.Tools, grant.Name) {
			return fmt.Errorf("%w: tool name %q is already in use", agent.ErrInvalid, grant.Name)
		}
		if _, err := compileSchema(t.InputSchema); err != nil {
			return fmt.Errorf("%w: tool %q: %w", agent.ErrInvalid, ref, err)
		}
		if grant.Hash, err = definitionHash(t); err != nil {
			return fmt.Errorf("%w: tool %q: %w", agent.ErrInvalid, ref, err)
		}
		// Nothing the server runs from may be writable by an agent.
		grant.ServerHash, grant.CodeDirs = serverHash(server), fsguard.ProgramDirs(server.Argv, "")
		a.Options.MCP = append(a.Options.MCP, grant)
		a.Tools = append(a.Tools, grant.Name)
	}
	return nil
}

// schemaArguments checks model-supplied arguments against a JSON Schema.
func schemaArguments(schema []byte, raw string) (toolkit.Args, error) {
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

// Tool wraps one granted MCP tool.
func (c *Client) Tool(g agent.MCPTool) toolkit.Tool {
	t := toolkit.Tool{
		Name: g.Name, Version: g.Hash, Description: g.Description, ReadOnly: g.ReadOnly,
		// Another program's reply, from a server Aether does not vouch for.
		Outside: true,
		Timeout: mcpTimeout + grace, MaxOutput: toolkit.MaxOutput,
		Schema:   g.Schema,
		Validate: func(raw string) (toolkit.Args, error) { return schemaArguments(g.Schema, raw) },
		Preview: func(_ agent.Agent, args toolkit.Args) (string, string, error) {
			summary, err := toolkit.Summarize("Call MCP tool "+g.Server+"/"+g.Tool, args)
			return summary, g.Hash, err
		},
	}
	t.Run = func(ctx context.Context, _ agent.Agent, args toolkit.Args, call execution.Call) (string, error) {
		if !g.ReadOnly && call.Precondition != g.Hash {
			return "", errors.New("the approval does not match this tool")
		}
		if c.Servers == nil {
			return "", errors.New("MCP is not available")
		}
		server, err := c.Servers.MCPServer(ctx, g.Server)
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
		case c.Slots <- struct{}{}:
			defer func() { <-c.Slots }()
		case <-ctx.Done():
			return "", errors.New("no worker was free in time; the tool was not started")
		}
		ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
		defer cancel()
		// Kept for this run only, and only while the program is unchanged.
		key := ""
		if call.ExecutionID != "" {
			key = call.ExecutionID + "\x00" + g.Server + "\x00" + g.ServerHash
		}
		client := c.Sessions.take(key)
		var offered []mcp.Tool
		if client != nil {
			// Nothing has been called yet, so a server that has since stopped
			// can safely be replaced.
			if offered, err = client.Tools(ctx); err != nil {
				client.Close()
				client = nil
			}
		}
		if client == nil {
			if client, err = c.startServer(ctx, server); err != nil {
				return "", err
			}
			if offered, err = client.Tools(ctx); err != nil {
				client.Close()
				return "", err
			}
		}
		healthy := false
		// Stopped unless the call went well, so that nothing half finished is reused.
		defer func() {
			if healthy {
				c.Sessions.give(key, client)
			} else {
				client.Close()
			}
		}()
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
				if secret, err := c.Secret(ctx, item); err == nil && secret != "" {
					v = strings.ReplaceAll(v, secret, "[redacted]")
				}
			}
			return v
		}
		output = redact(output)
		healthy = err == nil
		var failure *mcp.Error
		if errors.As(err, &failure) && failure.MayHaveRun && !g.ReadOnly {
			return "", fmt.Errorf("%w: %s", execution.ErrOutcomeUnknown, toolkit.Truncate(redact(failure.Message), 1000))
		}
		if err != nil {
			err = errors.New(redact(err.Error()))
		}
		return output, err
	}
	return t
}
