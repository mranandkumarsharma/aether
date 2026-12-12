package execution_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
)

type fixture struct {
	store  *sqlite.Store
	engine *execution.Engine
	x      execution.Execution
	notes  string
}

// withFiles builds an agent that may read a folder "notes" containing a.txt.
func withFiles(t *testing.T, p providerFunc, runtime func(execution.Tools) execution.Tools, limits execution.Limits, names ...string) fixture {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	notes := filepath.Join(base, "notes")
	data := filepath.Join(base, "data")
	for _, d := range []string{notes, data} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(notes, "a.txt"), []byte("the secret word is pear"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	files, err := tools.New(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New("reader", "", "test:model")
	if err != nil {
		t.Fatal(err)
	}
	a.Tools, a.AllowedPaths = names, []string{notes}
	if err := files.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	var used execution.Tools = files
	if runtime != nil {
		used = runtime(files)
	}
	engine := execution.NewEngine(store, inference.Registry{"test": p}, used, limits)
	x, err := engine.Create(ctx, a.ID, "what is the secret word?")
	if err != nil {
		t.Fatal(err)
	}
	return fixture{store, engine, x, notes}
}

func call(name, args string) inference.GenerateResponse {
	return inference.GenerateResponse{
		FinishReason: inference.FinishToolCalls,
		ToolCalls:    []inference.ToolCall{{ID: "call_1", Name: name, Arguments: args}},
	}
}

// askThenAnswer proposes one call, then answers with whatever came back.
func askThenAnswer(first inference.GenerateResponse) providerFunc {
	return func(_ context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role != inference.RoleTool {
			return first, nil
		}
		return inference.GenerateResponse{Text: last.Text, FinishReason: inference.FinishStop}, nil
	}
}

func (f fixture) invocations(t *testing.T) []execution.ToolInvocation {
	t.Helper()
	out, err := f.store.ListInvocations(context.Background(), f.x.ID)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestToolLoop(t *testing.T) {
	cases := map[string]struct {
		call   inference.GenerateResponse
		state  execution.InvocationState
		answer string
	}{
		"success":      {call("read_file", `{"path":"notes/a.txt"}`), execution.InvocationSucceeded, "pear"},
		"missing file": {call("read_file", `{"path":"notes/b.txt"}`), execution.InvocationFailed, "no such file"},
		"escape":       {call("read_file", `{"path":"notes/../data/aether.db"}`), execution.InvocationFailed, "hidden names"},
		"bad json":     {call("read_file", `{path`), execution.InvocationFailed, "JSON object"},
		"not allowed":  {call("list_files", `{}`), execution.InvocationDenied, "not allowed"},
		"unknown tool": {call("shell", `{"cmd":"ls"}`), execution.InvocationDenied, "not allowed"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := withFiles(t, askThenAnswer(c.call), nil, execution.DefaultLimits(), "read_file")
			if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
				t.Fatal(err)
			}
			got := get(t, f.store, f.x.ID)
			if got.State != execution.StateCompleted || !strings.Contains(got.Output, c.answer) {
				t.Fatalf("state = %s, output = %q, error = %q", got.State, got.Output, got.Error)
			}
			if inv := f.invocations(t); len(inv) != 1 || inv[0].State != c.state {
				t.Fatalf("invocations = %+v", inv)
			}
			eventTypes(t, f.store, f.x.ID)
		})
	}
}

// Older results are left out of later requests but stay in the history.
func TestOldToolResultsAreNotResent(t *testing.T) {
	var last []inference.Message
	var n int
	p := providerFunc(func(_ context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
		if n++; n <= 3 {
			r := call("read_file", `{"path":"notes/a.txt"}`)
			r.ToolCalls[0].ID = fmt.Sprintf("call_%d", n)
			return r, nil
		}
		last = req.Messages
		return inference.GenerateResponse{Text: "done"}, nil
	})
	limits := execution.DefaultLimits()
	// Room for two calls: each has 22 bytes of arguments and a 223-byte result.
	limits.MaxToolContext = 600
	f := withFiles(t, p, nil, limits, "read_file")
	long := strings.Repeat("x", 200) + "the secret word is pear"
	if err := os.WriteFile(filepath.Join(f.notes, "a.txt"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
		t.Fatal(err)
	}
	var results []string
	for _, m := range last {
		if m.Role == inference.RoleTool {
			results = append(results, m.Text)
		}
	}
	if len(results) != 3 || !strings.Contains(results[0], "removed") ||
		!strings.Contains(results[1], "pear") || !strings.Contains(results[2], "pear") {
		t.Fatalf("results sent = %q", results)
	}
	if stored := f.invocations(t)[0].Output; !strings.Contains(stored, "pear") {
		t.Fatalf("stored output = %q", stored)
	}
}

// Arguments are sent again too, so they use up the budget; a short result is
// kept, since the note replacing it would be longer.
func TestArgumentsCountTowardsHistory(t *testing.T) {
	long := strings.Repeat("x", 200)
	for provider, wantKept := range map[string]bool{"test": false, "roomy": true} {
		var last []inference.Message
		var n int
		p := providerFunc(func(_ context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
			switch n++; n {
			case 1:
				return call("read_file", `{"path":"notes/a.txt"}`), nil
			case 2: // A long argument, with a short error as its result.
				r := call("read_file", `{"path":"notes/`+strings.Repeat("y", 600)+`"}`)
				r.ToolCalls[0].ID = "call_2"
				return r, nil
			}
			last = req.Messages
			return inference.GenerateResponse{Text: "done"}, nil
		})
		limits := execution.DefaultLimits()
		limits.MaxToolContext = 600
		if provider == "test" {
			limits.ProviderToolContext = nil
		} else {
			limits.ProviderToolContext = map[string]int{"test": 4000}
		}
		f := withFiles(t, p, nil, limits, "read_file")
		if err := os.WriteFile(filepath.Join(f.notes, "a.txt"), []byte(long), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
			t.Fatal(err)
		}
		var results []string
		for _, m := range last {
			if m.Role == inference.RoleTool {
				results = append(results, m.Text)
			}
		}
		if len(results) != 2 || (results[0] == long) != wantKept || strings.Contains(results[1], "removed") {
			t.Errorf("budget for %s: results sent = %.60q", provider, results)
		}
	}
}

func TestTokenLimit(t *testing.T) {
	var n atomic.Int32
	costly := providerFunc(func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
		n.Add(1)
		resp := call("list_files", `{}`)
		resp.Usage = inference.Usage{InputTokens: 100, OutputTokens: 50}
		return resp, nil
	})
	limits := execution.Limits{MaxDuration: 1 << 40, MaxModelCall: 99, MaxToolCalls: 99, MaxTokens: 250}
	f := withFiles(t, costly, nil, limits, "list_files")
	if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
		t.Fatal(err)
	}
	// 150 tokens after one call, 300 after two: the third call is not made.
	got := get(t, f.store, f.x.ID)
	if got.State != execution.StateFailed || !strings.Contains(got.Error, "limit of 250 tokens") || n.Load() != 2 {
		t.Fatalf("state = %s, error = %q, calls = %d", got.State, got.Error, n.Load())
	}
	// Zero means no limit, so only the call limit applies.
	n.Store(0)
	limits.MaxTokens, limits.MaxModelCall = 0, 4
	f = withFiles(t, costly, nil, limits, "list_files")
	if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
		t.Fatal(err)
	}
	if got = get(t, f.store, f.x.ID); !strings.Contains(got.Error, "model call limit") || n.Load() != 4 {
		t.Fatalf("error = %q, calls = %d", got.Error, n.Load())
	}
}

func TestLoopLimits(t *testing.T) {
	var n atomic.Int32
	forever := providerFunc(func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
		n.Add(1)
		return call("list_files", `{}`), nil
	})
	cases := map[string]struct {
		limits execution.Limits
		want   string
		calls  int32
	}{
		"model calls": {execution.Limits{MaxDuration: 1 << 40, MaxModelCall: 3, MaxToolCalls: 99}, "model call limit", 3},
		"tool calls":  {execution.Limits{MaxDuration: 1 << 40, MaxModelCall: 99, MaxToolCalls: 2}, "tool call limit", 3},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			n.Store(0)
			f := withFiles(t, forever, nil, c.limits, "list_files")
			if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
				t.Fatal(err)
			}
			got := get(t, f.store, f.x.ID)
			if got.State != execution.StateFailed || !strings.Contains(got.Error, c.want) || n.Load() != c.calls {
				t.Fatalf("state = %s, error = %q, calls = %d", got.State, got.Error, n.Load())
			}
		})
	}
}

// stuck blocks the first invocation until its context ends.
type stuck struct {
	execution.Tools
	started chan struct{}
	calls   *atomic.Int32
}

func (s stuck) Invoke(ctx context.Context, a agent.Agent, c execution.Call) (string, error) {
	if s.calls.Add(1) == 1 {
		close(s.started)
		<-ctx.Done()
		return "", ctx.Err()
	}
	return s.Tools.Invoke(ctx, a, c)
}

func TestInterruptedReadOnlyToolIsRepeated(t *testing.T) {
	started, calls := make(chan struct{}), new(atomic.Int32)
	f := withFiles(t, askThenAnswer(call("read_file", `{"path":"notes/a.txt"}`)),
		func(inner execution.Tools) execution.Tools { return stuck{inner, started, calls} },
		execution.DefaultLimits(), "read_file")
	ctx, shutdown := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.engine.Run(ctx, f.x.ID) }()
	<-started
	shutdown()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := f.invocations(t)[0].State; got != execution.InvocationRunning {
		t.Fatalf("after shutdown: %s", got)
	}
	if err := f.engine.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Run(context.Background(), f.x.ID); err != nil {
		t.Fatal(err)
	}
	got := get(t, f.store, f.x.ID)
	if got.State != execution.StateCompleted || !strings.Contains(got.Output, "pear") || calls.Load() != 2 {
		t.Fatalf("state = %s, output = %q, calls = %d", got.State, got.Output, calls.Load())
	}
}
