// Package mcp is a client for Model Context Protocol servers over stdio. It
// speaks revision 2026-07-28 and falls back to the initialize handshake of
// earlier revisions. It depends only on the standard library.
//
// A server is a program run as the user. It is not sandboxed.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"aether/internal/sandbox"
)

const (
	modernVersion = "2026-07-28"
	legacyVersion = "2025-11-25"

	maxLine  = 1 << 20
	maxPages = 10
	// MaxTools bounds what one server may offer.
	MaxTools = 200
)

var toolName = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,128}$`)

// ErrServerNotFound means no server of that name has been added.
var ErrServerNotFound = errors.New("MCP server not found")

// probeTimeout is how long a server has to answer server/discover before it is
// treated as an older one. It allows for slow starts.
var probeTimeout = 10 * time.Second

// Dialects remembers which server programs speak only an earlier revision, so
// that they are not made to wait through the probe again. The zero value is
// ready to use, and a nil *Dialects remembers nothing.
type Dialects struct{ earlier sync.Map }

// Server says how to start one MCP server.
type Server struct {
	Name string `json:"name"`
	// Argv starts with the absolute path of the program.
	Argv []string `json:"argv"`
	// Secrets maps an environment variable to the Keychain item holding it.
	Secrets map[string]string `json:"secrets,omitempty"`
	// ReadOnly names tools the user, not the server, says change nothing.
	ReadOnly []string `json:"read_only,omitempty"`
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Error describes a failed call.
type Error struct {
	Message string
	// MayHaveRun is true if the call was sent and the tool may have acted.
	MayHaveRun bool
}

func (e *Error) Error() string { return e.Message }

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("server error %d: %s", e.Code, e.Message) }

// Client is one running server. It handles one request at a time.
type Client struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan []byte
	closed chan struct{}
	next   int
	modern bool
	// stop makes Close safe to call more than once.
	stop sync.Once
}

// Start runs the server and negotiates the protocol. secrets holds the values
// for Server.Secrets; the daemon's other variables are not passed on. The
// server runs inside policy's sandbox; only tests pass none.
func Start(ctx context.Context, s Server, secrets map[string]string, known *Dialects, policy *sandbox.Policy) (*Client, error) {
	if len(s.Argv) == 0 {
		return nil, errors.New("the server has no command")
	}
	argv := s.Argv
	if policy != nil {
		var err error
		if argv, err = policy.Wrap(s.Argv); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	// Empty and not writable, so that nothing planted nearby can be loaded.
	cmd.Dir = "/var/empty"
	cmd.Env = []string{
		// The program's own folder comes first, for launchers such as npx.
		"PATH=" + filepath.Dir(s.Argv[0]) + ":" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.Getenv("TMPDIR"), "LANG=" + os.Getenv("LANG"),
	}
	cmd.Env = append(cmd.Env, launcherEnv(os.Getenv("HOME"))...)
	for name, value := range secrets {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	printed := &tail{}
	cmd.Stderr = printed
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, errors.New("could not create a pipe for the server")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.New("could not create a pipe for the server")
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.New("the server program could not be started")
	}

	c := &Client{cmd: cmd, stdin: stdin, lines: make(chan []byte), closed: make(chan struct{})}
	go func() {
		defer close(c.lines)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(nil, maxLine)
		for scanner.Scan() {
			line := append([]byte(nil), scanner.Bytes()...)
			select {
			case c.lines <- line:
			case <-c.closed:
				return
			}
		}
	}()

	if err := c.negotiate(ctx, strings.Join(s.Argv, "\x00"), known); err != nil {
		// Closed first, so that all it printed has arrived.
		c.Close()
		return nil, explain(err, printed.said(secrets))
	}
	return c, nil
}

// launcherEnv are settings that let a launcher work inside the sandbox.
//
// uvx keeps tools in ~/.local/share/uv/tools and writes there at every start,
// even for one it runs from its cache. The sandbox refuses that, rightly:
// the folder holds programs the user runs outside it. So uvx is given a folder
// of its own among the caches, which a server may write anyway.
func launcherEnv(home string) []string {
	if home == "" {
		return nil
	}
	return []string{"UV_TOOL_DIR=" + filepath.Join(home, ".cache", "aether", "uv-tools")}
}

// explain adds to a failed start what the server printed, and, when it was
// refused something, what the sandbox lets it do.
func explain(err error, said string) error {
	if said == "" {
		return err
	}
	hint := ""
	if strings.Contains(said, "Operation not permitted") || strings.Contains(said, "EPERM") {
		hint = " (Aether runs servers in a sandbox: one may write only to the folders on its command line, temporary folders and caches)"
	}
	return fmt.Errorf("%w; the server printed: %s%s", err, said, hint)
}

// Close kills the server and any processes it started. It may be called again.
func (c *Client) Close() {
	c.stop.Do(func() {
		close(c.closed)
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		c.stdin.Close()
		_ = c.cmd.Wait()
	})
}

var clientInfo = map[string]string{"name": "aether", "version": "0.3.0"}

// negotiate agrees a protocol with the server, going straight to the earlier
// handshake for a program that needed it before.
func (c *Client) negotiate(ctx context.Context, program string, known *Dialects) error {
	if known != nil {
		if _, ok := known.earlier.Load(program); ok {
			err := c.initialize(ctx)
			if err != nil {
				// The program may have changed; probe it again next time.
				known.earlier.Delete(program)
			}
			return err
		}
	}
	c.modern = true
	probe, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := c.request(probe, "server/discover", map[string]any{})
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if err := c.initialize(ctx); err != nil {
		return err
	}
	if known != nil {
		known.earlier.Store(program, true)
	}
	return nil
}

// initialize is the handshake of earlier revisions.
func (c *Client) initialize(ctx context.Context) error {
	c.modern = false
	_, err := c.request(ctx, "initialize", map[string]any{
		"protocolVersion": legacyVersion, "capabilities": map[string]any{}, "clientInfo": clientInfo,
	})
	if err != nil {
		return fmt.Errorf("the server did not complete a handshake: %w", err)
	}
	return c.send(ctx, message{Method: "notifications/initialized"})
}

// send writes one message, giving up if the server stops reading.
func (c *Client) send(ctx context.Context, m message) error {
	m.JSONRPC = "2.0"
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.stdin.Write(append(data, '\n'))
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// request sends a request and waits for its response, ignoring notifications
// and refusing requests from the server.
func (c *Client) request(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	if c.modern {
		params["_meta"] = map[string]any{
			"io.modelcontextprotocol/protocolVersion":    modernVersion,
			"io.modelcontextprotocol/clientInfo":         clientInfo,
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}
	}
	c.next++
	id := json.RawMessage(fmt.Sprint(c.next))
	if err := c.send(ctx, message{ID: id, Method: method, Params: params}); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case line, open := <-c.lines:
			if !open {
				return nil, errors.New("the server closed the connection")
			}
			var m message
			if json.Unmarshal(line, &m) != nil {
				continue // Some servers print notices on stdout.
			}
			switch {
			case m.Method != "" && m.ID != nil:
				reply := message{ID: m.ID, Error: &rpcError{Code: -32601, Message: "not supported"}}
				if m.Method == "ping" {
					reply = message{ID: m.ID, Result: json.RawMessage(`{}`)}
				}
				if err := c.send(ctx, reply); err != nil {
					return nil, err
				}
			case m.Method == "" && string(m.ID) == string(id):
				if m.Error != nil {
					return nil, m.Error
				}
				return m.Result, nil
			}
		}
	}
}

// Tools lists what the server offers.
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	var tools []Tool
	cursor := ""
	for range maxPages {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		data, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, fmt.Errorf("list tools: %w", err)
		}
		var page struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, errors.New("the server returned an unreadable tool list")
		}
		for _, t := range page.Tools {
			// A name with spaces or control characters could forge a listing.
			if toolName.MatchString(t.Name) {
				tools = append(tools, t)
			}
		}
		if len(tools) > MaxTools {
			return nil, fmt.Errorf("the server offers more than %d tools", MaxTools)
		}
		if cursor = page.NextCursor; cursor == "" {
			return tools, nil
		}
	}
	return nil, errors.New("the tool list has too many pages")
}

// Call runs a tool and returns its text. Failures are *Error.
func (c *Client) Call(ctx context.Context, name string, arguments map[string]any) (string, error) {
	data, err := c.request(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments})
	var rpc *rpcError
	switch {
	case errors.As(err, &rpc):
		// An unknown method or bad parameters are refused before running.
		refused := rpc.Code == -32601 || rpc.Code == -32602
		return "", &Error{Message: rpc.Error(), MayHaveRun: !refused}
	case err != nil:
		return "", &Error{Message: "no result from the server: " + err.Error(), MayHaveRun: true}
	}
	var result struct {
		ResultType string `json:"resultType"`
		IsError    bool   `json:"isError"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", &Error{Message: "the server returned an unreadable result", MayHaveRun: true}
	}
	if result.ResultType != "" && result.ResultType != "complete" {
		return "", &Error{Message: "the tool asked for more input, which is not supported", MayHaveRun: true}
	}
	var parts []string
	for _, part := range result.Content {
		if part.Type == "text" {
			parts = append(parts, part.Text)
		} else {
			parts = append(parts, "["+part.Type+" content left out]")
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" {
		text = string(result.Structured)
	}
	if result.IsError {
		return "", &Error{Message: "the tool reported an error: " + text, MayHaveRun: true}
	}
	return text, nil
}
