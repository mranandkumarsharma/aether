package workflow

import (
	"fmt"
	"time"
)

// TriggerTimer starts a run at regular intervals while Aether is running.
const TriggerTimer = "timer"

const (
	maxTriggers     = 5
	minTimerEvery   = time.Minute
	maxTimerEvery   = 7 * 24 * time.Hour
	maxTriggerInput = 4 << 10
	// defaultTimerInput is what a timer's run is given when none is written.
	defaultTimerInput = "scheduled run"
)

// Trigger says when a workflow starts by itself. Starting one by hand, from the
// page, the command line, or the API, needs no trigger.
type Trigger struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Every is how often a timer fires, such as 1h. Runs missed while Aether
	// was off are not made up, and a timer waits while its last run is still
	// going.
	Every string `json:"every,omitempty"`
	// Input is the text each run is given.
	Input string `json:"input,omitempty"`
	// Enabled switches the trigger on. Saving a trigger that is off starts
	// nothing.
	Enabled bool `json:"enabled,omitempty"`
}

// Interval is how often a timer fires.
func (t Trigger) Interval() time.Duration {
	d, _ := time.ParseDuration(t.Every)
	return d
}

// RunInput is the input of a run this trigger starts.
func (t Trigger) RunInput() string {
	if t.Input == "" {
		return defaultTimerInput
	}
	return t.Input
}

func checkTriggers(triggers []Trigger) error {
	if len(triggers) > maxTriggers {
		return fmt.Errorf("a workflow has at most %d triggers", maxTriggers)
	}
	seen := map[string]bool{}
	for _, t := range triggers {
		if !name.MatchString(t.ID) || seen[t.ID] {
			return fmt.Errorf("trigger id %q is invalid or repeated", t.ID)
		}
		seen[t.ID] = true
		if t.Type != TriggerTimer {
			return fmt.Errorf("trigger %q: type must be %s", t.ID, TriggerTimer)
		}
		if d, err := time.ParseDuration(t.Every); err != nil || d < minTimerEvery || d > maxTimerEvery {
			return fmt.Errorf("trigger %q: every must be from %s to %s, such as 6h", t.ID, minTimerEvery, maxTimerEvery)
		}
		if len(t.Input) > maxTriggerInput {
			return fmt.Errorf("trigger %q: the input is longer than %d KiB", t.ID, maxTriggerInput>>10)
		}
	}
	return nil
}

// Timer is when a timer fires next, and the run it last started.
type Timer struct {
	Key     string
	Next    time.Time
	LastRun string
}

// TimerKey names a timer by its workflow and trigger, so that it carries over to
// a new version of the workflow.
func TimerKey(workflowName, triggerID string) string { return workflowName + "/" + triggerID }
