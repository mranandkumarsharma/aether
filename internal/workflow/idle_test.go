package workflow_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/storage/sqlite"
	"aether/internal/workflow"
)

// counting counts how often the runner reads every active run.
type counting struct {
	*sqlite.Store
	reads atomic.Int32
}

func (c *counting) ActiveRuns(ctx context.Context) ([]workflow.Run, error) {
	c.reads.Add(1)
	return c.Store.ActiveRuns(ctx)
}

func TestAnIdleRunnerDoesNotReadEveryRun(t *testing.T) {
	e := newEnv(t)
	store := &counting{Store: e.store}
	r := workflow.NewRunner(store, e.engine, func() {}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.UseClock(func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now })
	// A run waiting for a person: nothing to do until someone answers.
	id := e.start(t, "x", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go?"})
	ctx := context.Background()
	tick := func() {
		t.Helper()
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	tick() // its own write moved the version: one more full pass
	before := store.reads.Load()
	for range 10 {
		tick()
	}
	if got := store.reads.Load() - before; got != 0 {
		t.Errorf("idle passes read every run %d times", got)
	}
	// Time alone brings a full pass, for sleeps and limits.
	e.pass(3 * time.Second)
	tick()
	if store.reads.Load() == before {
		t.Error("no full pass after the idle time")
	}
	// A change brings one at once: the approval moves the run on.
	if err := workflow.Decide(ctx, e.store, id, "ok", true); err != nil {
		t.Fatal(err)
	}
	tick()
	run, _, err := e.store.GetRun(ctx, id)
	if err != nil || run.State != workflow.RunCompleted {
		t.Errorf("after approving: %s %v", run.State, err)
	}
}
