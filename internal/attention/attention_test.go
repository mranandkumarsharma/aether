package attention_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"aether/internal/attention"
	"aether/internal/execution"
	"aether/internal/workflow"
)

type source struct {
	executions []execution.Execution
	runs       []workflow.Run
	err        error
}

func (s *source) ListExecutions(_ context.Context, states ...execution.State) ([]execution.Execution, error) {
	var out []execution.Execution
	for _, x := range s.executions {
		for _, st := range states {
			if x.State == st {
				out = append(out, x)
			}
		}
	}
	return out, s.err
}

// WaitingRuns answers as the store does: only runs that are waiting.
func (s *source) WaitingRuns(context.Context) ([]workflow.Run, error) {
	var out []workflow.Run
	for _, r := range s.runs {
		if r.State == workflow.RunWaiting {
			out = append(out, r)
		}
	}
	return out, s.err
}

type shown struct{ title, message string }

func watcher(src *source, out *[]shown, fail *bool) *attention.Watcher {
	send := func(_ context.Context, title, message string) error {
		if *fail {
			return errors.New("no notification centre")
		}
		*out = append(*out, shown{title, message})
		return nil
	}
	return attention.New(src, send, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestWatcherTellsOnceForEachNewThing(t *testing.T) {
	src := &source{}
	var out []shown
	fail := false
	w := watcher(src, &out, &fail)
	ctx := context.Background()
	check := func() {
		t.Helper()
		if err := w.Check(ctx); err != nil {
			t.Fatal(err)
		}
	}

	check()
	if len(out) != 0 {
		t.Fatalf("told about nothing: %+v", out)
	}
	src.executions = []execution.Execution{{ID: "exec_1", State: execution.StateWaitingForApproval, Input: "secret contents"}}
	check()
	if len(out) != 1 || out[0].title != "Aether needs you" || !strings.Contains(out[0].message, "waiting for your approval") ||
		strings.Contains(out[0].message, "secret") {
		t.Fatalf("out = %+v", out)
	}
	// The same thing is not told again.
	check()
	check()
	if len(out) != 1 {
		t.Fatalf("told again: %+v", out)
	}
	// Two new things, of different kinds, are one notification.
	src.executions = append(src.executions, execution.Execution{ID: "exec_2", State: execution.StateRecoveryRequired})
	src.runs = []workflow.Run{{ID: "run_1", State: workflow.RunWaiting}, {ID: "run_2", State: workflow.RunRunning}}
	check()
	if len(out) != 2 || !strings.Contains(out[1].message, "2 new things") {
		t.Fatalf("out = %+v", out)
	}
	// Only waiting runs count, and what is answered is forgotten.
	src.executions, src.runs = nil, nil
	check()
	if len(out) != 2 {
		t.Fatalf("out = %+v", out)
	}
}

func TestWatcherSummarisesWhatWaitedWhileItWasOff(t *testing.T) {
	src := &source{executions: []execution.Execution{
		{ID: "a", State: execution.StateWaitingForApproval}, {ID: "b", State: execution.StateWaitingForApproval},
		{ID: "c", State: execution.StateWaitingForApproval},
	}}
	var out []shown
	fail := false
	if err := watcher(src, &out, &fail).Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || !strings.Contains(out[0].message, "3 things are waiting") {
		t.Fatalf("out = %+v", out)
	}
}

func TestWatcherTriesAgainWhenANotificationFailed(t *testing.T) {
	src := &source{executions: []execution.Execution{{ID: "a", State: execution.StateWaitingForApproval}}}
	var out []shown
	fail := true
	w := watcher(src, &out, &fail)
	ctx := context.Background()
	if err := w.Check(ctx); err == nil {
		t.Fatal("a failure to show was hidden")
	}
	fail = false
	if err := w.Check(ctx); err != nil || len(out) != 1 {
		t.Fatalf("out = %+v, %v", out, err)
	}
	if err := w.Check(ctx); err != nil || len(out) != 1 {
		t.Fatalf("told again: %+v, %v", out, err)
	}
}

func TestWatcherReportsAStoreFailure(t *testing.T) {
	var out []shown
	fail := false
	if err := watcher(&source{err: errors.New("database is locked")}, &out, &fail).Check(context.Background()); err == nil {
		t.Fatal("a store failure was hidden")
	}
}

func TestWatcherStopsWithItsContext(t *testing.T) {
	var out []shown
	fail := false
	w := watcher(&source{}, &out, &fail)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watcher did not stop")
	}
}
