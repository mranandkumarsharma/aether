package execution_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/storage/sqlite"
)

type providerFunc func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error)

func (f providerFunc) Generate(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	return f(ctx, req)
}

// noTools is a Tool Runtime with nothing registered.
type noTools struct{}

func (noTools) Definitions(agent.Agent) []inference.ToolDefinition { return nil }
func (noTools) Info(agent.Agent, string) (string, bool, bool, bool) {
	return "", false, false, false
}
func (noTools) Guard(agent.Agent, string, string) (bool, bool) { return false, false }
func (noTools) Permitted(agent.Agent, string) bool             { return false }
func (noTools) Validate(agent.Agent, string, string) error     { return nil }
func (noTools) Preview(context.Context, agent.Agent, string, string) (string, string, error) {
	return "", "", errors.New("no tools")
}
func (noTools) Invoke(context.Context, agent.Agent, execution.Call) (string, error) {
	return "", errors.New("no tools")
}

func reply(text string) providerFunc {
	return func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
		return inference.GenerateResponse{Text: text, FinishReason: inference.FinishStop}, nil
	}
}

// blocking waits for its context and closes started on the first call.
func blocking(started chan struct{}) providerFunc {
	return func(ctx context.Context, _ inference.GenerateRequest) (inference.GenerateResponse, error) {
		close(started)
		<-ctx.Done()
		return inference.GenerateResponse{}, ctx.Err()
	}
}

func setup(t *testing.T, p inference.ModelProvider, limit time.Duration) (*sqlite.Store, *execution.Engine, execution.Execution) {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	a, err := agent.New("tester", "be brief", "test:model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	limits := execution.DefaultLimits()
	limits.MaxDuration = limit
	engine := execution.NewEngine(store, inference.Registry{"test": p}, noTools{}, limits)
	x, err := engine.Create(ctx, a.ID, "hello")
	if err != nil {
		t.Fatal(err)
	}
	return store, engine, x
}

func get(t *testing.T, store *sqlite.Store, id string) execution.Execution {
	t.Helper()
	x, err := store.GetExecution(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func eventTypes(t *testing.T, store *sqlite.Store, id string) []execution.EventType {
	t.Helper()
	events, err := store.ListEvents(context.Background(), id, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []execution.EventType
	for i, e := range events {
		if e.Sequence != int64(i+1) {
			t.Fatalf("event %d has sequence %d", i, e.Sequence)
		}
		types = append(types, e.Type)
	}
	return types
}

func TestRunCompletes(t *testing.T) {
	store, engine, x := setup(t, reply("hi"), time.Minute)
	if err := engine.Run(context.Background(), x.ID); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, x.ID)
	if got.State != execution.StateCompleted || got.Output != "hi" || got.StartedAt.IsZero() {
		t.Fatalf("got %+v", got)
	}
	want := []execution.EventType{
		execution.EventCreated, execution.EventQueued, execution.EventStarted,
		execution.EventModelRequested, execution.EventModelResponded, execution.EventCompleted,
	}
	if types := eventTypes(t, store, x.ID); !slices.Equal(types, want) {
		t.Fatalf("events = %v", types)
	}
}

func TestRunFailures(t *testing.T) {
	cases := map[string]struct {
		provider providerFunc
		limit    time.Duration
		want     string
	}{
		"provider error": {
			provider: func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
				return inference.GenerateResponse{}, errors.New("boom")
			},
			limit: time.Minute,
			want:  "boom",
		},
		"deadline": {
			provider: func(ctx context.Context, _ inference.GenerateRequest) (inference.GenerateResponse, error) {
				<-ctx.Done()
				return inference.GenerateResponse{}, ctx.Err()
			},
			limit: 50 * time.Millisecond,
			want:  "deadline",
		},
		"tool call without an ID": {
			provider: func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
				return inference.GenerateResponse{ToolCalls: []inference.ToolCall{{Name: "x"}}}, nil
			},
			limit: time.Minute,
			want:  "tool call ID",
		},
		"oversized response": {
			provider: reply(strings.Repeat("a", 1<<20+1)),
			limit:    time.Minute,
			want:     "size limit",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			store, engine, x := setup(t, c.provider, c.limit)
			if err := engine.Run(context.Background(), x.ID); err != nil {
				t.Fatal(err)
			}
			got := get(t, store, x.ID)
			if got.State != execution.StateFailed || !strings.Contains(got.Error, c.want) {
				t.Fatalf("state = %s, error = %q", got.State, got.Error)
			}
		})
	}
}

func TestShutdownThenRecover(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	p := providerFunc(func(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
		if calls.Add(1) == 1 {
			return blocking(started)(ctx, req)
		}
		return reply("second try")(ctx, req)
	})
	store, engine, x := setup(t, p, time.Minute)

	ctx, shutdown := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx, x.ID) }()
	<-started
	shutdown()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	before := get(t, store, x.ID)
	if before.State != execution.StateWaitingForModel {
		t.Fatalf("after shutdown: %s", before.State)
	}

	if err := engine.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(context.Background(), x.ID); err != nil {
		t.Fatal(err)
	}
	after := get(t, store, x.ID)
	if after.State != execution.StateCompleted || after.Output != "second try" {
		t.Fatalf("after recovery: %+v", after)
	}
	if !after.StartedAt.Equal(before.StartedAt) {
		t.Error("recovery reset the start time, which would extend the deadline")
	}
}

// A crash after the response was persisted must not call the model again.
func TestRecoveryReusesPersistedResponse(t *testing.T) {
	p := providerFunc(func(context.Context, inference.GenerateRequest) (inference.GenerateResponse, error) {
		t.Error("model was called again")
		return inference.GenerateResponse{}, errors.New("unexpected call")
	})
	store, engine, x := setup(t, p, time.Minute)
	ctx := context.Background()
	for _, tr := range []execution.Transition{
		{From: execution.StateQueued, To: execution.StateRunning, Event: execution.EventStarted},
		{From: execution.StateRunning, To: execution.StateWaitingForModel, Event: execution.EventModelRequested},
		{From: execution.StateWaitingForModel, To: execution.StateRunning, Event: execution.EventModelResponded,
			Payload: []byte(`{"text":"saved","finish_reason":"stop"}`)},
	} {
		tr.ExecutionID = x.ID
		if _, err := store.Transition(ctx, tr); err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, x.ID); got.State != execution.StateCompleted || got.Output != "saved" {
		t.Fatalf("got %+v", got)
	}
}

func TestRecoverKeepsApprovalWaits(t *testing.T) {
	cases := map[execution.State]execution.State{
		execution.StateWaitingForApproval: execution.StateWaitingForApproval,
	}
	for state, want := range cases {
		t.Run(string(state), func(t *testing.T) {
			store, engine, x := setup(t, reply("unused"), time.Minute)
			ctx := context.Background()
			for _, tr := range []execution.Transition{
				{From: execution.StateQueued, To: execution.StateRunning, Event: execution.EventStarted},
				{From: execution.StateRunning, To: execution.StateWaitingForTool, Event: "test.wait"},
				{From: execution.StateWaitingForTool, To: state, Event: "test.wait"},
			} {
				tr.ExecutionID = x.ID
				if _, err := store.Transition(ctx, tr); err != nil {
					t.Fatal(err)
				}
			}
			if err := engine.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if got := get(t, store, x.ID).State; got != want {
				t.Fatalf("state = %s, want %s", got, want)
			}
		})
	}
}

func TestCancel(t *testing.T) {
	started := make(chan struct{})
	store, engine, x := setup(t, blocking(started), time.Minute)
	runCtx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	done := make(chan error, 1)
	go func() { done <- engine.Run(runCtx, x.ID) }()
	<-started

	ctx := context.Background()
	if _, err := engine.Cancel(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	interrupt()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, x.ID).State; got != execution.StateCancelled {
		t.Fatalf("state = %s", got)
	}
	if _, err := engine.Cancel(ctx, x.ID); err != nil {
		t.Fatalf("cancelling twice: %v", err)
	}
}

func TestCancelFinished(t *testing.T) {
	_, engine, x := setup(t, reply("done"), time.Minute)
	ctx := context.Background()
	if err := engine.Run(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Cancel(ctx, x.ID); !errors.Is(err, execution.ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
}

func TestPartialAnswerWhileTheModelWrites(t *testing.T) {
	wrote, release := make(chan struct{}), make(chan struct{})
	p := providerFunc(func(_ context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
		req.OnText("half an")
		close(wrote)
		<-release
		return inference.GenerateResponse{Text: "half an answer", FinishReason: inference.FinishStop}, nil
	})
	store, engine, x := setup(t, p, time.Minute)
	done := make(chan error, 1)
	go func() { done <- engine.Run(context.Background(), x.ID) }()
	<-wrote
	if got := engine.Partial(x.ID); got != "half an" {
		t.Errorf("partial = %q", got)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Only the saved answer remains.
	if got, saved := engine.Partial(x.ID), get(t, store, x.ID).Output; got != "" || saved != "half an answer" {
		t.Errorf("partial = %q, saved = %q", got, saved)
	}
}
