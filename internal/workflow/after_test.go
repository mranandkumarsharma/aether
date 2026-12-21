package workflow_test

import (
	"context"
	"testing"

	"aether/internal/workflow"
)

func (e *env) saveTriggered(t *testing.T, name string, triggers []workflow.Trigger, steps ...workflow.Step) workflow.Definition {
	t.Helper()
	d, err := workflow.New(name, steps, triggers...)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func runsOf(t *testing.T, e *env, name string) []workflow.Run {
	t.Helper()
	var out []workflow.Run
	for _, r := range e.runs(t) {
		if d, err := e.store.GetWorkflow(context.Background(), r.WorkflowID); err == nil && d.Name == name {
			out = append(out, r)
		}
	}
	return out
}

func TestAfterTriggersStartWhenAWorkflowEnds(t *testing.T) {
	e := newEnv(t)
	first := e.save(t, "first", agentStep("a", "echo", "{{input}}"))
	e.saveTriggered(t, "second", []workflow.Trigger{{ID: "after1", Type: workflow.TriggerAfter, Workflow: "first", Enabled: true}},
		agentStep("b", "echo", "then {{input}}"))
	e.saveTriggered(t, "on-failure", []workflow.Trigger{{ID: "after1", Type: workflow.TriggerAfter, Workflow: "first", On: "failed", Enabled: true}},
		agentStep("c", "echo", "it failed"))
	e.saveTriggered(t, "switched-off", []workflow.Trigger{{ID: "after1", Type: workflow.TriggerAfter, Workflow: "first"}},
		agentStep("d", "echo", "x"))

	run, _ := e.drive(t, e.begin(t, first, "hello"))
	if run.State != workflow.RunCompleted {
		t.Fatalf("first: %s", run.State)
	}
	seconds := runsOf(t, e, "second")
	if len(seconds) != 1 || seconds[0].Input != "echo: hello" || seconds[0].TriggerID != "after1" {
		t.Fatalf("second runs = %+v", seconds)
	}
	if got, _ := e.drive(t, seconds[0].ID); got.State != workflow.RunCompleted {
		t.Errorf("second: %s", got.State)
	}
	if n := len(runsOf(t, e, "on-failure")) + len(runsOf(t, e, "switched-off")); n != 0 {
		t.Errorf("%d runs that should not have started", n)
	}
}

func TestAfterTriggersCannotLoopForEver(t *testing.T) {
	e := newEnv(t)
	// ping follows pong and pong follows ping.
	ping := e.saveTriggered(t, "ping", []workflow.Trigger{{ID: "t", Type: workflow.TriggerAfter, Workflow: "pong", Enabled: true}}, agentStep("a", "echo", "x"))
	e.saveTriggered(t, "pong", []workflow.Trigger{{ID: "t", Type: workflow.TriggerAfter, Workflow: "ping", Enabled: true}}, agentStep("b", "echo", "x"))
	e.drive(t, e.begin(t, ping, "go"))
	for range 10 {
		for _, r := range e.runs(t) {
			e.drive(t, r.ID)
		}
	}
	if n := len(e.runs(t)); n > 5 {
		t.Errorf("the chain ran %d runs", n)
	}
}

func TestAfterTriggersAreChecked(t *testing.T) {
	step := []workflow.Step{agentStep("a", "echo", "x")}
	for _, tr := range []workflow.Trigger{
		{ID: "t", Type: workflow.TriggerAfter},
		{ID: "t", Type: workflow.TriggerAfter, Workflow: "x", On: "sometimes"},
		{ID: "t", Type: workflow.TriggerAfter, Workflow: "x", Input: "y"},
		{ID: "t", Type: workflow.TriggerTimer, Every: "1h", Workflow: "x"},
	} {
		if _, err := workflow.New("f", step, tr); err == nil {
			t.Errorf("accepted %+v", tr)
		}
	}
}
