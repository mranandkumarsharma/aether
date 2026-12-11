package execution_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
)

type scriptFixture struct {
	t      *testing.T
	store  *sqlite.Store
	engine *execution.Engine
	tools  execution.Tools
	models inference.Registry
	agent  agent.Agent
	dir    string
}

// newScript sets up an agent that may read and write a folder. No model may be
// asked anything: a scripted execution makes no request.
func newScript(t *testing.T) scriptFixture {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	dir, data := filepath.Join(base, "docs"), filepath.Join(base, "data")
	for _, d := range []string{dir, data} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runtime, err := tools.New(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New("worker", "", "test:model")
	if err != nil {
		t.Fatal(err)
	}
	a.Tools, a.AllowedPaths, a.WritePaths = []string{"read_file", "write_file"}, []string{dir}, []string{dir}
	if err := runtime.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	model := providerFunc(func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
		t.Error("a scripted execution asked a model")
		return inference.GenerateResponse{}, nil
	})
	models := inference.Registry{"test": model}
	engine := execution.NewEngine(store, models, runtime, execution.DefaultLimits())
	return scriptFixture{t: t, store: store, engine: engine, tools: runtime, models: models, agent: a, dir: dir}
}

// call creates a scripted execution and runs it as far as it goes.
func (f scriptFixture) call(tool, arguments string) execution.Execution {
	f.t.Helper()
	ctx := context.Background()
	s, x, err := f.engine.PrepareTool(ctx, f.agent.ID, tool, arguments)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.CreateExecution(ctx, s, x); err != nil {
		f.t.Fatal(err)
	}
	return f.run(x.ID)
}

func (f scriptFixture) run(id string) execution.Execution {
	f.t.Helper()
	if err := f.engine.Run(context.Background(), id); err != nil {
		f.t.Fatal(err)
	}
	x, err := f.store.GetExecution(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return x
}

func TestScriptedReadMakesNoModelRequest(t *testing.T) {
	f := newScript(t)
	x := f.call("read_file", `{"path":"docs/a.txt"}`)
	if x.State != execution.StateCompleted || x.Output != "alpha" || x.Script.Tool != "read_file" {
		t.Fatalf("execution = %+v", x)
	}
	// It is recorded as a model response would be.
	events, err := f.store.ListEvents(context.Background(), x.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for _, e := range events {
		seen = append(seen, string(e.Type))
	}
	if got := strings.Join(seen, " "); !strings.Contains(got, "model.responded") || !strings.Contains(got, "tool.succeeded") {
		t.Fatalf("events = %s", got)
	}
}

func TestScriptedWriteWaitsForApproval(t *testing.T) {
	f := newScript(t)
	ctx := context.Background()
	x := f.call("write_file", `{"path":"docs/new.txt","content":"hello"}`)
	if x.State != execution.StateWaitingForApproval {
		t.Fatalf("state = %s", x.State)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "new.txt")); err == nil {
		t.Fatal("wrote without approval")
	}
	// A restart in between loses nothing.
	f.engine = execution.NewEngine(f.store, f.models, f.tools, execution.DefaultLimits())
	if err := f.engine.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	approvals, err := f.store.ListApprovals(ctx, x.ID)
	if err != nil || len(approvals) != 1 || !strings.Contains(approvals[0].Summary, "Create new file docs/new.txt") {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
	if _, err := f.engine.Decide(ctx, approvals[0].ID, true); err != nil {
		t.Fatal(err)
	}
	x = f.run(x.ID)
	if data, err := os.ReadFile(filepath.Join(f.dir, "new.txt")); err != nil || string(data) != "hello" || x.State != execution.StateCompleted {
		t.Fatalf("state %s, file %q, %v", x.State, data, err)
	}
}

func TestScriptedCallsThatAreRefused(t *testing.T) {
	f := newScript(t)
	ctx := context.Background()
	for name, c := range map[string][2]string{
		"a tool the agent lacks":    {"git_log", `{"path":"docs"}`},
		"arguments that do not fit": {"read_file", `{"path":1}`},
		"a path outside":            {"read_file", `{"path":"../secret"}`},
		"no such tool":              {"launch", `{}`},
	} {
		if x := f.call(c[0], c[1]); x.State != execution.StateFailed || x.Error == "" {
			t.Errorf("%s: execution = %s %q", name, x.State, x.Error)
		}
	}

	// A person who says no ends it, and nothing is written.
	x := f.call("write_file", `{"path":"docs/no.txt","content":"x"}`)
	approvals, err := f.store.ListApprovals(ctx, x.ID)
	if err != nil || len(approvals) != 1 {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
	if _, err := f.engine.Decide(ctx, approvals[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if x = f.run(x.ID); x.State != execution.StateFailed || !strings.Contains(x.Error, "write_file") {
		t.Fatalf("denied execution = %s %q", x.State, x.Error)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "no.txt")); err == nil {
		t.Fatal("wrote after a denial")
	}
}
