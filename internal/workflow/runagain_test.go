package workflow_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func TestAFailedRunGoesOnFromItsFailedStep(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.start(t, "x",
		agentStep("first", "echo", "warm up"),
		toolStep("load", "read_file", map[string]any{"path": "docs/later.txt"}),
		agentStep("after", "echo", "{{steps.first.output}} then {{steps.load.output}}"))
	run, rows := e.drive(t, id)
	if run.State != workflow.RunFailed || ids(rows) != "first:DONE load:FAILED" {
		t.Fatalf("first try: %s, %s", run.State, ids(rows))
	}
	// Nothing changed yet: it fails at the same step again.
	if err := workflow.RunAgain(ctx, e.store, id); err != nil {
		t.Fatal(err)
	}
	if run, rows = e.drive(t, id); run.State != workflow.RunFailed || ids(rows) != "first:DONE load:FAILED load:FAILED" {
		t.Fatalf("second try: %s, %s", run.State, ids(rows))
	}
	// The cause is fixed: it goes on from there, without running first again.
	if err := os.WriteFile(filepath.Join(e.docs, "later.txt"), []byte("here"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := workflow.RunAgain(ctx, e.store, id); err != nil {
		t.Fatal(err)
	}
	run, rows = e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(rows) != "first:DONE load:FAILED load:FAILED load:DONE after:DONE" ||
		rows[4].Output != "echo: echo: warm up then here" || run.Error != "" {
		t.Fatalf("third try: %s %q, %s", run.State, run.Error, ids(rows))
	}
	// Agent steps: first ran once, after once.
	if n := executionsIn(t, e, execution.StateCompleted); n != 3 {
		t.Errorf("completed executions = %d, want first, load, after", n)
	}
	// Only a failed run goes on again.
	if err := workflow.RunAgain(ctx, e.store, id); !errors.Is(err, workflow.ErrConflict) {
		t.Errorf("a completed run went again: %v", err)
	}
}

func TestStepsAreTimed(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", agentStep("a", "echo", "one"), agentStep("b", "echo", "two"))
	run, rows := e.drive(t, id)
	if run.State != workflow.RunCompleted {
		t.Fatalf("run %s", run.State)
	}
	for _, s := range rows {
		if s.StartedAt.IsZero() || s.FinishedAt.IsZero() || s.FinishedAt.Before(s.StartedAt) {
			t.Errorf("step %s: started %v, finished %v", s.ID, s.StartedAt, s.FinishedAt)
		}
	}
	if rows[1].StartedAt.Before(rows[0].StartedAt) {
		t.Error("the second step started before the first")
	}
}
