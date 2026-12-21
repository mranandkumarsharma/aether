package workflow_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func lane(id string, steps ...workflow.Step) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepLane, Body: steps}
}

func together(id string, lanes ...workflow.Step) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepTogether, Body: lanes}
}

func TestLanesRunAtTheSameTime(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.start(t, "go",
		agentStep("first", "echo", "start"),
		together("both",
			lane("left", agentStep("l1", "echo", "left {{steps.first.output}}"), agentStep("l2", "echo", "{{steps.l1.output}}")),
			lane("right", agentStep("r1", "echo", "right"))),
		agentStep("after", "echo", "{{steps.l2.output}} and {{steps.r1.output}}"))

	// Once the first step is done, both lanes start their first steps in one
	// move: two executions are queued at once.
	for range 10 {
		if err := e.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		queued, _ := e.store.ListExecutions(ctx, execution.StateQueued)
		if len(queued) == 1 {
			if err := e.engine.Run(ctx, queued[0].ID); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if len(queued) == 2 {
			break
		}
	}
	if queued, _ := e.store.ListExecutions(ctx, execution.StateQueued); len(queued) != 2 {
		t.Fatalf("queued at once = %d, want 2 (one each lane)", len(queued))
	}
	run, rows := e.drive(t, id)
	if run.State != workflow.RunCompleted {
		t.Fatalf("run %s: %s %s", run.State, ids(rows), run.Error)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.ID] = r.Output
	}
	if out["after"] != "echo: echo: echo: left echo: start and echo: right" || out["both"] != "every lane is done" {
		t.Fatalf("outputs: %q", out)
	}
}

func TestALaneThatFailsStopsTheOthers(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "go",
		together("both",
			lane("bad", agentStep("b1", "broken", "x"), agentStep("b2", "echo", "never")),
			lane("good", agentStep("g1", "echo", "one"), workflow.Step{ID: "nap", Type: workflow.StepSleepFor, Duration: "1h"}, agentStep("g2", "echo", "never"))),
		agentStep("after", "echo", "never"))
	run, rows := e.drive(t, id)
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, "in lane bad, step b1") {
		t.Fatalf("run %s %q: %s", run.State, run.Error, ids(rows))
	}
	for _, r := range rows {
		if r.ID == "b2" || r.ID == "g2" || r.ID == "after" || r.ID == "nap" {
			t.Errorf("%s ran after a lane failed: %s", r.ID, ids(rows))
		}
	}
}

func TestALaneFailureCanBeHandled(t *testing.T) {
	e := newEnv(t)
	step := together("both", lane("bad", agentStep("b1", "broken", "x")), lane("good", agentStep("g1", "echo", "one")))
	step.OnError = []workflow.Step{agentStep("sorry", "echo", "{{vars.error}}")}
	id := e.start(t, "go", step, agentStep("after", "echo", "on"))
	run, rows := e.drive(t, id)
	if run.State != workflow.RunCompleted || !strings.Contains(ids(rows), "sorry:DONE") || !strings.Contains(ids(rows), "after:DONE") {
		t.Fatalf("run %s %q: %s", run.State, run.Error, ids(rows))
	}
}

func TestLanesThatSleep(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "go", together("both",
		lane("a", workflow.Step{ID: "s1", Type: workflow.StepSleepFor, Duration: "10m"}),
		lane("b", workflow.Step{ID: "s2", Type: workflow.StepSleepFor, Duration: "20m"})))
	if run, _ := e.drive(t, id); run.State != workflow.RunRunning {
		t.Fatalf("before: %s", run.State)
	}
	e.pass(15 * time.Minute)
	if run, rows := e.drive(t, id); run.State != workflow.RunRunning || !strings.Contains(ids(rows), "s1:DONE") {
		t.Fatalf("one woke: %s %s", run.State, ids(rows))
	}
	e.pass(10 * time.Minute)
	if run, rows := e.drive(t, id); run.State != workflow.RunCompleted {
		t.Fatalf("both woke: %s %s", run.State, ids(rows))
	}
}

func TestWhatALaneMayHold(t *testing.T) {
	cases := map[string][]workflow.Step{
		"one lane":       {together("t", lane("a", agentStep("x", "echo", "x")))},
		"not a lane":     {together("t", lane("a", agentStep("x", "echo", "x")), agentStep("y", "echo", "y"))},
		"lane outside":   {lane("a", agentStep("x", "echo", "x"))},
		"approval":       {together("t", lane("a", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "ok?"}), lane("b", agentStep("y", "echo", "y")))},
		"sibling output": {together("t", lane("a", agentStep("x", "echo", "x")), lane("b", agentStep("y", "echo", "{{steps.x.output}}")))},
		"break":          {{ID: "loop", Type: workflow.StepWhile, Condition: &workflow.Condition{All: []workflow.Comparison{{Left: "x", Op: "not_equals", Right: "y"}}}, MaxIterations: 2, Body: []workflow.Step{together("t", lane("a", workflow.Step{ID: "out", Type: workflow.StepBreak}), lane("b", agentStep("y", "echo", "y")))}}},
	}
	for name, steps := range cases {
		if _, err := workflow.New("flow", steps); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCancellingARunStopsEveryLane(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.start(t, "go", together("both",
		lane("left", agentStep("l1", "echo", "left")),
		lane("right", agentStep("r1", "echo", "right"))))
	if err := e.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	queued, _ := e.store.ListExecutions(ctx, execution.StateQueued)
	if len(queued) != 2 {
		t.Fatalf("queued = %d, want one a lane", len(queued))
	}
	stopped, err := e.store.CancelRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 2 {
		t.Fatalf("cancelled %d executions, want both lanes'", len(stopped))
	}
	for _, x := range queued {
		if got, _ := e.store.GetExecution(ctx, x.ID); got.State != execution.StateCancelled {
			t.Errorf("execution %s is %s", x.ID, got.State)
		}
	}
}
