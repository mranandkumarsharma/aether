package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"aether/internal/execution"
)

// chatWithMemory makes a finished chat whose one turn saved a memory with a
// remember call, and returns the chat's ID and the memory's.
func chatWithMemory(t *testing.T, s *Store, agentID, n string) (string, string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	sess := execution.Session{ID: "chat_" + n, AgentID: agentID, CreatedAt: now}
	x := execution.Execution{ID: "exec_" + n, AgentID: agentID, AgentVersion: 1, SessionID: sess.ID,
		State: execution.StateQueued, Input: "in", CreatedAt: now, UpdatedAt: now}
	if err := s.CreateExecution(ctx, sess, x); err != nil {
		t.Fatal(err)
	}
	call := "inv_" + n
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE sessions SET chat = 1 WHERE id = ?`, []any{sess.ID}},
		{`UPDATE executions SET state = ? WHERE id = ?`, []any{execution.StateCompleted, x.ID}},
		{`INSERT INTO tool_invocations (` + invocationColumns + `) VALUES (?, ?, 'c', 1, 0, 'remember', '1', '{}', 0, 'SUCCEEDED', '', '', ?, ?)`,
			[]any{call, x.ID, now.UnixNano(), now.UnixNano()}},
	} {
		if _, err := s.db.ExecContext(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddMemory(ctx, "a1", call, "fact "+n); err != nil {
		t.Fatal(err)
	}
	return sess.ID, call
}

func TestDeletingAChatCanForgetWhatItSaved(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, _ := seed(t, s)
	kept, keptMemory := chatWithMemory(t, s, a.ID, "a")
	forgotten, _ := chatWithMemory(t, s, a.ID, "b")
	// One the agent saved elsewhere, such as in a run on its own.
	if err := s.AddMemory(ctx, "a1", "inv_other", "from elsewhere"); err != nil {
		t.Fatal(err)
	}

	saved, err := s.ChatMemories(ctx, forgotten)
	if err != nil || len(saved) != 1 || saved[0].Text != "fact b" {
		t.Fatalf("chat memories = %+v, %v", saved, err)
	}

	// Deleted without forgetting: the memory stays.
	if err := s.DeleteChat(ctx, kept, false); err != nil {
		t.Fatal(err)
	}
	// Deleted forgetting: only that chat's memory goes.
	if err := s.DeleteChat(ctx, forgotten, true); err != nil {
		t.Fatal(err)
	}
	left, err := s.Memories(ctx, "a1", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, m := range left {
		ids[m.ID] = true
	}
	if len(left) != 2 || !ids[keptMemory] || !ids["inv_other"] {
		t.Errorf("memories left = %+v", left)
	}
	if _, err := s.ChatMemories(ctx, "chat_missing"); err != nil {
		t.Errorf("memories of a missing chat: %v", err)
	}
	if err := s.DeleteChat(ctx, forgotten, true); !errors.Is(err, execution.ErrNotFound) {
		t.Errorf("second delete = %v", err)
	}
}

func TestOldChatsKeepTheModelTheyBeganWith(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, x := seed(t, s)
	// A chat from before models were fixed: no model of its own.
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET chat = 1, model = '' WHERE id = ?`, x.SessionID); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../../migrations/0023_chat_model_fixed.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, string(sql)); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSession(ctx, x.SessionID)
	if err != nil || got.Model != a.Model {
		t.Errorf("model = %q, want %q (%v)", got.Model, a.Model, err)
	}
}

// Only a workflow's name has a part after "~" that is not its owner's.
func TestAChatsTitleIsShownWhole(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, _ := seed(t, s)
	chat, _ := chatWithMemory(t, s, a.ID, "one")
	title := "what is in ~/Documents?"
	if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET title = ? WHERE id = ?`, title, chat); err != nil {
		t.Fatal(err)
	}
	found, err := s.ExecutionSources(ctx, []string{"exec_one"})
	if err != nil || found["exec_one"].Name != title {
		t.Fatalf("source = %+v, %v", found, err)
	}
}
