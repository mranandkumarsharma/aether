package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/rules"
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

// A turn of a chat still in use is kept with the chat: the later turns are
// answers to it, and it may be what makes them hold text from outside.
func TestAChatInUseKeepsItsOldTurns(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, _ := seed(t, s)
	now := time.Now().UTC()
	turn := func(id, sess string) execution.Execution {
		return execution.Execution{ID: id, AgentID: a.ID, AgentVersion: 1, SessionID: sess,
			State: execution.StateQueued, Input: "in", CreatedAt: now, UpdatedAt: now}
	}
	finish := func(id string, daysAgo int) {
		t.Helper()
		if _, err := s.Transition(ctx, execution.Transition{ExecutionID: id,
			From: execution.StateQueued, To: execution.StateCancelled, Event: execution.EventCancelled}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.database.db.ExecContext(ctx, `UPDATE executions SET updated_at = ? WHERE id = ?`, now.AddDate(0, 0, -daysAgo).UnixNano(), id); err != nil {
			t.Fatal(err)
		}
	}
	for _, chat := range []string{"used", "old"} {
		if err := s.CreateExecution(ctx, execution.Session{ID: chat, AgentID: a.ID, CreatedAt: now, Chat: true}, turn(chat+"1", chat)); err != nil {
			t.Fatal(err)
		}
		finish(chat+"1", 60)
		if err := s.AddTurn(ctx, turn(chat+"2", chat)); err != nil {
			t.Fatal(err)
		}
	}
	finish("used2", 1)
	finish("old2", 50)
	if n, _, err := s.DeleteHistory(ctx, now.AddDate(0, 0, -30), false); err != nil || n != 2 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	if left, err := s.ListSessionExecutions(ctx, "used"); err != nil || len(left) != 2 {
		t.Errorf("the chat in use has %d turns, %v", len(left), err)
	}
	if _, err := s.GetSession(ctx, "old"); !errors.Is(err, execution.ErrNotFound) {
		t.Errorf("the old chat: %v", err)
	}
}

// A run started by one that is still going is read when that one goes on, so
// it stays until that one is deleted too.
func TestARunOfAWorkflowStillGoingIsKept(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	seed(t, s)
	d, err := workflow.New("f", []workflow.Step{{ID: "ask", Type: workflow.StepApproval, Message: "?"}})
	if err != nil {
		t.Fatal(err)
	}
	if d, err = s.PutWorkflow(ctx, d); err != nil {
		t.Fatal(err)
	}
	start := func(parent string) workflow.Run {
		t.Helper()
		run, err := workflow.StartRun(ctx, s, d, "x")
		if err != nil {
			t.Fatal(err)
		}
		run.ParentRunID = parent
		if err := s.CreateRun(ctx, run); err != nil {
			t.Fatal(err)
		}
		return run
	}
	parent := start("")
	child := start(parent.ID)
	if _, err := s.database.db.ExecContext(ctx, `UPDATE workflow_runs SET state = 'COMPLETED' WHERE id = ?`, child.ID); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if _, w, err := s.DeleteHistory(ctx, later, false); err != nil || w != 0 {
		t.Fatalf("deleted %d, %v", w, err)
	}
	if _, err := s.CancelRun(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, w, err := s.DeleteHistory(ctx, later, false); err != nil || w != 2 {
		t.Fatalf("once both ended, deleted %d, %v", w, err)
	}
}

// Counting stops at a number of runs: the latest count, not the oldest.
func TestTheLatestRunsAreCounted(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, x := seed(t, s)
	old := time.Now().Add(-24 * time.Hour).UnixNano()
	if _, err := s.database.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?1)
		INSERT INTO executions (id, agent_id, agent_version, session_id, state, input, created_at, updated_at)
		SELECT 'e' || i, ?2, 1, ?3, 'COMPLETED', '', ?4 + i, ?4 + i FROM n`, maxSummaries, a.ID, x.SessionID, old); err != nil {
		t.Fatal(err)
	}
	got, err := s.ExecutionsSince(ctx, time.Now().Add(-48*time.Hour))
	if err != nil || len(got) != maxSummaries {
		t.Fatalf("%d, %v", len(got), err)
	}
	if last := got[len(got)-1]; last.State != execution.StateQueued || !got[0].CreatedAt.Before(last.CreatedAt) {
		t.Errorf("the last counted is %+v", last)
	}
}

// Another agent that takes the name of a removed one is not given its rules.
func TestARemovedAgentLeavesNoRules(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, _ := seed(t, s)
	now := time.Now().UTC()
	for _, r := range []rules.Rule{{Tool: "notes_add", Agent: a.Name}, {Tool: "notes_add"}, {Tool: "notes_add", Agent: "other"}} {
		r.CreatedAt, r.Until = now, now.Add(time.Hour)
		if _, err := s.PutRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveAgent(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	left, err := s.ListRules(ctx)
	if err != nil || len(left) != 2 || left[0].Agent == a.Name || left[1].Agent == a.Name {
		t.Errorf("rules left: %+v, %v", left, err)
	}
}
