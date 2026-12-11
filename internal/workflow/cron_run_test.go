package workflow_test

import (
	"context"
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
