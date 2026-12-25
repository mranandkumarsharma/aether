package workflow_test

import (
	"context"
	"slices"
	"testing"

	"aether/internal/workflow"
)

func TestOneRunAtATime(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	d, err := workflow.New("tidy", []workflow.Step{{ID: "ok", Type: workflow.StepApproval, Message: "go?"}})
	if err != nil {
		t.Fatal(err)
	}
	if d, err = d.WithLimits(workflow.Limits{OneAtATime: true}); err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(ctx, d); err != nil {
		t.Fatal(err)
	}
	first, second := e.begin(t, d, "one"), e.begin(t, d, "two")
	e.drive(t, first)
	_, rows := e.drive(t, second)
	if len(rows) != 0 {
		t.Fatalf("the second run began while the first was going: %s", ids(rows))
	}
	run, _, _ := e.store.GetRun(ctx, second)
	if queued, err := workflow.Queued(ctx, e.store, run); err != nil || !queued {
		t.Fatalf("queued = %v, %v", queued, err)
	}
	// The first finishes; the second takes its turn.
	if err := workflow.Decide(ctx, e.store, first, "ok", true); err != nil {
		t.Fatal(err)
	}
	e.drive(t, first)
	if run, rows = e.drive(t, second); run.State != workflow.RunWaiting || ids(rows) != "ok:WAITING_FOR_APPROVAL" {
		t.Fatalf("second after the first: %s, %s", run.State, ids(rows))
	}
	if queued, _ := workflow.Queued(ctx, e.store, run); queued {
		t.Error("still shown as queued once begun")
	}
}

func TestAWebhookCallWaitsItsTurn(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	hook := workflow.Trigger{ID: "hook1", Type: workflow.TriggerWebhook, Enabled: true}
	d, err := workflow.New("inbox", []workflow.Step{{ID: "ok", Type: workflow.StepApproval, Message: "go?"}}, hook)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = d.WithLimits(workflow.Limits{OneAtATime: true}); err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(ctx, d); err != nil {
		t.Fatal(err)
	}
	first, err := workflow.StartFromHook(ctx, e.store, d, hook, "one", e.now)
	if err != nil {
		t.Fatal(err)
	}
	e.drive(t, first.ID)
	// The first is still going: the call is not turned away; it waits.
	second, err := workflow.StartFromHook(ctx, e.store, d, hook, "two", e.now)
	if err != nil {
		t.Fatalf("a call while the first run is going: %v", err)
	}
	if queued, err := workflow.Queued(ctx, e.store, second); err != nil || !queued {
		t.Errorf("second queued = %v, %v", queued, err)
	}
}

// A run waiting behind one of an older version is due as soon as that ends,
// not at the runner's next look at everything, up to a minute later.
func TestARunBehindAnOlderVersionTakesItsTurnAtOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	put := func(message string) workflow.Definition {
		d, err := workflow.New("tidy", []workflow.Step{{ID: "ok", Type: workflow.StepApproval, Message: message}})
		if err != nil {
			t.Fatal(err)
		}
		if d, err = d.WithLimits(workflow.Limits{OneAtATime: true}); err != nil {
			t.Fatal(err)
		}
		if d, err = e.store.PutWorkflow(ctx, d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := e.begin(t, put("go?"), "one")
	second := e.begin(t, put("go on?"), "two")
	third := e.begin(t, put("and now?"), "three")
	e.drive(t, first)
	due := func(id string) bool {
		runs, err := e.store.DueRuns(ctx, e.now, 10)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(runs, func(r workflow.Run) bool { return r.ID == id })
	}
	if due(second) || due(third) {
		t.Fatal("a run waiting its turn is looked at all the time")
	}
	if _, err := e.store.CancelRun(ctx, first); err != nil {
		t.Fatal(err)
	}
	if !due(second) || !due(third) {
		t.Errorf("after the first ended: second due %v, third due %v", due(second), due(third))
	}
}
