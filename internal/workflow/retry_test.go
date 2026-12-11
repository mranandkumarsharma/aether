package workflow_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func withRetry(s workflow.Step, max int, wait string) workflow.Step {
	s.Retry = &workflow.Retry{Max: max, Wait: wait}
	return s
}

func executionsIn(t *testing.T, e *env, state execution.State) int {
	t.Helper()
	list, err := e.store.ListExecutions(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func TestRetryWaitsThenTriesAgainUntilTheLimit(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", withRetry(agentStep("ask", "broken", "hi"), 2, "5s"))
	run, steps := e.drive(t, id)
	if run.State != workflow.RunRunning || ids(steps) != "ask:SLEEPING" || !strings.Contains(steps[0].Error, "try 1 of 3 failed") {
		t.Fatalf("run = %s, steps = %s %q", run.State, ids(steps), steps[0].Error)
	}
	// It waits out the pause, and a restart in between changes nothing.
	e.pass(4 * time.Second)
	e.runner = e.newRunner()
	if _, steps = e.drive(t, id); ids(steps) != "ask:SLEEPING" || executionsIn(t, e, execution.StateFailed) != 1 {
		t.Fatalf("tried early: %s", ids(steps))
	}
	e.pass(2 * time.Second)
	if _, steps = e.drive(t, id); ids(steps) != "ask:SLEEPING" || !strings.Contains(steps[0].Error, "try 2 of 3 failed") ||
		executionsIn(t, e, execution.StateFailed) != 2 {
		t.Fatalf("steps = %s %q", ids(steps), steps[0].Error)
	}
	e.pass(5 * time.Second)
	run, steps = e.drive(t, id)
	if run.State != workflow.RunFailed || ids(steps) != "ask:FAILED" || executionsIn(t, e, execution.StateFailed) != 3 {
		t.Fatalf("run = %s %q, steps = %s, failed executions %d", run.State, run.Error, ids(steps), executionsIn(t, e, execution.StateFailed))
	}
}

func TestRetrySucceedsWhenTheCauseGoes(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", withRetry(toolStep("load", "read_file", map[string]any{"path": "docs/later.txt"}), 3, "1s"),
		agentStep("after", "echo", "{{steps.load.output}}"))
	if _, steps := e.drive(t, id); ids(steps) != "load:SLEEPING" {
		t.Fatalf("steps = %s", ids(steps))
	}
	if err := os.WriteFile(filepath.Join(e.docs, "later.txt"), []byte("here"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.pass(time.Second)
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "load:DONE after:DONE" || steps[0].Error != "" {
		t.Fatalf("run = %s %q, steps = %s", run.State, run.Error, ids(steps))
	}
}

func TestRetryGoesToTheHandlerWhenTriesRunOut(t *testing.T) {
	e := newEnv(t)
	ask := withRetry(agentStep("ask", "broken", "hi"), 1, "1s")
	ask.OnError = []workflow.Step{agentStep("sorry", "echo", "gave up")}
	id := e.start(t, "x", ask)
	e.drive(t, id)
	e.pass(time.Second)
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "ask:FAILED sorry:DONE" {
		t.Fatalf("run = %s %q, steps = %s", run.State, run.Error, ids(steps))
	}
}

func TestRetryNeverRepeatsAChange(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	save := withRetry(toolStep("save", "write_file", map[string]any{"path": "docs/out.txt", "content": "x"}), 3, "1s")
	id := e.start(t, "x", save)
	_, steps := e.drive(t, id)
	approvals, err := e.store.ListApprovals(ctx, steps[0].ExecutionID)
	if err != nil || len(approvals) != 1 {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
	// Saying no is an answer, not a fault, so the person is not asked again.
	if _, err := e.engine.Decide(ctx, approvals[0].ID, false); err != nil {
		t.Fatal(err)
	}
	e.pass(time.Minute)
	run, steps := e.drive(t, id)
	if run.State != workflow.RunFailed || ids(steps) != "save:FAILED" {
		t.Fatalf("run = %s %q, steps = %s", run.State, run.Error, ids(steps))
	}
	if n := executionsIn(t, e, execution.StateFailed) + executionsIn(t, e, execution.StateCancelled); n != 1 {
		t.Fatalf("%d executions ended, want 1", n)
	}
}

func TestRetryingRunCanBeCancelled(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", withRetry(agentStep("ask", "broken", "hi"), 2, "1h"))
	e.drive(t, id)
	if _, err := e.store.CancelRun(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	e.pass(2 * time.Hour)
	if run, _ := e.drive(t, id); run.State != workflow.RunCancelled || executionsIn(t, e, execution.StateFailed) != 1 {
		t.Fatalf("run = %s", run.State)
	}
}

func TestRetryIsChecked(t *testing.T) {
	good := agentStep("a", "echo", "hi")
	for name, s := range map[string]workflow.Step{
		"no tries":        withRetry(good, 0, ""),
		"too many":        withRetry(good, 6, ""),
		"too short":       withRetry(good, 1, "100ms"),
		"too long":        withRetry(good, 1, "2h"),
		"not a time":      withRetry(good, 1, "soon"),
		"on a sleep step": withRetry(workflow.Step{ID: "n", Type: workflow.StepSleepFor, Duration: "1m"}, 1, ""),
	} {
		if _, err := workflow.New("flow", []workflow.Step{s}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, s := range []workflow.Step{withRetry(good, 1, ""), withRetry(good, 5, "1h"), withRetry(good, 2, "1s")} {
		if _, err := workflow.New("flow", []workflow.Step{s}); err != nil {
			t.Errorf("%+v: %v", s.Retry, err)
		}
	}
}
