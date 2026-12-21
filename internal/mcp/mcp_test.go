package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a server: arguments after "--" choose behaviour.
func TestHelperServer(*testing.T) {
	n := slices.Index(os.Args, "--")
	if n < 0 {
		return
	}
	mode := os.Args[n+1]
	reply := func(id any, key string, value any) {
		data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, key: value})
		fmt.Println(string(data))
	}
	lines := bufio.NewScanner(os.Stdin)
	initialized := false
	for lines.Scan() {
		var m struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(lines.Bytes(), &m)
		meta, _ := m.Params["_meta"].(map[string]any)
		switch m.Method {
		case "server/discover":
			if mode == "legacy" {
				reply(m.ID, "error", map[string]any{"code": -32601, "message": "unknown"})
				continue
			}
			if mode == "silent" {
				continue
			}
			reply(m.ID, "result", map[string]any{"supportedVersions": []string{modernVersion}})
		case "initialize":
			reply(m.ID, "result", map[string]any{"protocolVersion": legacyVersion})
		case "notifications/initialized":
			initialized = true
		case "tools/list":
			legacy := mode == "legacy" || mode == "silent"
			if legacy != initialized || legacy == (meta != nil) {
				reply(m.ID, "error", map[string]any{"code": -32000, "message": "wrong protocol"})
				continue
			}
			fmt.Println("a stray notice")
			fmt.Println(`{"jsonrpc":"2.0","method":"notifications/message","params":{}}`)
			if m.Params["cursor"] == nil {
				reply(m.ID, "result", map[string]any{"tools": []any{map[string]any{"name": "env"}}, "nextCursor": "2"})
			} else {
				reply(m.ID, "result", map[string]any{"tools": []any{map[string]any{"name": "echo"}}})
			}
		case "tools/call":
			text := func(s string, isError bool) {
				reply(m.ID, "result", map[string]any{"isError": isError, "content": []any{map[string]any{"type": "text", "text": s}}})
			}
			switch m.Params["name"] {
			case "env":
				text(os.Getenv("GROQ_API_KEY")+"|"+os.Getenv("TOKEN"), false)
			case "fail":
				text("broke", true)
			case "refuse":
				reply(m.ID, "error", map[string]any{"code": -32602, "message": "bad params"})
			case "die":
				os.Exit(1)
			case "hang":
				time.Sleep(time.Minute)
			case "ask":
				reply(m.ID, "result", map[string]any{"resultType": "input_required"})
			default:
				args, _ := json.Marshal(m.Params["arguments"])
				text(string(args), false)
			}
		}
	}
	os.Exit(0)
}

func start(t *testing.T, mode string) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	c, err := Start(ctx, Server{Argv: []string{os.Args[0], "-test.run=^TestHelperServer$", "--", mode}},
		map[string]string{"TOKEN": "given"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestBothProtocolEras(t *testing.T) {
	old := probeTimeout
	probeTimeout = 2 * time.Second
	defer func() { probeTimeout = old }()
	t.Setenv("GROQ_API_KEY", "daemon-secret")

	for _, mode := range []string{"modern", "legacy", "silent"} {
		t.Run(mode, func(t *testing.T) {
			c := start(t, mode)
			ctx := context.Background()
			tools, err := c.Tools(ctx)
			if err != nil || len(tools) != 2 || tools[1].Name != "echo" {
				t.Fatalf("tools = %+v, %v", tools, err)
			}
			if out, err := c.Call(ctx, "echo", map[string]any{"a": 1}); err != nil || out != `{"a":1}` {
				t.Fatalf("call = %q, %v", out, err)
			}
			// Only the named secrets reach a server, not the daemon's.
			if out, err := c.Call(ctx, "env", nil); err != nil || out != "|given" {
				t.Fatalf("env = %q, %v", out, err)
			}
		})
	}
}

func TestEarlierServerIsProbedOnlyOnce(t *testing.T) {
	old := probeTimeout
	probeTimeout = 2 * time.Second
	defer func() { probeTimeout = old }()

	var known Dialects
	server := Server{Argv: []string{os.Args[0], "-test.run=^TestHelperServer$", "--", "silent"}}
	var took []time.Duration
	for range 2 {
		begin := time.Now()
		c, err := Start(context.Background(), server, nil, &known, nil)
		if err != nil {
			t.Fatal(err)
		}
		took = append(took, time.Since(begin))
		if tools, err := c.Tools(context.Background()); err != nil || len(tools) != 2 {
			t.Errorf("tools = %v, %v", tools, err)
		}
		c.Close()
	}
	if took[0] < probeTimeout || took[1] >= probeTimeout {
		t.Fatalf("starts took %v with a %v probe", took, probeTimeout)
	}
}

func TestCloseTwice(t *testing.T) {
	c := start(t, "modern")
	c.Close()
	c.Close() // Must not panic.
}

func TestOutcomes(t *testing.T) {
	for name, mayHaveRun := range map[string]bool{"fail": true, "refuse": false, "die": true, "hang": true, "ask": true} {
		t.Run(name, func(t *testing.T) {
			c := start(t, "modern")
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err := c.Call(ctx, name, map[string]any{})
			var failure *Error
			if !errors.As(err, &failure) || failure.MayHaveRun != mayHaveRun || strings.TrimSpace(failure.Message) == "" {
				t.Fatalf("err = %#v", err)
			}
		})
	}
}
