// Package attention tells a person when something is waiting for them: an
// approval to give, a workflow question to answer, or an action whose outcome
// they must settle. Unattended runs otherwise stop and wait with nobody told.
//
// It only reads what the store already holds, and it shows a notification; it
// decides nothing and changes nothing. What is waiting is never put in the
// notification, since it may hold file contents or other private text.
package attention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

// Source is what the watcher reads.
type Source interface {
	ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error)
	WaitingRuns(ctx context.Context) ([]workflow.Run, error)
}

// Send shows a notification.
type Send func(ctx context.Context, title, message string) error

// Watcher looks for things that need a person, and says so once for each.
type Watcher struct {
	source   Source
	send     Send
	log      *slog.Logger
	interval time.Duration
	// seen is what has been told, by kind and ID. It is kept in memory, so after
	// a restart whatever is still waiting is told once as a summary.
	seen    map[string]bool
	started bool
}

// New returns a watcher that looks every interval.
func New(source Source, send Send, interval time.Duration, log *slog.Logger) *Watcher {
	return &Watcher{source: source, send: send, log: log, interval: interval, seen: map[string]bool{}}
}

// Run looks until ctx ends.
func (w *Watcher) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		if err := w.Check(ctx); err != nil && ctx.Err() == nil {
			w.log.Warn("could not check for things waiting for you", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Check looks once. It tells about what is new since the last look, in one
// notification however many things there are.
func (w *Watcher) Check(ctx context.Context) error {
	now := map[string]string{}
	add := func(kind, id, words string) { now[kind+" "+id] = words }

	xs, err := w.source.ListExecutions(ctx, execution.StateWaitingForApproval, execution.StateRecoveryRequired)
	if err != nil {
		return fmt.Errorf("list executions: %w", err)
	}
	for _, x := range xs {
		if x.State == execution.StateRecoveryRequired {
			add("exec", x.ID, "an action whose outcome is not known needs you to say what happened")
		} else {
			add("exec", x.ID, "an agent is waiting for your approval")
		}
	}
	runs, err := w.source.WaitingRuns(ctx)
	if err != nil {
		return fmt.Errorf("list runs: %w", err)
	}
	for _, r := range runs {
		if r.State == workflow.RunWaiting {
			add("run", r.ID, "a workflow is waiting for your answer")
		}
	}

	var fresh, freshKeys []string
	for key, words := range now {
		if !w.seen[key] {
			fresh, freshKeys = append(fresh, words), append(freshKeys, key)
		}
	}
	first := !w.started
	w.seen, w.started = map[string]bool{}, true
	for key := range now {
		w.seen[key] = true
	}
	if len(fresh) == 0 {
		return nil
	}
	var message string
	switch {
	case len(fresh) == 1:
		message = capitalize(fresh[0]) + ". Open the Aether page."
	case first:
		message = fmt.Sprintf("%d things are waiting for you. Open the Aether page.", len(fresh))
	default:
		message = fmt.Sprintf("%d new things are waiting for you. Open the Aether page.", len(fresh))
	}
	if err := w.send(ctx, "Aether needs you", message); err != nil {
		// Told again at the next look, since it was not shown.
		for _, key := range freshKeys {
			delete(w.seen, key)
		}
		return fmt.Errorf("show notification: %w", err)
	}
	return nil
}

func capitalize(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-32) + s[1:]
}
