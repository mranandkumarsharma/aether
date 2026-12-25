package workflow_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"aether/internal/execution"
	"aether/internal/workflow"
)

// save stores a workflow under a name and returns its definition.
func (e *env) save(t *testing.T, name string, steps ...workflow.Step) workflow.Definition {
	t.Helper()
	d, err := workflow.New(name, steps)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

// begin starts a run of a saved workflow.
func (e *env) begin(t *testing.T, d workflow.Definition, input string) string {
	t.Helper()
	ctx := context.Background()
	run, err := workflow.StartRun(ctx, e.store, d, input)
	if err != nil {
		t.Fatal(err)
	}
	// The run begins by the test's clock, which the runner also reads.
	e.mu.Lock()
	run.CreatedAt, run.UpdatedAt = e.now, e.now
	e.mu.Unlock()
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	return run.ID
}

func inside(id, name, input string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepWorkflow, Workflow: name, Input: input}
}

func childrenOf(t *testing.T, e *env, parent string) []workflow.Run {
	t.Helper()
	var out []workflow.Run
	for _, r := range e.runs(t) {
		if r.ParentRunID == parent {
			out = append(out, r)
		}
	}
	return out
}

func TestWorkflowStepRunsAnotherAndTakesItsAnswer(t *testing.T) {
	e := newEnv(t)
	e.save(t, "child", agentStep("say", "echo", "child got {{input}}"))
	parent := e.save(t, "parent", inside("sub", "child", "hi {{input}}"), agentStep("after", "echo", "{{steps.sub.output}}"))
	id := e.begin(t, parent, "there")
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "sub:DONE after:DONE" {
		t.Fatalf("run = %s %q, steps = %s", run.State, run.Error, ids(steps))
	}
	if want := "echo: child got hi there"; steps[0].Output != want || steps[1].Output != "echo: "+want {
		t.Fatalf("outputs %q, %q", steps[0].Output, steps[1].Output)
	}
	kids := childrenOf(t, e, id)
	if len(kids) != 1 || kids[0].Depth != 1 || kids[0].State != workflow.RunCompleted || steps[0].ChildRunID != kids[0].ID {
		t.Fatalf("children = %+v, step child %q", kids, steps[0].ChildRunID)
	}
}

func TestWorkflowStepWaitsAndSurvivesARestart(t *testing.T) {
	e := newEnv(t)
	e.save(t, "child", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	parent := e.save(t, "parent", inside("sub", "child", "x"), agentStep("after", "echo", "done"))
	id := e.begin(t, parent, "x")
	run, steps := e.drive(t, id)
	if run.State != workflow.RunRunning || ids(steps) != "sub:RUNNING" {
		t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
	}
	e.runner = e.newRunner()
	kids := childrenOf(t, e, id)
	if len(kids) != 1 || kids[0].State != workflow.RunWaiting {
		t.Fatalf("children = %+v", kids)
	}
	if err := workflow.Decide(context.Background(), e.store, kids[0].ID, "ok", true); err != nil {
		t.Fatal(err)
	}
	run, steps = e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "sub:DONE after:DONE" {
		t.Fatalf("run = %s %q, steps = %s", run.State, run.Error, ids(steps))
	}
}

func TestFailedChildFailsTheStepAndAHandlerCatchesIt(t *testing.T) {
	e := newEnv(t)
	e.save(t, "child", agentStep("say", "broken", "x"))
	step := inside("sub", "child", "x")
	step.OnError = []workflow.Step{agentStep("sorry", "echo", "{{vars.error}}")}
	id := e.begin(t, e.save(t, "parent", step), "x")
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "sub:FAILED sorry:DONE" ||
		!strings.Contains(steps[1].Output, "the workflow ended FAILED") {
		t.Fatalf("run = %s %q, steps = %s %q", run.State, run.Error, ids(steps), steps[1].Output)
	}
	// Without a handler, the parent fails.
	id = e.begin(t, e.save(t, "plain", inside("sub", "child", "x")), "x")
	if run, _ = e.drive(t, id); run.State != workflow.RunFailed || !strings.Contains(run.Error, "the workflow ended FAILED") {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
}

func TestCancellingTheParentCancelsTheChildAndItsWork(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.save(t, "child", agentStep("say", "echo", "x"))
	id := e.begin(t, e.save(t, "parent", inside("sub", "child", "x")), "x")
	// One look starts the child run, the next its first step.
	for range 2 {
		if err := e.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	kids := childrenOf(t, e, id)
	if len(kids) != 1 || kids[0].State != workflow.RunRunning {
		t.Fatalf("children = %+v", kids)
	}
	executions, err := e.store.CancelRun(ctx, id)
	if err != nil || len(executions) != 1 {
		t.Fatalf("cancel = %v, %v", executions, err)
	}
	if x, err := e.store.GetExecution(ctx, executions[0]); err != nil || x.State != execution.StateCancelled {
		t.Fatalf("the child's execution = %s, %v", x.State, err)
	}
	if run, _ := e.drive(t, id); run.State != workflow.RunCancelled {
		t.Fatalf("parent = %s", run.State)
	}
	if kids = childrenOf(t, e, id); kids[0].State != workflow.RunCancelled {
		t.Fatalf("child = %s", kids[0].State)
	}
	if _, err := e.store.CancelRun(ctx, kids[0].ID); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("cancelled the child again: %v", err)
	}
}

func TestCancellingTheChildFailsTheParentsStep(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.save(t, "child", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	id := e.begin(t, e.save(t, "parent", inside("sub", "child", "x")), "x")
	e.drive(t, id)
	kids := childrenOf(t, e, id)
	if _, err := e.store.CancelRun(ctx, kids[0].ID); err != nil {
		t.Fatal(err)
	}
	if run, _ := e.drive(t, id); run.State != workflow.RunFailed || !strings.Contains(run.Error, "ended CANCELLED") {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
}

func TestWorkflowsMayBeNestedOnlySoDeep(t *testing.T) {
	e := newEnv(t)
	// w0 runs w1, which runs w2, and so on to w4. The fourth level down is one
	// too many.
	e.save(t, "w4", agentStep("say", "echo", "x"))
	for _, n := range []string{"w3:w4", "w2:w3", "w1:w2"} {
		name, next, _ := strings.Cut(n, ":")
		e.save(t, name, inside("sub", next, "x"))
	}
	top := e.save(t, "w0", inside("sub", "w1", "x"))
	run, _ := e.drive(t, e.begin(t, top, "x"))
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, "only 3 deep") {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
	if n := len(e.runs(t)); n != 4 {
		t.Fatalf("%d runs, want w0 to w3 only", n)
	}

	// Two workflows that run each other stop at the same limit.
	e = newEnv(t)
	e.save(t, "ping", inside("sub", "pong", "x"))
	pong := e.save(t, "pong", inside("sub", "ping", "x"))
	if run, _ = e.drive(t, e.begin(t, pong, "x")); run.State != workflow.RunFailed || !strings.Contains(run.Error, "only 3 deep") {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
}

func TestWorkflowStepNeedsAWorkflowThatExists(t *testing.T) {
	e := newEnv(t)
	id := e.begin(t, e.save(t, "parent", inside("sub", "missing", "x")), "x")
	if run, _ := e.drive(t, id); run.State != workflow.RunFailed || !strings.Contains(run.Error, `no workflow named "missing"`) {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
	// The check made when saving.
	d, err := workflow.New("tidy", []workflow.Step{inside("sub", "missing", "x")})
	if err != nil {
		t.Fatal(err)
	}
	if err := workflow.CheckWorkflows(context.Background(), e.store, d); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("check = %v", err)
	}
	e.save(t, "missing", agentStep("say", "echo", "x"))
	if err := workflow.CheckWorkflows(context.Background(), e.store, d); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowStepIsChecked(t *testing.T) {
	retried := inside("sub", "other", "x")
	retried.Retry = &workflow.Retry{Max: 1}
	for name, s := range map[string]workflow.Step{
		"no workflow":   {ID: "s", Type: workflow.StepWorkflow, Input: "x"},
		"no input":      {ID: "s", Type: workflow.StepWorkflow, Workflow: "other"},
		"odd name":      inside("s", "not a name", "x"),
		"an agent":      {ID: "s", Type: workflow.StepWorkflow, Workflow: "other", Input: "x", Agent: "echo"},
		"a retry":       retried,
		"a later value": inside("s", "other", "{{steps.later.output}}"),
	} {
		if _, err := workflow.New("flow", []workflow.Step{s}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := workflow.New("flow", []workflow.Step{inside("s", "flow", "x")}); err == nil {
		t.Error("a workflow that runs itself was accepted")
	}
	nested := workflow.Step{ID: "if", Type: workflow.StepIfElse, Condition: &workflow.Condition{All: []workflow.Comparison{{Left: "a", Op: "is_not_empty"}}},
		Then: []workflow.Step{inside("s", "flow", "x")}}
	if _, err := workflow.New("flow", []workflow.Step{nested}); err == nil {
		t.Error("a workflow that runs itself from inside a branch was accepted")
	}
}

// A run whose step waits for a person is still going, and so is the run that
// started it: both are listed as held, until the person answers.
func TestHeldRunsNameWhatHoldsThem(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	child := e.save(t, "child", toolStep("save", "write_file", map[string]any{"path": "docs/held.txt", "content": "x"}))
	parent := e.save(t, "parent", inside("sub", "child", "x"))
	free := e.begin(t, e.save(t, "free", agentStep("say", "echo", "x")), "x")
	id := e.begin(t, parent, "x")
	e.drive(t, free)
	e.drive(t, id)
	kids := childrenOf(t, e, id)
	if len(kids) != 1 || kids[0].WorkflowID != child.ID {
		t.Fatalf("children = %+v", kids)
	}
	held, err := e.store.HeldRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wait := string(execution.StateWaitingForApproval)
	if len(held) != 2 || held[id] != wait || held[kids[0].ID] != wait {
		t.Fatalf("held = %v", held)
	}
	_, steps, err := e.store.GetRun(ctx, kids[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	approvals, err := e.store.ListApprovals(ctx, steps[0].ExecutionID)
	if err != nil || len(approvals) != 1 {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
	if _, err := e.engine.Decide(ctx, approvals[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if held, err = e.store.HeldRuns(ctx); err != nil || len(held) != 0 {
		t.Fatalf("held after the answer = %v, %v", held, err)
	}
}

// A child that stops at an approval step of its own holds its parent too; the
// child itself says so in its state.
func TestAChildsApprovalStepHoldsItsParent(t *testing.T) {
	e := newEnv(t)
	e.save(t, "child", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	id := e.begin(t, e.save(t, "parent", inside("sub", "child", "x")), "x")
	e.drive(t, id)
	held, err := e.store.HeldRuns(context.Background())
	if err != nil || len(held) != 1 || held[id] != string(workflow.RunWaiting) {
		t.Fatalf("held = %v, %v", held, err)
	}
}
