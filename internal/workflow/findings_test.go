package workflow_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/workflow"
)

// A model may well answer "NaN" or "infinity" where a number is wanted. That
// is a failed step, and never the end of the daemon.
func TestANumberThatIsNotOneFailsTheStep(t *testing.T) {
	for _, said := range []string{"NaN", "Infinity", "-inf", "1e999"} {
		e := newEnv(t)
		run, _ := e.drive(t, e.start(t, said, workflow.Step{ID: "n", Type: workflow.StepSetVariable, Name: "n", Value: "{{input}}", ValueType: "number"}))
		if run.State != workflow.RunFailed || !strings.Contains(run.Error, "is not a number") {
			t.Errorf("%s: %s %q", said, run.State, run.Error)
		}
	}
}

func readsOutside(t *testing.T, e *env) workflow.Step {
	t.Helper()
	past, err := agent.New("past", "", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	past.Tools = []string{"recall_runs"}
	if err := e.store.CreateAgent(context.Background(), past); err != nil {
		t.Fatal(err)
	}
	return workflow.Step{ID: "look", Type: workflow.StepTool, Agent: "past", Tool: "recall_runs", Arguments: map[string]any{"query": "x"}}
}

func held(t *testing.T, e *env, step workflow.RunStep) bool {
	t.Helper()
	x, err := e.store.GetExecution(context.Background(), step.ExecutionID)
	if err != nil {
		t.Fatal(err)
	}
	return x.Held
}

// A step tried again is given the same prompt, so it holds what that holds.
func TestAStepTriedAgainStillHoldsTextFromOutside(t *testing.T) {
	e := newEnv(t)
	id := e.start(t, "x", readsOutside(t, e), withRetry(agentStep("say", "broken", "about {{steps.look.output}}"), 1, "5s"))
	_, steps := e.drive(t, id)
	if ids(steps) != "look:DONE say:SLEEPING" || !held(t, e, steps[1]) {
		t.Fatalf("the first try: %s", ids(steps))
	}
	first := steps[1].ExecutionID
	e.pass(6 * time.Second)
	_, steps = e.drive(t, id)
	if steps[1].ExecutionID == first || !held(t, e, steps[1]) {
		t.Error("the second try does not hold text from outside")
	}
}

// What a watched page says is from outside, as when an agent reads it.
func TestAWatchedPageIsTextFromOutside(t *testing.T) {
	e := newEnv(t)
	p := &page{text: "ready"}
	e.runner.Look = p.look
	id := e.start(t, "x",
		workflow.Step{ID: "watch", Type: workflow.StepWaitURL, Agent: "web", Input: "https://shop.example/item", Value: "ready"},
		agentStep("after", "echo", "{{steps.watch.output}}"))
	e.drive(t, id)
	if err := workflow.Decide(context.Background(), e.store, id, "watch", true); err != nil {
		t.Fatal(err)
	}
	run, rows := watchUntil(t, e, id, func(r workflow.Run) bool { return r.State == workflow.RunCompleted })
	if run.State != workflow.RunCompleted {
		t.Fatalf("%s %s", run.State, ids(rows))
	}
	if !held(t, e, rows[1]) {
		t.Error("the agent given the page's text does not hold text from outside")
	}
}

// One lane may start a workflow while another starts an agent.
func TestLanesThatStartAWorkflowAndAnAgent(t *testing.T) {
	e := newEnv(t)
	e.save(t, "sub", agentStep("s", "echo", "sub {{input}}"))
	run, rows := e.drive(t, e.start(t, "x", together("both",
		lane("left", workflow.Step{ID: "run", Type: workflow.StepWorkflow, Workflow: "sub", Input: "go"}),
		lane("right", agentStep("say", "echo", "hi")))))
	if run.State != workflow.RunCompleted {
		t.Fatalf("%s %q: %s", run.State, run.Error, ids(rows))
	}
}

// A lane that fails straight after a step that can be undone has failed.
func TestALaneFailingAfterAStepWithUndo(t *testing.T) {
	e := newEnv(t)
	book := agentStep("book", "echo", "book")
	book.Undo = []workflow.Step{agentStep("unbook", "echo", "unbook")}
	run, rows := e.drive(t, e.start(t, "x", together("both",
		lane("left", book, workflow.Step{ID: "stop", Type: workflow.StepFail, Message: "no room"}),
		lane("right", agentStep("say", "echo", "hi"))),
		agentStep("after", "echo", "all well")))
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, "no room") || strings.Contains(ids(rows), "after") {
		t.Fatalf("%s %q: %s", run.State, run.Error, ids(rows))
	}
	if n := strings.Count(ids(rows), "unbook:DONE"); n != 1 {
		t.Errorf("undone %d times: %s", n, ids(rows))
	}
}

// A run whose steps were undone has nothing to go on from.
func TestARunThatWasUndoneDoesNotGoOn(t *testing.T) {
	e := newEnv(t)
	book := agentStep("book", "echo", "book")
	book.Undo = []workflow.Step{agentStep("unbook", "echo", "unbook")}
	id := e.start(t, "x", book, agentStep("send", "broken", "send"))
	if run, rows := e.drive(t, id); run.State != workflow.RunFailed || !strings.Contains(ids(rows), "unbook:DONE") {
		t.Fatalf("%s: %s", run.State, ids(rows))
	}
	if err := workflow.RunAgain(context.Background(), e.store, id); !errors.Is(err, workflow.ErrConflict) {
		t.Errorf("run again: %v", err)
	}
}

// However a run fails, a workflow that starts after its failure does.
func TestAfterTriggersFollowEveryFailure(t *testing.T) {
	ctx := context.Background()
	ask := workflow.Step{ID: "ask", Type: workflow.StepAsk, Message: "?", Name: "said"}
	for name, c := range map[string]struct {
		step  workflow.Step
		limit workflow.Limits
	}{
		"over its time":     {ask, workflow.Limits{MaxMinutes: 5}},
		"no answer in time": {workflow.Step{ID: "ask", Type: workflow.StepAsk, Message: "?", Name: "said", Duration: "5m"}, workflow.Limits{}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			d, err := workflow.New("first", []workflow.Step{c.step})
			if err == nil {
				d, err = d.WithLimits(c.limit)
			}
			if err == nil {
				d, err = e.store.PutWorkflow(ctx, d)
			}
			if err != nil {
				t.Fatal(err)
			}
			e.saveTriggered(t, "on-failure", []workflow.Trigger{{ID: "after1", Type: workflow.TriggerAfter, Workflow: "first", On: "failed", Enabled: true}},
				agentStep("c", "echo", "it failed"))
			run, err := workflow.StartRun(ctx, e.store, d, "x")
			if err != nil {
				t.Fatal(err)
			}
			run.CreatedAt = e.now
			if err := e.store.CreateRun(ctx, run); err != nil {
				t.Fatal(err)
			}
			e.drive(t, run.ID)
			e.pass(6 * time.Minute)
			if run, _ := e.drive(t, run.ID); run.State != workflow.RunFailed {
				t.Fatalf("%s %q", run.State, run.Error)
			}
			if n := len(runsOf(t, e, "on-failure")); n != 1 {
				t.Errorf("%d runs after the failure", n)
			}
		})
	}
}

// A workflow step may take back what any kind of step set.
func TestReturnsMayBeSetByAnyStep(t *testing.T) {
	e := newEnv(t)
	e.save(t, "sub", workflow.Step{ID: "split", Type: workflow.StepSplit, Name: "parts", Value: "{{input}}", Separator: ","},
		workflow.Step{ID: "kind", Type: workflow.StepClassify, Agent: "echo", Input: "x", Options: []string{"a", "b"}, Name: "sort"},
		workflow.Step{ID: "fields", Type: workflow.StepExtract, Agent: "echo", Input: "x", Fields: []string{"total"}},
		workflow.Step{ID: "ask", Type: workflow.StepAsk, Message: "?", Name: "said"})
	d, err := workflow.New("main", []workflow.Step{{ID: "run", Type: workflow.StepWorkflow, Workflow: "sub", Input: "a,b",
		Returns: []string{"parts", "sort", "total", "said"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := workflow.CheckWorkflows(context.Background(), e.store, d); err != nil {
		t.Error(err)
	}
}

// A timer that was off counts from when it is switched on again.
func TestATimerSwitchedOnAgainCountsFromThen(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	step := agentStep("a", "echo", "x")
	e.put(t, every("1h", true), step)
	e.runner.Tick(ctx)
	e.put(t, every("1h", false), step)
	e.pass(time.Minute)
	e.runner.Tick(ctx)
	e.pass(48 * time.Hour)
	e.runner.Tick(ctx)
	e.put(t, every("1h", true), step)
	e.pass(time.Minute)
	e.runner.Tick(ctx)
	if n := len(e.runs(t)); n != 0 {
		t.Fatalf("%d runs as soon as it was switched on", n)
	}
	e.pass(time.Hour)
	e.runner.Tick(ctx)
	if n := len(e.runs(t)); n != 1 {
		t.Fatalf("%d runs an hour later", n)
	}
}

// A workflow removed takes its triggers' state with it: another of the same
// name starts with neither its webhook's secret nor a time it missed.
func TestARemovedWorkflowLeavesNothingToTheNextOfItsName(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	triggers := append(every("1h", true), workflow.Trigger{ID: "hook", Type: workflow.TriggerWebhook, Enabled: true})
	d := e.put(t, triggers, agentStep("a", "echo", "x"))
	e.runner.Tick(ctx)
	key := workflow.TimerKey(d.Name, "hook")
	if err := e.store.SetHookSecret(ctx, key, "hash", e.now); err != nil {
		t.Fatal(err)
	}
	other := e.saveTriggered(t, d.Name+"-2", triggers, agentStep("a", "echo", "x"))
	otherKey := workflow.TimerKey(other.Name, "hook")
	if err := e.store.SetHookSecret(ctx, otherKey, "hash", e.now); err != nil {
		t.Fatal(err)
	}
	if err := e.store.RemoveWorkflow(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	e.pass(48 * time.Hour)
	e.runner = e.newRunner()
	e.put(t, triggers, agentStep("a", "echo", "y"))
	if _, _, found, err := e.store.HookSecret(ctx, key); found || err != nil {
		t.Errorf("the old secret still works: %v", err)
	}
	if _, _, found, err := e.store.HookSecret(ctx, otherKey); !found || err != nil {
		t.Errorf("another workflow lost its secret: %v", err)
	}
	e.runner.Tick(ctx)
	if n := len(runsOf(t, e, d.Name)); n != 0 {
		t.Errorf("%d runs at once from the old timer", n)
	}
}

// A default answer that cannot be taken ends the wait; it is not tried for ever.
func TestADefaultAnswerIsChecked(t *testing.T) {
	for _, v := range []string{"  ", strings.Repeat("x", 20<<10)} {
		if _, err := workflow.New("f", []workflow.Step{{ID: "ask", Type: workflow.StepAsk, Message: "?", Name: "said", Duration: "5m", Value: v}}); err == nil {
			t.Errorf("a default answer of %d characters was accepted", len(v))
		}
	}
	// One that is right by itself may not fit in what the run keeps.
	e := newEnv(t)
	var steps []workflow.Step
	for _, n := range []string{"a", "b", "c", "d"} {
		steps = append(steps, setVar("set"+n, n, strings.Repeat("y", 60<<10)))
	}
	big := strings.Repeat("x", 4000)
	fill := make([]workflow.Step, 0, len(steps)+2)
	for _, s := range steps {
		s.Value = "{{input}}"
		fill = append(fill, s)
	}
	id := e.start(t, strings.Repeat("y", 65000), append(fill,
		workflow.Step{ID: "ask", Type: workflow.StepAsk, Message: "?", Name: "said", Duration: "5m", Value: big})...)
	if run, rows := e.drive(t, id); run.State != workflow.RunWaiting {
		t.Fatalf("%s %q %s", run.State, run.Error, ids(rows))
	}
	e.pass(6 * time.Minute)
	if run, _ := e.drive(t, id); run.State != workflow.RunFailed {
		t.Errorf("%s: it still waits", run.State)
	}
}

// Mail that cannot be read, such as for a wrong password, is asked for again
// at the next look, not at every tick: a mail server would lock the account.
func TestMailThatCannotBeReadIsNotAskedForAtEveryTick(t *testing.T) {
	e := newEnv(t)
	box := &inbox{fail: errors.New("the password was refused")}
	e.runner.Mail = box.recent
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	for range 24 {
		e.look(t) // 10 seconds and a tick
	}
	if box.looks > 2 {
		t.Errorf("it signed in %d times in four minutes", box.looks)
	}
	e.lookAgain(t)
	if box.looks < 2 {
		t.Error("it did not look again")
	}
}

// A mail server that takes its time holds up no other workflow.
func TestASlowMailServerHoldsUpNothing(t *testing.T) {
	e := newEnv(t)
	free := make(chan struct{})
	var looks atomic.Int32
	e.runner.Mail = func(ctx context.Context, _, _ string) (workflow.Inbox, error) {
		looks.Add(1)
		select {
		case <-free:
		case <-ctx.Done():
		}
		return workflow.Inbox{Box: "b"}, nil
	}
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	began := time.Now()
	for range 3 {
		e.look(t)
	}
	if d := time.Since(began); d > 3*time.Second {
		t.Errorf("three ticks took %s", d)
	}
	if n := looks.Load(); n != 1 {
		t.Errorf("%d looks at once", n)
	}
	close(free)
	time.Sleep(20 * time.Millisecond)
	e.look(t)
	if n := len(e.runs(t)); n != 0 {
		t.Errorf("%d runs", n)
	}
}

// Old mail that comes back into view, once newer mail is deleted, is not new.
func TestOldMailBackInViewIsNotNew(t *testing.T) {
	e := newEnv(t)
	box := &inbox{}
	box.arrive(1, 3)
	e.runner.Mail = box.recent
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	e.look(t)
	all := box.mails
	// Only the newest two are given while there are many; then one is deleted.
	box.mails = all[:2]
	e.lookAgain(t)
	box.mails = all[1:]
	e.lookAgain(t)
	if got := e.inputs(t); len(got) != 0 {
		t.Errorf("runs for old mail: %v", got)
	}
}

// Run again keeps to one at a time.
func TestRunAgainWaitsForTheRunThatIsGoing(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	d, err := workflow.New("single", []workflow.Step{toolStep("load", "read_file", map[string]any{"path": "docs/{{input}}"}),
		{ID: "ask", Type: workflow.StepApproval, Message: "ok?"}})
	if err == nil {
		d, err = d.WithLimits(workflow.Limits{OneAtATime: true})
	}
	if err == nil {
		d, err = e.store.PutWorkflow(ctx, d)
	}
	if err != nil {
		t.Fatal(err)
	}
	failed := e.begin(t, d, "missing.txt")
	if run, _ := e.drive(t, failed); run.State != workflow.RunFailed {
		t.Fatalf("%s", run.State)
	}
	going := e.begin(t, d, "a.txt")
	if run, _ := e.drive(t, going); run.State != workflow.RunWaiting {
		t.Fatalf("%s", run.State)
	}
	if err := workflow.RunAgain(ctx, e.store, failed); !errors.Is(err, workflow.ErrConflict) {
		t.Errorf("run again beside another: %v", err)
	}
	if _, err := e.store.CancelRun(ctx, going); err != nil {
		t.Fatal(err)
	}
	if err := workflow.RunAgain(ctx, e.store, failed); err != nil {
		t.Errorf("run again alone: %v", err)
	}
}

// A run stopped over a limit stops the work it has going, not only its record.
func TestARunOverItsLimitStopsItsWork(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	var stopped []string
	e.runner.Stop = func(_ context.Context, id string) { stopped = append(stopped, id) }
	d, err := workflow.New("long", []workflow.Step{agentStep("a", "echo", "x")})
	if err == nil {
		d, err = d.WithLimits(workflow.Limits{MaxMinutes: 5})
	}
	if err == nil {
		d, err = e.store.PutWorkflow(ctx, d)
	}
	if err != nil {
		t.Fatal(err)
	}
	run, err := workflow.StartRun(ctx, e.store, d, "x")
	if err != nil {
		t.Fatal(err)
	}
	run.CreatedAt = e.now
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := e.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	e.pass(6 * time.Minute)
	if err := e.runner.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	got, rows, _ := e.store.GetRun(ctx, run.ID)
	if got.State != workflow.RunFailed || len(stopped) != 1 || stopped[0] != rows[0].ExecutionID {
		t.Errorf("%s, stopped %v, steps %s", got.State, stopped, ids(rows))
	}
	if n := executionsIn(t, e, execution.StateCancelled); n != 1 {
		t.Errorf("%d executions cancelled", n)
	}
}
