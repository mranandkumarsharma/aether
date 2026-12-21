package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func TestBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := open(t, filepath.Join(dir, "aether.db"))
	_, x := seed(t, s)
	copyPath := filepath.Join(dir, "copy.db")
	if err := s.Backup(ctx, copyPath); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(copyPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup = %v, %v", info.Mode(), err)
	}
	restored := open(t, copyPath)
	if got, err := restored.GetExecution(ctx, x.ID); err != nil || got.Input != x.Input {
		t.Fatalf("restored = %+v, %v", got, err)
	}
	// Never over an existing file, least of all the database itself.
	for _, path := range []string{copyPath, filepath.Join(dir, "aether.db")} {
		if err := s.Backup(ctx, path); !errors.Is(err, ErrBackupExists) {
			t.Errorf("backup over %s = %v", filepath.Base(path), err)
		}
	}
	if _, err := s.GetExecution(ctx, x.ID); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteHistory(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, queued := seed(t, s)
	now := time.Now().UTC()
	record := func(id string) (execution.Session, execution.Execution) {
		sess := execution.Session{ID: "sess_" + id, AgentID: a.ID, CreatedAt: now}
		return sess, execution.Execution{ID: id, AgentID: a.ID, AgentVersion: 1, SessionID: sess.ID,
			State: execution.StateQueued, Input: "in", CreatedAt: now, UpdatedAt: now}
	}
	finish := func(id string) {
		t.Helper()
		if _, err := s.Transition(ctx, execution.Transition{ExecutionID: id,
			From: execution.StateQueued, To: execution.StateCancelled, Event: execution.EventCancelled}); err != nil {
			t.Fatal(err)
		}
	}
	// A finished run, and a finished step of a workflow run that still waits.
	doneSession, done := record("done")
	if err := s.CreateExecution(ctx, doneSession, done); err != nil {
		t.Fatal(err)
	}
	finish("done")
	d, err := workflow.New("f", []workflow.Step{{ID: "do", Type: workflow.StepAgent, Agent: "a1", Input: "x"},
		{ID: "ask", Type: workflow.StepApproval, Message: "?"}})
	if err != nil {
		t.Fatal(err)
	}
	if d, err = s.PutWorkflow(ctx, d); err != nil {
		t.Fatal(err)
	}
	run, err := workflow.StartRun(ctx, s, d, "x")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	sess, x := record("step")
	err = s.Advance(ctx, workflow.Advance{
		RunID: run.ID, From: workflow.RunRunning, To: workflow.RunRunning, Engine: run.Engine,
		Write:  []workflow.RunStep{{Position: 0, ID: "do", Type: workflow.StepAgent, AgentID: a.ID, State: workflow.StepRunning, ExecutionID: x.ID}},
		Starts: []workflow.Start{{Session: sess, Execution: x}},
	})
	if err != nil {
		t.Fatal(err)
	}
	finish("step")

	exists := func(id string) bool {
		_, err := s.GetExecution(ctx, id)
		return err == nil
	}
	later := time.Now().Add(time.Hour)
	if n, w, err := s.DeleteHistory(ctx, time.Now().Add(-time.Hour), false); err != nil || n != 0 || w != 0 {
		t.Fatalf("nothing is that old: %d, %d, %v", n, w, err)
	}
	if n, w, err := s.DeleteHistory(ctx, later, true); err != nil || n != 1 || w != 0 {
		t.Fatalf("dry run = %d, %d, %v", n, w, err)
	}
	if !exists("done") {
		t.Fatal("a dry run deleted")
	}
	if n, w, err := s.DeleteHistory(ctx, later, false); err != nil || n != 1 || w != 0 {
		t.Fatalf("delete = %d, %d, %v", n, w, err)
	}
	if exists("done") || !exists("step") || !exists(queued.ID) {
		t.Fatalf("done %v, step %v, queued %v", exists("done"), exists("step"), exists(queued.ID))
	}
	if events, err := s.ListEvents(ctx, "done", 0, 10); err != nil || len(events) != 0 {
		t.Fatalf("events left = %v, %v", events, err)
	}

	// Once its workflow run has finished, both go together.
	if _, err := s.CancelRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if n, w, err := s.DeleteHistory(ctx, time.Now().Add(time.Hour), false); err != nil || n != 1 || w != 1 {
		t.Fatalf("delete after the workflow = %d, %d, %v", n, w, err)
	}
	if exists("step") || !exists(queued.ID) {
		t.Fatal("wrong runs deleted")
	}
	if _, err := s.GetAgent(ctx, a.ID); err != nil {
		t.Fatal("the agent was deleted")
	}
}
