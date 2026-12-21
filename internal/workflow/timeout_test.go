package workflow_test

import (
	"strings"
	"testing"
	"time"

	"aether/internal/workflow"
)

func TestPeopleAreWaitedForOnlySoLong(t *testing.T) {
	// An approval with no decision in time counts as denied.
	e := newEnv(t)
	id := e.start(t, "x",
		workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "send?", Duration: "10m",
			Else: []workflow.Step{agentStep("instead", "echo", "kept a draft")}},
		agentStep("after", "echo", "{{steps.ok.output}}"))
	e.drive(t, id)
	e.pass(9 * time.Minute)
	if run, _ := e.drive(t, id); run.State != workflow.RunWaiting {
		t.Fatalf("stopped waiting early: %s", run.State)
	}
	e.pass(2 * time.Minute)
	run, rows := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(rows) != "ok:DONE instead:DONE after:DONE" ||
		rows[0].Error != "no decision in time" || rows[2].Output != "echo: denied" {
		t.Fatalf("approval timed out: run %s, steps %s %q", run.State, ids(rows), rows[0].Error)
	}

	// A question takes its default answer.
	e = newEnv(t)
	id = e.start(t, "x",
		workflow.Step{ID: "q", Type: workflow.StepAsk, Message: "tone?", Options: []string{"formal", "friendly"},
			Name: "tone", Duration: "1h", Value: "friendly"},
		agentStep("write", "echo", "a {{vars.tone}} reply"))
	e.drive(t, id)
	e.pass(61 * time.Minute)
	if run, rows = e.drive(t, id); run.State != workflow.RunCompleted || rows[1].Output != "echo: a friendly reply" {
		t.Fatalf("default answer: run %s, steps %s", run.State, ids(rows))
	}

	// With no default, the step fails, and the run with it.
	e = newEnv(t)
	id = e.start(t, "x", workflow.Step{ID: "q", Type: workflow.StepAsk, Message: "name?", Name: "who", Duration: "5m"})
	e.drive(t, id)
	e.pass(6 * time.Minute)
	if run, rows = e.drive(t, id); run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, "no answer in time") {
		t.Fatalf("no default: run %s %q, steps %s", run.State, run.Error, ids(rows))
	}

	// Answered in time: the limit no longer matters.
	e = newEnv(t)
	id = e.start(t, "x", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go?", Duration: "5m"})
	e.drive(t, id)
	if err := workflow.Decide(t.Context(), e.store, id, "ok", true); err != nil {
		t.Fatal(err)
	}
	e.pass(time.Hour)
	if run, _ = e.drive(t, id); run.State != workflow.RunCompleted {
		t.Fatalf("answered in time: %s", run.State)
	}
}

func TestWaitLimitsAreChecked(t *testing.T) {
	for _, s := range []workflow.Step{
		{ID: "a", Type: workflow.StepApproval, Message: "x", Duration: "10s"},
		{ID: "a", Type: workflow.StepAsk, Message: "x", Name: "v", Value: "yes"},
		{ID: "a", Type: workflow.StepAsk, Message: "x", Name: "v", Options: []string{"a", "b"}, Duration: "1h", Value: "c"},
	} {
		if _, err := workflow.New("f", []workflow.Step{s}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}
