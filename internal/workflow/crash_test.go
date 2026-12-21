package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/storage/sqlite"
	"aether/internal/workflow"
)

var errCrash = errors.New("the runner died here")

// crashing kills the runner at its k-th move: before the move is committed,
// or just after. From then on every move fails, as a dead process makes none.
type crashing struct {
	*sqlite.Store
	k, moves int
	after    bool
	dead     bool
}

func (c *crashing) Advance(ctx context.Context, a workflow.Advance) error {
	if c.dead {
		return errCrash
	}
	c.moves++
	if c.moves < c.k {
		return c.Store.Advance(ctx, a)
	}
	c.dead = true
	if c.after {
		if err := c.Store.Advance(ctx, a); err != nil {
			return err
		}
	}
	return errCrash
}

// crashWorkflow touches each kind of move: an agent step, a loop, a child
// run, parallel runs, lanes, and the end.
func crashWorkflow(t *testing.T, e *env) workflow.Definition {
	t.Helper()
	e.save(t, "leaf", agentStep("l", "echo", "leaf {{input}}"))
	return e.save(t, "tree",
		agentStep("first", "echo", "{{input}}"),
		workflow.Step{ID: "each", Type: workflow.StepForEach, Items: "a\nb", Format: "lines", Body: []workflow.Step{
			agentStep("inner", "echo", "{{vars.item}}"),
		}},
		inside("child", "leaf", "one"),
		parallel("fan", workflow.Branch{Workflow: "leaf", Input: "two"}, workflow.Branch{Workflow: "leaf", Input: "three"}),
		together("both",
			lane("left", agentStep("l1", "echo", "left"), agentStep("l2", "echo", "{{steps.l1.output}}")),
			lane("right", agentStep("r1", "echo", "right"))),
		agentStep("last", "echo", "done {{steps.first.output}} {{steps.l2.output}}"))
}

// finish drives every run with runner r until nothing moves.
func finish(t *testing.T, e *env, r *workflow.Runner) {
	t.Helper()
	ctx := context.Background()
	for range 60 {
		if err := r.Tick(ctx); err != nil && !errors.Is(err, errCrash) {
			t.Fatal(err)
		}
		queued, err := e.store.ListExecutions(ctx, execution.StateQueued)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range queued {
			if err := e.engine.Run(ctx, x.ID); err != nil {
				t.Fatal(err)
			}
		}
		e.pass(3 * time.Second)
	}
}

// outcome is what a run of tree ended as: its state, its step records, and
// how many executions and runs were started in all.
func outcome(t *testing.T, e *env, id string) string {
	t.Helper()
	ctx := context.Background()
	run, steps, err := e.store.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var execs int
	for _, s := range []execution.State{execution.StateCompleted, execution.StateFailed, execution.StateCancelled, execution.StateQueued} {
		xs, err := e.store.ListExecutions(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		execs += len(xs)
	}
	var out []string
	for _, s := range steps {
		out = append(out, s.ID+":"+string(s.State)+"="+s.Output)
	}
	return fmt.Sprintf("%s | %s | runs %d | executions %d", run.State, strings.Join(out, " "), len(e.runs(t)), execs)
}

func TestARunSurvivesTheRunnerDyingAtEveryMove(t *testing.T) {
	// The run with no crash, to compare against.
	ref := newEnv(t)
	refID := ref.begin(t, crashWorkflow(t, ref), "go")
	finish(t, ref, ref.newRunner())
	want := outcome(t, ref, refID)
	if !strings.HasPrefix(want, "COMPLETED") {
		t.Fatalf("the run does not complete without a crash: %s", want)
	}

	for k := 1; ; k++ {
		for _, after := range []bool{false, true} {
			e := newEnv(t)
			id := e.begin(t, crashWorkflow(t, e), "go")
			c := &crashing{Store: e.store, k: k, after: after}
			dying := workflow.NewRunner(c, e.engine, func() {}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			dying.UseClock(func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now })
			finish(t, e, dying)
			if !c.dead {
				// k is past the last move: every boundary has been tried.
				if k < 8 {
					t.Fatalf("only %d moves; the workflow is too small to test", k)
				}
				t.Logf("the runner died before and after each of %d moves; every run ended as without a crash", k-1)
				return
			}
			// Aether starts again: a new runner on the same database.
			finish(t, e, e.newRunner())
			if got := outcome(t, e, id); got != want {
				t.Fatalf("dying %s move %d:\n got  %s\n want %s", map[bool]string{false: "before", true: "after"}[after], k, got, want)
			}
		}
	}
}
