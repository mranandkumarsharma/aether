package workflow_test

import (
	"context"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/storage/sqlite"
	"aether/internal/workflow"
)

// counting counts how often the runner reads a run in full.
type counting struct {
	*sqlite.Store
	reads atomic.Int32
}

func (c *counting) GetRun(ctx context.Context, id string) (workflow.Run, []workflow.RunStep, error) {
	c.reads.Add(1)
	return c.Store.GetRun(ctx, id)
}

func TestTheRunnerReadsOnlyRunsThatAreDue(t *testing.T) {
	e := newEnv(t)
	store := &counting{Store: e.store}
	r := workflow.NewRunner(store, e.engine, func() {}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.UseClock(func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now })
	ctx := context.Background()
	tick := func() {
		t.Helper()
		if err := r.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	reads := func(do func()) int32 {
		before := store.reads.Load()
		do()
		return store.reads.Load() - before
	}
	tenTicks := func() {
		for range 10 {
			tick()
		}
	}

	// A run waiting for a person, one waiting on an execution, one asleep.
	asking := e.start(t, "x", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go?"})
	working := e.start(t, "x", agentStep("a", "echo", "hi"), agentStep("b", "echo", "{{steps.a.output}}"))
	sleeping := e.start(t, "x", workflow.Step{ID: "nap", Type: workflow.StepSleepFor, Duration: "40s"})
	tick() // the first pass is the sweep, and every new run is due

	// Nothing happens: no run is read at all.
	if n := reads(tenTicks); n != 0 {
		t.Errorf("idle passes read runs %d times", n)
	}
	// The execution ends: only the run waiting on it is read, and moves on.
	queued, _ := e.store.ListExecutions(ctx, execution.StateQueued)
	if len(queued) != 1 {
		t.Fatalf("queued = %d", len(queued))
	}
	if err := e.engine.Run(ctx, queued[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := reads(tick); n != 1 {
		t.Errorf("after the execution ended, %d runs read, want 1", n)
	}
	// A sleep is read when it is due, not before. (All of this is within the
	// minute between sweeps.)
	e.pass(20 * time.Second)
	if n := reads(tick); n != 0 {
		t.Errorf("a sleep was read early: %d", n)
	}
	e.pass(25 * time.Second)
	if n := reads(tick); n != 1 {
		t.Errorf("a sleep that is due: %d reads, want 1", n)
	}
	if run, _, _ := e.store.GetRun(ctx, sleeping); run.State != workflow.RunCompleted {
		t.Errorf("the sleep: %s", run.State)
	}
	// An answer makes its run due at once.
	if err := workflow.Decide(ctx, e.store, asking, "ok", true); err != nil {
		t.Fatal(err)
	}
	if n := reads(tick); n != 1 {
		t.Errorf("after the answer, %d runs read, want 1", n)
	}
	if run, _, _ := e.store.GetRun(ctx, asking); run.State != workflow.RunCompleted {
		t.Errorf("after approving: %s", run.State)
	}
	// Once a minute, a sweep reads every active run anyway: the safety net.
	e.pass(2 * time.Minute)
	if n := reads(tick); n != 1 {
		t.Errorf("the sweep read %d runs, want the 1 still active", n)
	}
	if run, _, _ := e.store.GetRun(ctx, working); run.State != workflow.RunRunning {
		t.Errorf("the working run: %s", run.State)
	}
}
