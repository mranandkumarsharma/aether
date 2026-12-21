package workflow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// maxInLine is how many runs of a one-at-a-time workflow may wait for their
// turn before a webhook call is turned away.
const maxInLine = 100

// hookStarts lets one webhook call at a time decide whether to start a run,
// so that two calls at once cannot both start one.
var hookStarts sync.Mutex

// StartFromHook starts a run of d for its webhook trigger t, given the body of
// the call, or the trigger's input if the body is empty. While the trigger's
// last run is still going a call starts nothing and gets ErrBusy, as a timer
// waits; the caller may try again later. The secret is checked by the caller.
func StartFromHook(ctx context.Context, store Store, d Definition, t Trigger, body string, now time.Time) (Run, error) {
	if t.Type != TriggerWebhook {
		return Run{}, fmt.Errorf("%w: trigger %q is not a webhook", ErrNotFound, t.ID)
	}
	hookStarts.Lock()
	defer hookStarts.Unlock()
	key := TimerKey(d.Name, t.ID)
	timer, found, err := store.Timer(ctx, key)
	if err != nil {
		return Run{}, err
	}
	if !found {
		if err := store.StartTimer(ctx, key, t.Spec(), now); err != nil {
			return Run{}, err
		}
	} else if d.Limits.OneAtATime {
		// The call waits in line, up to a point.
		if n, err := store.Unfinished(ctx, d.Name); err != nil {
			return Run{}, err
		} else if n >= maxInLine {
			logHook(ctx, store, key, TimerEvent{At: now, Outcome: TimerSkipped, Detail: fmt.Sprintf("%d runs already waiting", n)})
			return Run{}, fmt.Errorf("%w: %d runs already waiting", ErrBusy, n)
		}
	} else if timer.LastRun != "" {
		last, _, err := store.GetRun(ctx, timer.LastRun)
		if err == nil && !last.State.Terminal() {
			logHook(ctx, store, key, TimerEvent{At: now, Outcome: TimerSkipped, RunID: last.ID, Detail: "the last run was still going"})
			return Run{}, fmt.Errorf("%w: %s", ErrBusy, last.ID)
		}
	}
	input := body
	if strings.TrimSpace(input) == "" {
		input = t.RunInput()
	}
	run, err := StartRun(ctx, store, d, input)
	if err == nil {
		run.TriggerID = t.ID
		err = store.CreateRun(ctx, run)
	}
	if err != nil {
		logHook(ctx, store, key, TimerEvent{At: now, Outcome: TimerFailed, Detail: truncate(err.Error(), 300)})
		return Run{}, err
	}
	logHook(ctx, store, key, TimerEvent{At: now, Outcome: TimerStarted, RunID: run.ID})
	return run, store.NoteTimerRun(ctx, key, run.ID)
}

// RefuseHook records a call that was turned away, such as for a wrong secret.
func RefuseHook(ctx context.Context, store Store, d Definition, t Trigger, now time.Time, why string) {
	logHook(ctx, store, TimerKey(d.Name, t.ID), TimerEvent{At: now, Outcome: TimerRefused, Detail: truncate(why, 300)})
}

// logHook adds to a webhook's history. Losing an entry loses no run, so a
// failure to write one is not reported.
func logHook(ctx context.Context, store Store, key string, e TimerEvent) {
	_ = store.LogTimer(ctx, key, e)
}
