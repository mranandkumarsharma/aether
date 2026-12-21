package workflow_test

import (
	"context"
	"testing"

	"aether/internal/workflow"
)

func TestADeniedApprovalCanGoAnotherWay(t *testing.T) {
	ctx := context.Background()
	gate := workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "send it?",
		Else: []workflow.Step{agentStep("instead", "echo", "keep a draft")}}
	steps := []workflow.Step{gate, agentStep("after", "echo", "it was {{steps.ok.output}}")}

	// Denied: its own steps run, then the rest; the run completes.
	e := newEnv(t)
	id := e.start(t, "x", steps...)
	e.drive(t, id)
	if err := workflow.Decide(ctx, e.store, id, "ok", false); err != nil {
		t.Fatal(err)
	}
	run, rows := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(rows) != "ok:DONE instead:DONE after:DONE" || rows[2].Output != "echo: it was denied" {
		t.Fatalf("denied: run %s %q, steps %s %q", run.State, run.Error, ids(rows), rows[len(rows)-1].Output)
	}

	// Approved: its own steps are skipped.
	e = newEnv(t)
	id = e.start(t, "x", steps...)
	e.drive(t, id)
	if err := workflow.Decide(ctx, e.store, id, "ok", true); err != nil {
		t.Fatal(err)
	}
	if run, rows = e.drive(t, id); run.State != workflow.RunCompleted || ids(rows) != "ok:DONE after:DONE" || rows[1].Output != "echo: it was approved" {
		t.Fatalf("approved: run %s, steps %s", run.State, ids(rows))
	}

	// With no "if denied" steps, a no still stops the run, as before.
	e = newEnv(t)
	id = e.start(t, "x", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go?"}, agentStep("after", "echo", "x"))
	e.drive(t, id)
	if err := workflow.Decide(ctx, e.store, id, "ok", false); err != nil {
		t.Fatal(err)
	}
	if run, _ = e.drive(t, id); run.State != workflow.RunCancelled {
		t.Errorf("no else: %s", run.State)
	}
}
