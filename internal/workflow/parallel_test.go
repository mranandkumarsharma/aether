package workflow_test

import (
	"strings"
	"testing"

	"aether/internal/workflow"
)

func parallel(id string, branches ...workflow.Branch) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepParallel, Branches: branches}
}

func TestParallelRunsBranchesAtOnceAndWaitsForAll(t *testing.T) {
	e := newEnv(t)
	e.save(t, "left", agentStep("l", "echo", "left {{input}}"))
	e.save(t, "right", agentStep("r", "echo", "right {{input}}"))
	parent := e.save(t, "both",
		parallel("fan", workflow.Branch{Workflow: "left", Input: "{{input}}"}, workflow.Branch{Workflow: "right", Input: "{{input}}!"}),
		agentStep("after", "echo", "got {{steps.fan.output}}"))
	id := e.begin(t, parent, "x")

	// One step of the runner starts both runs together.
	if err := e.runner.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if kids := childrenOf(t, e, id); len(kids) != 2 {
		t.Fatalf("children = %d", len(kids))
	}
	run, rows := e.drive(t, id)
	if run.State != workflow.RunCompleted {
		t.Fatalf("run %s, rows %+v", run.State, rows)
	}
	if rows[0].Output != `["echo: left x","echo: right x!"]` || len(rows[0].ChildRuns()) != 2 {
		t.Errorf("parallel step = %+v", rows[0])
	}
	if !strings.Contains(rows[1].Output, `got ["echo: left x","echo: right x!"]`) {
		t.Errorf("after = %q", rows[1].Output)
	}
}

func TestAFailedBranchStopsTheOthers(t *testing.T) {
	e := newEnv(t)
	e.save(t, "breaks", agentStep("b", "broken", "x"))
	// This one waits for a person, so it is still going when the other fails.
	e.save(t, "waits", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	parent := e.save(t, "both",
		parallel("fan", workflow.Branch{Workflow: "waits", Input: "x"}, workflow.Branch{Workflow: "breaks", Input: "x"}))
	id := e.begin(t, parent, "x")
	run, rows := e.drive(t, id)
	if run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, "branch 2 ended FAILED") {
		t.Fatalf("run %s, rows %+v", run.State, rows)
	}
	for _, kid := range childrenOf(t, e, id) {
		if !kid.State.Terminal() {
			t.Errorf("child %s is still %s", kid.ID, kid.State)
		}
	}
}

func TestParallelIsChecked(t *testing.T) {
	for _, s := range []workflow.Step{
		parallel("p", workflow.Branch{Workflow: "a", Input: "x"}),
		parallel("p", workflow.Branch{Workflow: "a", Input: "x"}, workflow.Branch{Workflow: "Bad Name", Input: "x"}),
		parallel("p", workflow.Branch{Workflow: "a", Input: "x"}, workflow.Branch{Workflow: "b"}),
	} {
		if _, err := workflow.New("f", []workflow.Step{s}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	// A branch naming a workflow that does not exist fails the step when it runs.
	e := newEnv(t)
	e.save(t, "real", agentStep("a", "echo", "x"))
	parent := e.save(t, "p", parallel("fan", workflow.Branch{Workflow: "real", Input: "x"}, workflow.Branch{Workflow: "missing", Input: "x"}))
	run, rows := e.drive(t, e.begin(t, parent, "x"))
	if run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, `no workflow named "missing"`) || len(childrenOf(t, e, run.ID)) != 0 {
		t.Errorf("run %s, rows %+v", run.State, rows)
	}
}
