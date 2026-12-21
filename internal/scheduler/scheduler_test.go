package scheduler

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"aether/internal/execution"
)

// fakeEngine blocks each run until its context ends or release is signalled.
type fakeEngine struct {
	mu          sync.Mutex
	queued      []string
	started     chan string
	interrupted chan string
	release     chan struct{}
	// workflow lists the executions that are steps of a workflow run.
	workflow map[string]bool
}

func (f *fakeEngine) ExecutionSources(_ context.Context, ids []string) (map[string]execution.Source, error) {
	out := map[string]execution.Source{}
	for _, id := range ids {
		if f.workflow[id] {
			out[id] = execution.Source{Kind: execution.SourceWorkflow, ID: "run_1"}
		}
	}
	return out, nil
}

func (f *fakeEngine) ListExecutions(context.Context, ...execution.State) ([]execution.Execution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []execution.Execution
	for _, id := range f.queued {
		out = append(out, execution.Execution{ID: id})
	}
	return out, nil
}

func (f *fakeEngine) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, q := range f.queued {
		if q == id {
			f.queued = append(f.queued[:i], f.queued[i+1:]...)
			return
		}
	}
}

func (f *fakeEngine) Run(ctx context.Context, id string) error {
	f.started <- id
	select {
	case <-ctx.Done():
		f.interrupted <- id
	case <-f.release:
		f.remove(id)
	}
	return nil
}

func (f *fakeEngine) Cancel(_ context.Context, id string) (execution.Execution, error) {
	f.remove(id)
	return execution.Execution{ID: id}, nil
}

func receive(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		return ""
	}
}

func TestBoundedConcurrencyCancelAndShutdown(t *testing.T) {
	f := &fakeEngine{
		queued:      []string{"a", "b", "c", "d"},
		started:     make(chan string, 10),
		interrupted: make(chan string, 10),
		release:     make(chan struct{}),
	}
	s := New(f, f, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, shutdown := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()

	first := map[string]bool{receive(t, f.started): true, receive(t, f.started): true}
	if !first["a"] || !first["b"] {
		t.Fatalf("started %v, want the two oldest", first)
	}
	s.Wake()
	select {
	case id := <-f.started:
		t.Fatalf("started %s beyond the limit", id)
	case <-time.After(100 * time.Millisecond):
	}

	if _, err := s.Cancel(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if id := receive(t, f.interrupted); id != "a" {
		t.Fatalf("interrupted %s", id)
	}
	if id := receive(t, f.started); id != "c" {
		t.Fatalf("started %s after cancel", id)
	}
	f.release <- struct{}{}
	receive(t, f.started)

	shutdown()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("scheduler did not stop")
	}
	if got := len(f.interrupted); got != 2 {
		t.Fatalf("interrupted on shutdown = %d, want 2", got)
	}
}

func TestAPersonIsNeverStuckBehindAWorkflow(t *testing.T) {
	f := &fakeEngine{
		// Two workflow steps were queued before a chat turn.
		queued:      []string{"wf1", "wf2", "chat"},
		workflow:    map[string]bool{"wf1": true, "wf2": true},
		started:     make(chan string, 10),
		interrupted: make(chan string, 10),
		release:     make(chan struct{}),
	}
	s := New(f, f, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, shutdown := context.WithCancel(context.Background())
	defer shutdown()
	go s.Run(ctx)

	// The chat goes first, and the workflow steps get only one of two slots.
	started := map[string]bool{receive(t, f.started): true, receive(t, f.started): true}
	if !started["chat"] || !started["wf1"] {
		t.Fatalf("started %v, want the chat and the oldest workflow step", started)
	}
	s.Wake()
	select {
	case id := <-f.started:
		t.Fatalf("started %s in the slot kept for a person", id)
	case <-time.After(100 * time.Millisecond):
	}
	// With one slot only, workflow steps may use it: nothing is kept back.
	g := &fakeEngine{queued: []string{"wf"}, workflow: map[string]bool{"wf": true},
		started: make(chan string, 1), interrupted: make(chan string, 1), release: make(chan struct{})}
	one := New(g, g, 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	go one.Run(ctx)
	if id := receive(t, g.started); id != "wf" {
		t.Fatalf("with one slot, started %s", id)
	}
}
