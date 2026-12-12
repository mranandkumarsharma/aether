package workflow_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"aether/internal/attention"
	"aether/internal/workflow"
)

// The watcher reads the real store: a workflow that asks a question is found,
// and is not found once it is answered.
func TestWatcherSeesAWorkflowWaitingForAnAnswer(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var told []string
	send := func(_ context.Context, _, message string) error { told = append(told, message); return nil }
	w := attention.New(e.store, send, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))

	id := e.start(t, "x", workflow.Step{ID: "ok", Type: workflow.StepApproval, Message: "go on?"})
	if run, _ := e.drive(t, id); run.State != workflow.RunWaiting {
		t.Fatalf("run = %s", run.State)
	}
	if err := w.Check(ctx); err != nil || len(told) != 1 || !strings.Contains(told[0], "workflow is waiting for your answer") {
		t.Fatalf("told %q, %v", told, err)
	}
	if err := workflow.Decide(ctx, e.store, id, "ok", true); err != nil {
		t.Fatal(err)
	}
	e.drive(t, id)
	if err := w.Check(ctx); err != nil || len(told) != 1 {
		t.Fatalf("told again: %q, %v", told, err)
	}
}
