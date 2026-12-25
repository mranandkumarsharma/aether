package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"aether/internal/workflow"
)

// inbox stands in for Mail: newest first, as Mail gives it.
type inbox struct {
	mu            sync.Mutex
	mails         []workflow.Mail
	from, subject string
	looks         int
	fail          error
	box           string
}

func (b *inbox) recent(_ context.Context, from, subject string) (workflow.Inbox, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.looks++
	b.from, b.subject = from, subject
	return workflow.Inbox{Box: b.box, Mails: slices.Clone(b.mails)}, b.fail
}

// arrive adds mail, numbered on from n, newest first.
func (b *inbox) arrive(n, count int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range count {
		id := fmt.Sprint(n + i)
		b.mails = append([]workflow.Mail{{ID: id, Received: "2026-12-12 09:0" + fmt.Sprint(i%10), From: "ana@x.org", Subject: "s" + id}}, b.mails...)
	}
}

func mailTrigger(on bool) []workflow.Trigger {
	return []workflow.Trigger{{ID: "mail", Type: workflow.TriggerMail, From: "ana", Subject: "invoice", Enabled: on}}
}

// lookAgain lets a mail trigger's five minutes pass, then ticks.
func (e *env) lookAgain(t *testing.T) {
	t.Helper()
	e.pass(5 * time.Minute)
	e.look(t)
}

func TestAMailTriggerStartsARunForEachNewMailOnce(t *testing.T) {
	e := newEnv(t)
	box := &inbox{}
	box.arrive(1, 2)
	e.runner.Mail = box.recent
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))

	// What is there when it starts watching is left alone.
	e.look(t)
	if got := e.inputs(t); len(got) != 0 || box.from != "ana" || box.subject != "invoice" {
		t.Fatalf("started for mail already there: %v (from %q, subject %q)", got, box.from, box.subject)
	}
	// It looks every five minutes, not at every tick.
	box.arrive(3, 1)
	e.look(t)
	if box.looks != 1 || len(e.inputs(t)) != 0 {
		t.Fatalf("looked %d times, runs %v", box.looks, e.inputs(t))
	}
	e.lookAgain(t)
	if got := e.inputs(t); !slices.Equal(got, []string{"New mail #3 from ana@x.org: s3 (2026-12-12 09:00)"}) {
		t.Fatalf("inputs = %v", got)
	}
	for _, r := range e.runs(t) {
		if r.TriggerID != "mail" {
			t.Errorf("run names trigger %q", r.TriggerID)
		}
	}

	// Seven at once: five now, the oldest first, and two at the next look.
	box.arrive(4, 7)
	e.lookAgain(t)
	if n := len(e.inputs(t)); n != 6 {
		t.Fatalf("%d runs after seven new mails, want 6", n)
	}
	// A restarted daemon remembers what it saw.
	e.runner = e.newRunner()
	e.runner.Mail = box.recent
	e.lookAgain(t)
	e.lookAgain(t)
	if n := len(e.inputs(t)); n != 8 {
		t.Fatalf("%d runs, want 8", n)
	}

	// Switched off, it starts nothing; switched on again, it starts afresh.
	e.put(t, mailTrigger(false), agentStep("a", "echo", "{{input}}"))
	box.arrive(20, 1)
	e.lookAgain(t)
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	e.lookAgain(t)
	e.lookAgain(t)
	if n := len(e.inputs(t)); n != 8 {
		t.Fatalf("%d runs after switching off and on, want 8", n)
	}
}

func TestAMailTriggerThatCannotReadMailStartsNothing(t *testing.T) {
	e := newEnv(t)
	box := &inbox{fail: errors.New("Mail is not set up")}
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	// No mail on this account (a member's), then Mail failing.
	e.look(t)
	e.runner.Mail = box.recent
	box.arrive(1, 1)
	e.lookAgain(t)
	if got := e.inputs(t); len(got) != 0 {
		t.Fatalf("runs %v", got)
	}
	// Once Mail answers, it begins watching from what is there.
	box.fail = nil
	e.lookAgain(t)
	box.arrive(2, 1)
	e.lookAgain(t)
	if got := e.inputs(t); len(got) != 1 {
		t.Fatalf("runs %v", got)
	}
}

// A mail's sender and subject are from outside: the run's agent steps hold them.
func TestARunStartedByMailHoldsTextFromOutside(t *testing.T) {
	e := newEnv(t)
	box := &inbox{}
	e.runner.Mail = box.recent
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	e.look(t)
	box.arrive(1, 1)
	e.lookAgain(t)
	runs := e.runs(t)
	if len(runs) != 1 {
		t.Fatalf("runs %v", runs)
	}
	run, steps := e.drive(t, runs[0].ID)
	if run.State != workflow.RunCompleted || len(steps) != 1 {
		t.Fatalf("run %s %s, steps %s", run.State, run.Error, ids(steps))
	}
	x, err := e.store.GetExecution(context.Background(), steps[0].ExecutionID)
	if err != nil || !x.Held {
		t.Fatalf("held %v, %v", x.Held, err)
	}
}

// After signing in to another address, or a server numbering its mail anew, the
// numbers mean other mail: it starts afresh, not a run for each.
func TestAMailTriggerStartsAfreshInAnotherInbox(t *testing.T) {
	e := newEnv(t)
	box := &inbox{box: "a@x.org 1"}
	box.arrive(1, 2)
	e.runner.Mail = box.recent
	e.put(t, mailTrigger(true), agentStep("a", "echo", "{{input}}"))
	e.look(t)
	box.mails, box.box = nil, "b@x.org 1"
	box.arrive(500, 4)
	e.lookAgain(t)
	if got := e.inputs(t); len(got) != 0 {
		t.Fatalf("runs for another inbox's old mail: %v", got)
	}
	box.arrive(600, 1)
	e.lookAgain(t)
	if got := e.inputs(t); len(got) != 1 {
		t.Fatalf("runs %v", got)
	}
}
