package workflow_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"aether/internal/workflow"
)

func TestCronTimerFiresAtItsTime(t *testing.T) {
	e := newEnv(t)
	// The test clock reads 09:00 UTC on 12 December 2026, a Saturday.
	e.put(t, []workflow.Trigger{{ID: "weekdays", Type: workflow.TriggerTimer, Cron: "30 9 * * MON-FRI", Zone: "UTC", Enabled: true}},
		agentStep("a", "echo", "{{input}}"))
	tick := func(after time.Duration) int {
		e.pass(after)
		if err := e.runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		return len(e.runs(t))
	}
	// It is first seen at 09:00 on a Saturday; the next time is Monday 09:30.
	if n := tick(0); n != 0 {
		t.Fatalf("started at once: %d runs", n)
	}
	if n := tick(24 * time.Hour); n != 0 {
		t.Fatalf("fired on a Sunday: %d runs", n)
	}
	if n := tick(24*time.Hour + 20*time.Minute); n != 0 {
		t.Fatalf("fired before 09:30 on Monday: %d runs", n)
	}
	if n := tick(11 * time.Minute); n != 1 {
		t.Fatalf("did not fire at 09:30 on Monday: %d runs", n)
	}
	if got := e.runs(t)[0]; got.TriggerID != "weekdays" {
		t.Fatalf("run = %+v", got)
	}
	// It is not made up for, and the next time is Tuesday.
	if n := tick(time.Minute); n != 1 {
		t.Fatalf("fired again at once: %d runs", n)
	}
}

func TestTimerLogRecordsStartsSkipsAndFailures(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	d := e.put(t, every("1h", true), agentStep("a", "echo", "{{input}}"))
	key := workflow.TimerKey(d.Name, "hourly")
	tick := func(after time.Duration) {
		e.pass(after)
		if err := e.runner.Tick(ctx); err != nil {
			// A failed start is reported; the log is what these tests look at.
			t.Log(err)
		}
	}
	events := func() []workflow.TimerEvent {
		t.Helper()
		got, err := e.store.TimerLog(ctx, key, 10)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	tick(0)
	if len(events()) != 0 {
		t.Fatalf("logged before it was due: %+v", events())
	}
	tick(61 * time.Minute)
	got := events()
	if len(got) != 1 || got[0].Outcome != workflow.TimerStarted || got[0].RunID == "" || !got[0].At.Equal(e.now) {
		t.Fatalf("events = %+v", got)
	}
	// The run has not finished, so the next time it waits.
	tick(61 * time.Minute)
	got = events()
	if len(got) != 2 || got[0].Outcome != workflow.TimerSkipped || got[0].RunID != got[1].RunID {
		t.Fatalf("events = %+v", got)
	}
	e.drive(t, got[1].RunID)
	tick(61 * time.Minute)
	if got = events(); len(got) != 3 || got[0].Outcome != workflow.TimerStarted || got[0].RunID == got[2].RunID {
		t.Fatalf("events = %+v", got)
	}

	// An agent that has gone means no run can be made.
	e.drive(t, got[0].RunID)
	agents, err := e.store.ListAgents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if a.Name == "echo" {
			if err := e.store.RemoveAgent(ctx, a.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	tick(61 * time.Minute)
	if got = events(); len(got) != 4 || got[0].Outcome != workflow.TimerFailed || !strings.Contains(got[0].Detail, "echo") {
		t.Fatalf("events = %+v", got)
	}
}

func TestTimerLogKeepsOnlyTheLatest(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i := range 60 {
		if err := e.store.LogTimer(ctx, "w/t", workflow.TimerEvent{At: e.now, Outcome: workflow.TimerSkipped, Detail: strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.store.TimerLog(ctx, "w/t", 100)
	if err != nil || len(got) != 50 || got[0].Detail != "59" || got[49].Detail != "10" {
		t.Fatalf("%d events, first %q, %v", len(got), got[0].Detail, err)
	}
	// Another timer's history is its own.
	if other, _ := e.store.TimerLog(ctx, "w/other", 10); len(other) != 0 {
		t.Fatalf("other = %+v", other)
	}
}

func TestChangingAScheduleStartsCountingAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.put(t, every("24h", true), agentStep("a", "echo", "{{input}}"))
	tick := func(after time.Duration) int {
		e.pass(after)
		if err := e.runner.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		return len(e.runs(t))
	}
	tick(0) // The timer is first seen, and is due in 24 hours.
	// The schedule is changed to every 10 minutes. The old time, 24 hours away,
	// does not count any more.
	e.put(t, every("10m", true), agentStep("a", "echo", "{{input}}"))
	if n := tick(time.Minute); n != 0 {
		t.Fatalf("started at once: %d runs", n)
	}
	if n := tick(8 * time.Minute); n != 0 {
		t.Fatalf("fired early: %d runs", n)
	}
	if n := tick(2 * time.Minute); n != 1 {
		t.Fatalf("did not fire 10 minutes after the change: %d runs", n)
	}
	// A new version with the same schedule changes nothing. The first run is
	// finished, since a timer waits for its last run.
	e.drive(t, e.runs(t)[0].ID)
	e.put(t, every("10m", true), agentStep("a", "echo", "{{input}}"), agentStep("b", "echo", "{{input}}"))
	if n := tick(11 * time.Minute); n != 2 {
		t.Fatalf("a new version with the same schedule: %d runs", n)
	}
}
