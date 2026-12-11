package workflow_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
	"aether/internal/workflow"
)

type env struct {
	store  *sqlite.Store
	engine *execution.Engine
	runner *workflow.Runner
}

func newEnv(t *testing.T) env {
	t.Helper()
	ctx := context.Background()
	data := t.TempDir()
	store, err := sqlite.Open(ctx, filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runtime, err := tools.New(data, store)
	if err != nil {
		t.Fatal(err)
	}
	for name, model := range map[string]string{"echo": "fake:echo", "broken": "fake:fail"} {
		a, err := agent.New(name, "", model)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	e := env{store: store}
	e.engine = execution.NewEngine(store, inference.Registry{"fake": fake.Provider{}}, runtime, execution.DefaultLimits())
	e.runner = workflow.NewRunner(store, e.engine, func() {}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return e
}

func (e env) start(t *testing.T, input string, steps ...workflow.Step) string {
	t.Helper()
	ctx := context.Background()
	d, err := workflow.New("flow", steps)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(ctx, d); err != nil {
		t.Fatal(err)
	}
	run, rs, err := workflow.Start(ctx, e.store, d, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateRun(ctx, run, rs); err != nil {
		t.Fatal(err)
	}
	return run.ID
}

// drive plays the runner and scheduler until the run stops moving.
func (e env) drive(t *testing.T, runID string) (workflow.Run, []workflow.RunStep) {
	t.Helper()
	ctx := context.Background()
	for range 20 {
		if err := e.runner.Tick(ctx); err != nil {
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
	}
	run, steps, err := e.store.GetRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	return run, steps
}

func agentStep(id, name, input string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepAgent, Agent: name, Input: input}
}

var approvalStep = workflow.Step{ID: "check", Type: workflow.StepApproval, Message: "ok? {{steps.first.output}}"}

func TestStepsPassOutputsAndWaitForApproval(t *testing.T) {
	e := newEnv(t)
	// Input that looks like a placeholder must not be expanded.
	id := e.start(t, "{{steps.first.output}} apples",
		agentStep("first", "echo", "one {{input}}"), approvalStep,
		agentStep("last", "echo", "two {{steps.first.output}}"))

	run, steps := e.drive(t, id)
	if run.State != workflow.RunWaiting || steps[1].Prompt != "ok? echo: one {{steps.first.output}} apples" || steps[2].State != workflow.StepPending {
		t.Fatalf("run = %s, steps = %+v", run.State, steps)
	}
	ctx := context.Background()
	if err := workflow.Decide(ctx, e.store, id, "last", true); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("decided a step that was not waiting: %v", err)
	}
	if err := workflow.Decide(ctx, e.store, id, "check", true); err != nil {
		t.Fatal(err)
	}
	run, steps = e.drive(t, id)
	if run.State != workflow.RunCompleted || steps[2].Output != "echo: two echo: one {{steps.first.output}} apples" {
		t.Fatalf("run = %s, steps = %+v", run.State, steps)
	}
}

func TestDeniedFailedAndCancelled(t *testing.T) {
	ctx := context.Background()
	t.Run("denied", func(t *testing.T) {
		e := newEnv(t)
		id := e.start(t, "x", agentStep("first", "echo", "a"), approvalStep, agentStep("last", "echo", "b"))
		e.drive(t, id)
		if err := workflow.Decide(ctx, e.store, id, "check", false); err != nil {
			t.Fatal(err)
		}
		run, steps := e.drive(t, id)
		if run.State != workflow.RunCancelled || steps[2].ExecutionID != "" {
			t.Fatalf("run = %s, steps = %+v", run.State, steps)
		}
	})
	t.Run("failed step is not retried", func(t *testing.T) {
		e := newEnv(t)
		id := e.start(t, "x", agentStep("first", "broken", "a"), agentStep("last", "echo", "b"))
		run, steps := e.drive(t, id)
		if run.State != workflow.RunFailed || !strings.Contains(run.Error, "first") || steps[1].ExecutionID != "" {
			t.Fatalf("run = %+v, steps = %+v", run, steps)
		}
		all, err := e.store.ListRecentExecutions(ctx, 10)
		if err != nil || len(all) != 1 {
			t.Fatalf("executions = %d, %v", len(all), err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		e := newEnv(t)
		id := e.start(t, "x", agentStep("first", "echo", "a"))
		if err := e.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		executionID, err := e.store.CancelRun(ctx, id)
		if err != nil || executionID == "" {
			t.Fatalf("cancel = %q, %v", executionID, err)
		}
		// The step's execution is cancelled in the same step, not left queued.
		if x, err := e.store.GetExecution(ctx, executionID); err != nil || x.State != execution.StateCancelled {
			t.Fatalf("step execution = %s, %v", x.State, err)
		}
		if _, err := e.store.CancelRun(ctx, id); !errors.Is(err, workflow.ErrConflict) {
			t.Fatalf("cancelled twice: %v", err)
		}
	})
}

// Two runners, as after an overlapping tick, must not start a step twice.
func TestStepCannotStartTwice(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", agentStep("first", "echo", "a"))
	ctx := context.Background()
	if err := e.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	_, steps, err := e.store.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	s, x, err := e.engine.Prepare(ctx, steps[0].AgentID, "again")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.StartStep(ctx, id, 0, "again", s, x); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("second start: %v", err)
	}
	if all, err := e.store.ListRecentExecutions(ctx, 10); err != nil || len(all) != 1 {
		t.Fatalf("executions = %d, %v", len(all), err)
	}
}

func TestDefinitionRules(t *testing.T) {
	a := agentStep("first", "echo", "{{input}}")
	for name, steps := range map[string][]workflow.Step{
		"no steps":           {},
		"repeated id":        {a, a},
		"later reference":    {agentStep("x", "echo", "{{steps.first.output}}"), a},
		"approval reference": {a, approvalStep, agentStep("z", "echo", "{{steps.check.output}}")},
		"unknown variable":   {agentStep("x", "echo", "{{env.HOME}}")},
		"unknown type":       {{ID: "x", Type: "shell", Input: "ls"}},
		"agent without name": {{ID: "x", Type: workflow.StepAgent, Input: "a"}},
	} {
		if _, err := workflow.New("flow", steps); !errors.Is(err, workflow.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := workflow.New("bad~name", []workflow.Step{a}); err == nil {
		t.Error("accepted a name reserved for old versions")
	}
}
