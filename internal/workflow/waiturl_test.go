package workflow_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"aether/internal/workflow"
)

// page stands in for a web page the test changes.
type page struct {
	mu    sync.Mutex
	text  string
	err   error
	looks int
}

func (p *page) look(_ context.Context, _, url string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.looks++
	return p.text, p.err
}

func (p *page) set(text string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text, p.err = text, err
}

// watchUntil drives a run, letting background looks finish between passes.
func watchUntil(t *testing.T, e *env, id string, done func(workflow.Run) bool) (workflow.Run, []workflow.RunStep) {
	t.Helper()
	for range 50 {
		run, rows := e.drive(t, id)
		if done(run) {
			return run, rows
		}
		time.Sleep(10 * time.Millisecond)
	}
	return e.drive(t, id)
}

func TestWaitForAWebPage(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := &page{text: "price: 10"}
	e.runner.Look = p.look
	id := e.start(t, "x",
		workflow.Step{ID: "watch", Type: workflow.StepWaitURL, Agent: "web", Input: "https://shop.example/item", Every: "5m", Duration: "1h"},
		agentStep("after", "echo", "{{steps.watch.output}}"))

	// It asks first, saying exactly what it will do, and looks at nothing.
	run, rows := e.drive(t, id)
	if run.State != workflow.RunWaiting || !strings.Contains(rows[0].Prompt, "Watch https://shop.example/item every 5m, until it changes, for at most 1h?") || p.looks != 0 {
		t.Fatalf("before approval: %s %q, %d looks", run.State, rows[0].Prompt, p.looks)
	}
	if err := workflow.Decide(ctx, e.store, id, "watch", true); err != nil {
		t.Fatal(err)
	}
	// The first look sees the page as it is; nothing has changed yet.
	watchUntil(t, e, id, func(workflow.Run) bool { return p.looks >= 1 })
	e.drive(t, id)
	// The page changes; the next look, 5 minutes on, sees it.
	p.set("price: 8", nil)
	e.pass(6 * time.Minute)
	run, rows = watchUntil(t, e, id, func(r workflow.Run) bool { return r.State == workflow.RunCompleted })
	if run.State != workflow.RunCompleted || rows[0].Output != "price: 8" || rows[1].Output != "echo: price: 8" {
		t.Fatalf("after a change: %s, %s %q", run.State, ids(rows), rows[0].Output)
	}
}

func TestWatchingForTextAndRunningOutOfTime(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	p := &page{text: "status: pending"}
	e.runner.Look = p.look
	id := e.start(t, "x", workflow.Step{ID: "watch", Type: workflow.StepWaitURL, Agent: "web",
		Input: "https://status.example/order", Every: "1m", Duration: "10m", Value: "shipped"})
	e.drive(t, id)
	if err := workflow.Decide(ctx, e.store, id, "watch", true); err != nil {
		t.Fatal(err)
	}
	// A failed look is said, not fatal.
	p.set("", errors.New("site down"))
	_, rows := watchUntil(t, e, id, func(workflow.Run) bool { return p.looks >= 1 })
	_, rows = e.drive(t, id)
	if !strings.Contains(rows[0].Error, "site down") {
		t.Errorf("a failed look: %q", rows[0].Error)
	}
	// It never shows the text: after its 10 minutes, the step fails.
	p.set("status: pending", nil)
	e.pass(time.Hour)
	run, rows := watchUntil(t, e, id, func(r workflow.Run) bool { return r.State == workflow.RunFailed })
	if run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, `did not show "shipped" in time`) {
		t.Fatalf("out of time: %s %q", run.State, rows[0].Error)
	}
}

func TestAWatchCanBeTurnedDown(t *testing.T) {
	e := newEnv(t)
	p := &page{text: "x"}
	e.runner.Look = p.look
	id := e.start(t, "x", workflow.Step{ID: "watch", Type: workflow.StepWaitURL, Agent: "web", Input: "https://a.example/"})
	e.drive(t, id)
	if err := workflow.Decide(context.Background(), e.store, id, "watch", false); err != nil {
		t.Fatal(err)
	}
	if run, _ := e.drive(t, id); run.State != workflow.RunCancelled || p.looks != 0 {
		t.Fatalf("turned down: %s, %d looks", run.State, p.looks)
	}
}
