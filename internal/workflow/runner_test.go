package workflow_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
	now    time.Time
	mu     sync.Mutex
	docs   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	data := filepath.Join(base, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runtime, err := tools.New(data, store)
	if err != nil {
		t.Fatal(err)
	}
	for name, model := range map[string]string{"echo": "fake:echo", "broken": "fake:fail", "fenced": "fake:fenced"} {
		a, err := agent.New(name, "", model)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	// An agent that may read web pages, for steps that watch one.
	web, err := agent.New("web", "", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	web.Tools, web.Options.Hosts = []string{"web_fetch"}, []string{"shop.example"}
	if err := store.CreateAgent(ctx, web); err != nil {
		t.Fatal(err)
	}
	// An agent that may read and write a folder, for steps that run its tools.
	e := &env{store: store, now: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), docs: filepath.Join(base, "docs")}
	if err := os.Mkdir(e.docs, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"a.txt": "alpha", "b.txt": "beta"} {
		if err := os.WriteFile(filepath.Join(e.docs, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := agent.New("files", "", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	files.Tools, files.AllowedPaths, files.WritePaths = []string{"read_file", "write_file"}, []string{e.docs}, []string{e.docs}
	if err := runtime.Prepare(&files); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, files); err != nil {
		t.Fatal(err)
	}
	e.engine = execution.NewEngine(store, inference.Registry{"fake": fake.Provider{}}, runtime, execution.DefaultLimits())
	e.runner = e.newRunner()
	return e
}

// newRunner returns a runner as a restarted daemon would, with no memory.
func (e *env) newRunner() *workflow.Runner {
	r := workflow.NewRunner(e.store, e.engine, func() {}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.UseClock(func() time.Time {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.now
	})
	return r
}

func (e *env) pass(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *env) start(t *testing.T, input string, steps ...workflow.Step) string {
	t.Helper()
	ctx := context.Background()
	d, err := workflow.New("flow", steps)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(ctx, d); err != nil {
		t.Fatal(err)
	}
	run, err := workflow.StartRun(ctx, e.store, d, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	return run.ID
}

// drive plays the runner and scheduler until the run stops moving.
func (e *env) drive(t *testing.T, runID string) (workflow.Run, []workflow.RunStep) {
	t.Helper()
	ctx := context.Background()
	for range 40 {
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

func ids(steps []workflow.RunStep) string {
	var out []string
	for _, s := range steps {
		out = append(out, s.ID+":"+string(s.State))
	}
	return strings.Join(out, " ")
}

func TestStepsPassOutputsAndWaitForApproval(t *testing.T) {
	e := newEnv(t)
	// Input that looks like a placeholder must not be expanded.
	id := e.start(t, "{{steps.first.output}} apples",
		agentStep("first", "echo", "one {{input}}"), approvalStep,
		agentStep("last", "echo", "two {{steps.first.output}}"))

	run, steps := e.drive(t, id)
	if run.State != workflow.RunWaiting || len(steps) != 2 || steps[1].Prompt != "ok? echo: one {{steps.first.output}} apples" {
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
	// Deciding twice is refused.
	if err := workflow.Decide(ctx, e.store, id, "check", true); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("decided twice: %v", err)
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
		if run.State != workflow.RunCancelled || len(steps) != 2 || steps[1].State != workflow.StepFailed {
			t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
		}
	})
	t.Run("denied, with a handler", func(t *testing.T) {
		e := newEnv(t)
		ask := workflow.Step{ID: "check", Type: workflow.StepApproval, Message: "ok?",
			OnError: []workflow.Step{agentStep("plan-b", "echo", "{{vars.error}}")}}
		id := e.start(t, "x", ask, agentStep("last", "echo", "carry on"))
		e.drive(t, id)
		if err := workflow.Decide(ctx, e.store, id, "check", false); err != nil {
			t.Fatal(err)
		}
		run, steps := e.drive(t, id)
		if run.State != workflow.RunCompleted || ids(steps) != "check:FAILED plan-b:DONE last:DONE" || steps[1].Output != "echo: not approved" {
			t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
		}
	})
	t.Run("failed step is not retried", func(t *testing.T) {
		e := newEnv(t)
		id := e.start(t, "x", agentStep("first", "broken", "a"), agentStep("last", "echo", "b"))
		run, steps := e.drive(t, id)
		if run.State != workflow.RunFailed || !strings.Contains(run.Error, "first") || ids(steps) != "first:FAILED" {
			t.Fatalf("run = %+v, steps = %s", run, ids(steps))
		}
		all, err := e.store.ListRecentExecutions(ctx, 10)
		if err != nil || len(all) != 1 {
			t.Fatalf("executions = %d, %v", len(all), err)
		}
	})
	t.Run("failed step, with a handler", func(t *testing.T) {
		e := newEnv(t)
		first := agentStep("first", "broken", "a")
		first.OnError = []workflow.Step{agentStep("sorry", "echo", "{{vars.error_step}} failed: {{vars.error}}")}
		id := e.start(t, "x", first, agentStep("last", "echo", "b"))
		run, steps := e.drive(t, id)
		if run.State != workflow.RunCompleted || ids(steps) != "first:FAILED sorry:DONE last:DONE" ||
			!strings.HasPrefix(steps[1].Output, "echo: first failed: ended FAILED") {
			t.Fatalf("run = %+v, steps = %s %q", run, ids(steps), steps[1].Output)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		e := newEnv(t)
		id := e.start(t, "x", agentStep("first", "echo", "a"))
		if err := e.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		executionIDs, err := e.store.CancelRun(ctx, id)
		if err != nil || len(executionIDs) != 1 {
			t.Fatalf("cancel = %q, %v", executionIDs, err)
		}
		executionID := executionIDs[0]
		// The step's execution is cancelled in the same step, not left queued.
		if x, err := e.store.GetExecution(ctx, executionID); err != nil || x.State != execution.StateCancelled {
			t.Fatalf("step execution = %s, %v", x.State, err)
		}
		if _, err := e.store.CancelRun(ctx, id); !errors.Is(err, workflow.ErrConflict) {
			t.Fatalf("cancelled twice: %v", err)
		}
		// A runner that was about to move the run no longer can.
		if run, _ := e.drive(t, id); run.State != workflow.RunCancelled {
			t.Fatalf("run = %s", run.State)
		}
	})
}

// Two runners, as after an overlapping tick, must not start a step twice.
func TestStepCannotStartTwice(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", agentStep("first", "echo", "a"))
	ctx := context.Background()
	stale, _, err := e.store.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	// Another move, worked out from the run as it was before the first.
	run, rows, err := e.store.GetRun(ctx, id)
	if err != nil || len(rows) != 1 || run.Version != stale.Version+1 {
		t.Fatalf("version %d after %d, rows %d, %v", run.Version, stale.Version, len(rows), err)
	}
	s, x, err := e.engine.Prepare(ctx, rows[0].AgentID, "again")
	if err != nil {
		t.Fatal(err)
	}
	err = e.store.Advance(ctx, workflow.Advance{
		RunID: id, Version: stale.Version, From: workflow.RunRunning, To: workflow.RunRunning, Engine: stale.Engine,
		Write:  []workflow.RunStep{{Position: 0, ID: "first", Type: workflow.StepAgent, State: workflow.StepRunning, ExecutionID: x.ID}},
		Starts: []workflow.Start{{Session: s, Execution: x}},
	})
	if !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("second start: %v", err)
	}
	if all, err := e.store.ListRecentExecutions(ctx, 10); err != nil || len(all) != 1 {
		t.Fatalf("executions = %d, %v", len(all), err)
	}
}

func TestLoopsStartAnExecutionForEachPass(t *testing.T) {
	e := newEnv(t)
	flow := []workflow.Step{
		{ID: "set", Type: workflow.StepSetVariable, Name: "who", Value: "{{input}}"},
		{ID: "each", Type: workflow.StepForEach, Items: "red\ngreen\nblue", Format: "lines", Body: []workflow.Step{
			agentStep("paint", "echo", "{{vars.item_index}} {{vars.item}} for {{vars.who}}")}},
		agentStep("end", "echo", "last was {{steps.paint.output}}"),
	}
	id := e.start(t, "Ann", flow...)
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "paint:DONE paint:DONE paint:DONE end:DONE" {
		t.Fatalf("run = %s %s, steps = %s", run.State, run.Error, ids(steps))
	}
	if steps[2].Output != "echo: 2 blue for Ann" || steps[3].Output != "echo: last was echo: 2 blue for Ann" {
		t.Fatalf("outputs = %q, %q", steps[2].Output, steps[3].Output)
	}
	if steps[0].Block != "each[1]" || steps[2].Block != "each[3]" || steps[3].Block != "" {
		t.Fatalf("places = %q, %q, %q", steps[0].Block, steps[2].Block, steps[3].Block)
	}
	if all, err := e.store.ListRecentExecutions(context.Background(), 10); err != nil || len(all) != 4 {
		t.Fatalf("executions = %d, %v", len(all), err)
	}
	if string(run.Engine.Vars["who"]) != `"Ann"` || string(run.Engine.Vars["item"]) != `"blue"` {
		t.Fatalf("variables = %v", run.Engine.Vars)
	}
}

// A runner that starts afresh, as after a restart, carries on from the middle
// of a loop without repeating a pass.
func TestRestartInTheMiddleOfALoop(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.start(t, "x", workflow.Step{ID: "each", Type: workflow.StepForEach, Items: "a\nb\nc", Format: "lines",
		Body: []workflow.Step{agentStep("pass", "echo", "{{vars.item}}")}})
	for range 3 {
		if err := e.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		queued, _ := e.store.ListExecutions(ctx, execution.StateQueued)
		for _, x := range queued {
			if err := e.engine.Run(ctx, x.ID); err != nil {
				t.Fatal(err)
			}
		}
		e.runner = e.newRunner()
	}
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "pass:DONE pass:DONE pass:DONE" {
		t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
	}
	if all, err := e.store.ListRecentExecutions(ctx, 10); err != nil || len(all) != 3 {
		t.Fatalf("executions = %d, %v", len(all), err)
	}
}

func TestSleepingResumesWhenTheTimeComes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.start(t, "x", workflow.Step{ID: "nap", Type: workflow.StepSleepFor, Duration: "2h"}, agentStep("after", "echo", "up"))
	run, steps := e.drive(t, id)
	if run.State != workflow.RunRunning || ids(steps) != "nap:SLEEPING" || !steps[0].WakeAt.Equal(e.now.Add(2*time.Hour)) {
		t.Fatalf("run = %s, steps = %s %v", run.State, ids(steps), steps[0].WakeAt)
	}
	e.pass(119 * time.Minute)
	if _, steps = e.drive(t, id); ids(steps) != "nap:SLEEPING" {
		t.Fatalf("woke early: %s", ids(steps))
	}
	// A restart in between changes nothing.
	e.runner = e.newRunner()
	e.pass(2 * time.Minute)
	run, steps = e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "nap:DONE after:DONE" {
		t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
	}

	// A sleeping run can be cancelled.
	id = e.start(t, "x", workflow.Step{ID: "nap", Type: workflow.StepSleepFor, Duration: "2h"})
	e.drive(t, id)
	if _, err := e.store.CancelRun(ctx, id); err != nil {
		t.Fatal(err)
	}
	e.pass(3 * time.Hour)
	if run, _ = e.drive(t, id); run.State != workflow.RunCancelled {
		t.Fatalf("run = %s", run.State)
	}
}

func TestChoicesFollowAnswers(t *testing.T) {
	e := newEnv(t)
	flow := []workflow.Step{
		agentStep("ask", "echo", "{{input}}"),
		{ID: "pick", Type: workflow.StepIfElse,
			Condition: &workflow.Condition{All: []workflow.Comparison{{Left: "{{steps.ask.output}}", Op: "contains", Right: "urgent"}}},
			Then:      []workflow.Step{{ID: "sure", Type: workflow.StepApproval, Message: "escalate {{steps.ask.output}}?"}},
			Else:      []workflow.Step{agentStep("file", "echo", "filed")}},
	}
	id := e.start(t, "urgent: fire", flow...)
	run, steps := e.drive(t, id)
	if run.State != workflow.RunWaiting || ids(steps) != "ask:DONE sure:WAITING_FOR_APPROVAL" || steps[1].Block != "pick then" {
		t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
	}
	id = e.start(t, "routine", flow...)
	if run, steps = e.drive(t, id); run.State != workflow.RunCompleted || ids(steps) != "ask:DONE file:DONE" {
		t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
	}
}

// A run made before runs kept their place continues where it was.
func TestRunFromBeforeRunsKeptAState(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.start(t, "x", agentStep("a", "echo", "1"), workflow.Step{ID: "ask", Type: workflow.StepApproval, Message: "ok?"},
		agentStep("c", "echo", "3 {{steps.a.output}}"))
	// Make it look as it did then: no state, and a record for every step.
	run, _, err := e.store.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	agents := run.Engine.Agents
	err = e.store.Advance(ctx, workflow.Advance{
		RunID: id, Version: run.Version, From: workflow.RunRunning, To: workflow.RunWaiting, Engine: workflow.State{},
		Write: []workflow.RunStep{
			{Position: 0, ID: "a", Type: workflow.StepAgent, AgentID: agents["a"], State: workflow.StepDone, Output: "one"},
			{Position: 1, ID: "ask", Type: workflow.StepApproval, State: workflow.StepWaiting, Prompt: "ok?"},
			{Position: 2, ID: "c", Type: workflow.StepAgent, AgentID: agents["c"], State: workflow.StepPending},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := workflow.Decide(ctx, e.store, id, "ask", true); err != nil {
		t.Fatal(err)
	}
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "a:DONE ask:DONE c:DONE" || steps[2].Output != "echo: 3 one" {
		t.Fatalf("run = %s %s, steps = %s %q", run.State, run.Error, ids(steps), steps[2].Output)
	}
}

func TestAgentsMustExist(t *testing.T) {
	e := newEnv(t)
	d, err := workflow.New("flow", []workflow.Step{
		{ID: "if", Type: workflow.StepIfElse, Condition: &workflow.Condition{All: []workflow.Comparison{{Left: "a", Op: "equals", Right: "a"}}},
			Then: []workflow.Step{agentStep("x", "nobody", "hi")}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := workflow.CheckAgents(ctx, e.store, d); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("an agent inside a branch was not checked: %v", err)
	}
	if _, err := workflow.StartRun(ctx, e.store, d, "x"); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("started with a missing agent: %v", err)
	}
	if _, err := workflow.StartRun(ctx, e.store, d, "  "); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("started without input: %v", err)
	}
}

func toolStep(id, tool string, args map[string]any) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepTool, Agent: "files", Tool: tool, Arguments: args}
}

func TestToolStepsReadFilesInALoop(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x",
		workflow.Step{ID: "each", Type: workflow.StepForEach, Items: "a\nb", Format: "lines", Body: []workflow.Step{
			toolStep("read", "read_file", map[string]any{"path": "docs/{{vars.item}}.txt"}),
			agentStep("say", "echo", "read {{steps.read.output}}")}})
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "read:DONE say:DONE read:DONE say:DONE" {
		t.Fatalf("run = %s %s, steps = %s", run.State, run.Error, ids(steps))
	}
	if steps[0].Output != "alpha" || steps[3].Output != "echo: read beta" || steps[0].Block != "each[1]" {
		t.Fatalf("outputs %q, %q, place %q", steps[0].Output, steps[3].Output, steps[0].Block)
	}
}

func TestToolStepsNeedTheApprovalTheAgentWouldNeed(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.start(t, "x", toolStep("save", "write_file", map[string]any{"path": "docs/out.txt", "content": "{{input}}!"}),
		agentStep("after", "echo", "saved"))
	run, steps := e.drive(t, id)
	if run.State != workflow.RunRunning || ids(steps) != "save:RUNNING" {
		t.Fatalf("run = %s, steps = %s", run.State, ids(steps))
	}
	if _, err := os.Stat(filepath.Join(e.docs, "out.txt")); err == nil {
		t.Fatal("wrote without approval")
	}
	// The person is asked, as they would be of the agent.
	approvals, err := e.store.ListApprovals(ctx, steps[0].ExecutionID)
	if err != nil || len(approvals) != 1 || !strings.Contains(approvals[0].Summary, "Create new file docs/out.txt") {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
	if _, err := e.engine.Decide(ctx, approvals[0].ID, true); err != nil {
		t.Fatal(err)
	}
	run, steps = e.drive(t, id)
	data, _ := os.ReadFile(filepath.Join(e.docs, "out.txt"))
	if run.State != workflow.RunCompleted || ids(steps) != "save:DONE after:DONE" || string(data) != "x!" {
		t.Fatalf("run = %s %s, steps = %s, file %q", run.State, run.Error, ids(steps), data)
	}
}

func TestToolStepFailuresAreCaught(t *testing.T) {
	e := newEnv(t)
	outside := toolStep("peek", "read_file", map[string]any{"path": "../secret.txt"})
	outside.OnError = []workflow.Step{agentStep("sorry", "echo", "{{vars.error_step}}: {{vars.error}}")}
	id := e.start(t, "x", outside)
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || ids(steps) != "peek:FAILED sorry:DONE" || !strings.Contains(steps[1].Output, "peek: ended FAILED") {
		t.Fatalf("run = %s %s, steps = %s %q", run.State, run.Error, ids(steps), steps[1].Output)
	}

	// Without a handler the run fails, and says which tool.
	id = e.start(t, "x", toolStep("peek", "read_file", map[string]any{"path": "docs/none.txt"}))
	if run, _ = e.drive(t, id); run.State != workflow.RunFailed || !strings.Contains(run.Error, "read_file") {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}
}

func TestToolStepNeedsAToolTheAgentHas(t *testing.T) {
	e := newEnv(t)
	d, err := workflow.New("flow", []workflow.Step{toolStep("g", "git_log", map[string]any{"path": "docs"})})
	if err != nil {
		t.Fatal(err)
	}
	if err := workflow.CheckAgents(context.Background(), e.store, d); !errors.Is(err, workflow.ErrInvalid) ||
		!strings.Contains(err.Error(), "git_log") {
		t.Fatalf("a tool the agent lacks was accepted: %v", err)
	}
}

// put stores a workflow without starting it.
func (e *env) put(t *testing.T, triggers []workflow.Trigger, steps ...workflow.Step) workflow.Definition {
	t.Helper()
	d, err := workflow.New("timed", steps, triggers...)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *env) runs(t *testing.T) []workflow.Run {
	t.Helper()
	runs, err := e.store.ListRuns(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

func every(d string, enabled bool) []workflow.Trigger {
	return []workflow.Trigger{{ID: "hourly", Type: workflow.TriggerTimer, Every: d, Enabled: enabled}}
}

func TestTimerFiresWhenDue(t *testing.T) {
	e := newEnv(t)
	e.put(t, every("1h", true), agentStep("a", "echo", "{{input}}"))
	tick := func(after time.Duration) []workflow.Run {
		e.pass(after)
		if err := e.runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		return e.runs(t)
	}
	// A timer begins counting when it is first seen.
	if runs := tick(0); len(runs) != 0 {
		t.Fatalf("started at once: %d runs", len(runs))
	}
	if runs := tick(59 * time.Minute); len(runs) != 0 {
		t.Fatalf("started early: %d runs", len(runs))
	}
	runs := tick(2 * time.Minute)
	if len(runs) != 1 || runs[0].Input != "scheduled run" {
		t.Fatalf("runs = %+v", runs)
	}
	if runs[0].TriggerID != "hourly" {
		t.Fatalf("the run names trigger %q, want hourly", runs[0].TriggerID)
	}
	// Looking again, at the same moment or soon after, starts nothing more.
	for _, d := range []time.Duration{0, 10 * time.Second, 20 * time.Minute} {
		if got := tick(d); len(got) != 1 {
			t.Fatalf("after %s there were %d runs", d, len(got))
		}
	}
	e.drive(t, runs[0].ID)
	if got := tick(time.Hour); len(got) != 2 {
		t.Fatalf("the next hour started %d runs in all", len(got))
	}
}

func TestTimerRulesOfOperation(t *testing.T) {
	ctx := context.Background()
	t.Run("switched off", func(t *testing.T) {
		e := newEnv(t)
		e.put(t, every("1h", false), agentStep("a", "echo", "x"))
		for range 3 {
			e.pass(2 * time.Hour)
			if err := e.runner.Tick(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if n := len(e.runs(t)); n != 0 {
			t.Fatalf("%d runs from a timer that is off", n)
		}
	})
	t.Run("a missed time is not made up", func(t *testing.T) {
		e := newEnv(t)
		e.put(t, every("1h", true), agentStep("a", "echo", "x"))
		e.runner.Tick(ctx)
		// Aether was off for ten hours.
		e.pass(10 * time.Hour)
		e.runner = e.newRunner()
		e.runner.Tick(ctx)
		e.pass(time.Minute)
		e.runner.Tick(ctx)
		if n := len(e.runs(t)); n != 1 {
			t.Fatalf("%d runs after ten hours off", n)
		}
	})
	t.Run("a missed time can be skipped", func(t *testing.T) {
		e := newEnv(t)
		skip := every("1h", true)
		skip[0].Missed = "skip"
		e.put(t, skip, agentStep("a", "echo", "x"))
		e.runner.Tick(ctx)
		// Aether was off for ten hours: the time it missed is not run late.
		e.pass(10 * time.Hour)
		e.runner = e.newRunner()
		e.runner.Tick(ctx)
		if n := len(e.runs(t)); n != 0 {
			t.Fatalf("%d runs for a missed time", n)
		}
		// Its next time, on time, runs.
		e.pass(time.Hour)
		e.runner.Tick(ctx)
		if n := len(e.runs(t)); n != 1 {
			t.Fatalf("%d runs at the next time", n)
		}
	})
	t.Run("waits for the last run", func(t *testing.T) {
		e := newEnv(t)
		ask := workflow.Step{ID: "ask", Type: workflow.StepApproval, Message: "ok?"}
		e.put(t, every("1h", true), ask)
		e.runner.Tick(ctx)
		e.pass(time.Hour)
		e.runner.Tick(ctx)
		first := e.runs(t)
		e.drive(t, first[0].ID)
		// An hour later it is still waiting for a person, so nothing piles up.
		e.pass(time.Hour)
		e.runner.Tick(ctx)
		if n := len(e.runs(t)); n != 1 {
			t.Fatalf("%d runs while the last was waiting", n)
		}
		if err := workflow.Decide(ctx, e.store, first[0].ID, "ask", true); err != nil {
			t.Fatal(err)
		}
		e.drive(t, first[0].ID)
		e.pass(time.Hour)
		e.runner.Tick(ctx)
		if n := len(e.runs(t)); n != 2 {
			t.Fatalf("%d runs once the last had finished", n)
		}
	})
	t.Run("two runners start one run", func(t *testing.T) {
		e := newEnv(t)
		e.put(t, every("1h", true), agentStep("a", "echo", "x"))
		other := e.newRunner()
		e.runner.Tick(ctx)
		other.Tick(ctx)
		e.pass(time.Hour + time.Second)
		var wg sync.WaitGroup
		for _, r := range []*workflow.Runner{e.runner, other, e.newRunner()} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.Tick(ctx)
			}()
		}
		wg.Wait()
		if n := len(e.runs(t)); n != 1 {
			t.Fatalf("%d runs started", n)
		}
	})
	t.Run("a new version keeps its schedule", func(t *testing.T) {
		e := newEnv(t)
		e.put(t, every("1h", true), agentStep("a", "echo", "one"))
		e.runner.Tick(ctx)
		e.pass(50 * time.Minute)
		d := e.put(t, every("1h", true), agentStep("a", "echo", "two"))
		if d.Version != 2 {
			t.Fatalf("version = %d", d.Version)
		}
		e.pass(11 * time.Minute)
		e.runner.Tick(ctx)
		runs := e.runs(t)
		if len(runs) != 1 || runs[0].WorkflowID != d.ID {
			t.Fatalf("runs = %+v, want one of the new version %s", runs, d.ID)
		}
	})
	t.Run("a custom input", func(t *testing.T) {
		e := newEnv(t)
		e.put(t, []workflow.Trigger{{ID: "t", Type: workflow.TriggerTimer, Every: "1m", Enabled: true, Input: "morning check"}},
			agentStep("a", "echo", "{{input}}"))
		e.runner.Tick(ctx)
		e.pass(time.Minute)
		e.runner.Tick(ctx)
		if runs := e.runs(t); len(runs) != 1 || runs[0].Input != "morning check" {
			t.Fatalf("runs = %+v", runs)
		}
	})
}

func TestTriggersAreChecked(t *testing.T) {
	step := []workflow.Step{agentStep("a", "echo", "x")}
	for name, triggers := range map[string][]workflow.Trigger{
		"too often":    {{ID: "t", Type: "timer", Every: "10s"}},
		"too rarely":   {{ID: "t", Type: "timer", Every: "400h"}},
		"not a time":   {{ID: "t", Type: "timer", Every: "often"}},
		"no interval":  {{ID: "t", Type: "timer"}},
		"unknown kind": {{ID: "t", Type: "webhook", Every: "1h"}},
		"bad id":       {{ID: "a b", Type: "timer", Every: "1h"}},
		"repeated id":  {{ID: "t", Type: "timer", Every: "1h"}, {ID: "t", Type: "timer", Every: "2h"}},
		"too many":     {{ID: "a", Type: "timer", Every: "1h"}, {ID: "b", Type: "timer", Every: "1h"}, {ID: "c", Type: "timer", Every: "1h"}, {ID: "d", Type: "timer", Every: "1h"}, {ID: "e", Type: "timer", Every: "1h"}, {ID: "f", Type: "timer", Every: "1h"}},
		"a long input": {{ID: "t", Type: "timer", Every: "1h", Input: strings.Repeat("x", 5000)}},
	} {
		if _, err := workflow.New("flow", step, triggers...); !errors.Is(err, workflow.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
