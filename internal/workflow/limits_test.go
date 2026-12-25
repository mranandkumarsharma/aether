package workflow_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"aether/internal/workflow"
)

// limited stores a workflow with limits.
func (e *env) limited(t *testing.T, l workflow.Limits, steps ...workflow.Step) workflow.Definition {
	t.Helper()
	d, err := workflow.New("limited", steps)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = d.WithLimits(l); err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRunStopsAfterItsTimeLimit(t *testing.T) {
	e := newEnv(t)
	d := e.limited(t, workflow.Limits{MaxMinutes: 30}, workflow.Step{ID: "nap", Type: workflow.StepSleepFor, Duration: "2h"})
	id := e.begin(t, d, "x")
	if run, _ := e.drive(t, id); run.State != workflow.RunRunning {
		t.Fatalf("run = %s", run.State)
	}
	e.pass(29 * time.Minute)
	if run, _ := e.drive(t, id); run.State != workflow.RunRunning {
		t.Fatalf("stopped early: %s %q", run.State, run.Error)
	}
	e.pass(2 * time.Minute)
	run, _ := e.drive(t, id)
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, "after 30 minutes") {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
}

func TestRunWaitingForAPersonIsHeldToItsLimitToo(t *testing.T) {
	e := newEnv(t)
	d := e.limited(t, workflow.Limits{MaxMinutes: 10}, workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	id := e.begin(t, d, "x")
	if run, _ := e.drive(t, id); run.State != workflow.RunWaiting {
		t.Fatalf("run = %s", run.State)
	}
	e.pass(11 * time.Minute)
	if run, _ := e.drive(t, id); run.State != workflow.RunFailed {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
	// What is not limited waits as long as it must.
	d = e.save(t, "unlimited", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	id = e.begin(t, d, "x")
	e.drive(t, id)
	e.pass(72 * time.Hour)
	if run, _ := e.drive(t, id); run.State != workflow.RunWaiting {
		t.Fatalf("run = %s", run.State)
	}
}

func TestRunStopsAfterItsTokenLimit(t *testing.T) {
	e := newEnv(t)
	// Each answer of the stand-in model is reported as 150 tokens.
	d := e.limited(t, workflow.Limits{MaxTokens: 1000},
		agentStep("one", "echo", "a"), agentStep("two", "echo", "b"), agentStep("three", "echo", "c"))
	id := e.begin(t, d, "x")
	if run, steps := e.drive(t, id); run.State != workflow.RunCompleted || len(steps) != 3 {
		t.Fatalf("run = %s %q, %d steps", run.State, run.Error, len(steps))
	}
	if used, err := e.store.RunTokens(context.Background(), id); err != nil || used != 450 {
		t.Fatalf("used %d, %v", used, err)
	}
	// With room for two answers, the third is not started.
	d = e.limited(t, workflow.Limits{MaxTokens: 1000},
		agentStep("one", "echo", "a"), agentStep("two", "echo", "b"), agentStep("three", "echo", "c"), agentStep("four", "echo", "d"),
		agentStep("five", "echo", "e"), agentStep("six", "echo", "f"), agentStep("seven", "echo", "g"))
	id = e.begin(t, d, "x")
	run, steps := e.drive(t, id)
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, "over the limit of 1000") || len(steps) != 7 {
		t.Fatalf("run = %s %q, %d steps", run.State, run.Error, len(steps))
	}
}

func TestStoppedRunCancelsWhatItStarted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.save(t, "child", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	d := e.limited(t, workflow.Limits{MaxMinutes: 5}, inside("sub", "child", "x"))
	id := e.begin(t, d, "x")
	e.drive(t, id)
	e.pass(6 * time.Minute)
	run, _ := e.drive(t, id)
	kids := childrenOf(t, e, id)
	if run.State != workflow.RunFailed || len(kids) != 1 || kids[0].State != workflow.RunCancelled {
		t.Fatalf("run = %s, children = %+v", run.State, kids)
	}
	if _, err := e.store.FailRun(ctx, id, "again"); err == nil {
		t.Fatal("failed a run that had finished")
	}
}

func TestLimitsAreChecked(t *testing.T) {
	d, err := workflow.New("flow", []workflow.Step{agentStep("a", "echo", "x")})
	if err != nil {
		t.Fatal(err)
	}
	for name, l := range map[string]workflow.Limits{
		"negative minutes": {MaxMinutes: -1}, "too many minutes": {MaxMinutes: 7*24*60 + 1},
		"too few tokens": {MaxTokens: 10}, "too many tokens": {MaxTokens: 100_000_000}, "negative tokens": {MaxTokens: -5},
	} {
		if _, err := d.WithLimits(l); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for _, l := range []workflow.Limits{{}, {MaxMinutes: 1}, {MaxTokens: 1000, MaxMinutes: 7 * 24 * 60}} {
		if _, err := d.WithLimits(l); err != nil {
			t.Errorf("%+v: %v", l, err)
		}
	}
}

func TestLimitsMakeANewVersion(t *testing.T) {
	e := newEnv(t)
	steps := []workflow.Step{agentStep("a", "echo", "x")}
	first := e.limited(t, workflow.Limits{}, steps...)
	same := e.limited(t, workflow.Limits{}, steps...)
	more := e.limited(t, workflow.Limits{MaxMinutes: 20, MaxTokens: 5000}, steps...)
	if same.ID != first.ID || more.Version != 2 || more.Limits.MaxMinutes != 20 {
		t.Fatalf("first %s, same %s, more v%d %+v", first.ID, same.ID, more.Version, more.Limits)
	}
	got, err := e.store.GetWorkflow(context.Background(), more.ID)
	if err != nil || got.Limits != more.Limits {
		t.Fatalf("stored = %+v, %v", got.Limits, err)
	}
}
