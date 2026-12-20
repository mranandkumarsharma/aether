package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestWritesChangeTheVersionAndWakeWaiters(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "a.db"))
	ctx := context.Background()
	start := s.ChangeVersion()

	// Reading changes nothing, even inside a transaction.
	if _, err := s.ListWorkflows(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.tx(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, `SELECT 1`); return err }); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHookSecret(ctx, "never", "h", time.Now()); err != nil {
		t.Fatal(err)
	}
	start = s.ChangeVersion()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM workflow_hook_secrets WHERE key = 'nothing'`); err != nil {
		t.Fatal(err)
	}
	if err := s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM workflow_hook_secrets`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if s.ChangeVersion() != start {
		t.Fatal("a read, or a write that changed no row, changed the version")
	}
	// A plain write, and a transaction, each change it.
	if err := s.SetHookSecret(ctx, "k", "h", time.Now()); err != nil {
		t.Fatal(err)
	}
	afterWrite := s.ChangeVersion()
	if afterWrite == start {
		t.Fatal("a write did not change the version")
	}
	seed(t, s)
	if s.ChangeVersion() == afterWrite {
		t.Fatal("a transaction did not change the version")
	}

	// A waiter returns at once for an old version, and wakes at the next write.
	if got := s.WaitForChange(ctx, start); got == start {
		t.Fatal("waiting on an old version did not return the new one")
	}
	now := s.ChangeVersion()
	done := make(chan string)
	go func() { done <- s.WaitForChange(ctx, now) }()
	select {
	case <-done:
		t.Fatal("returned before anything changed")
	case <-time.After(100 * time.Millisecond):
	}
	if err := s.SetFolderSeen(ctx, "k", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got == now {
			t.Fatal("woke with the same version")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a write did not wake the waiter")
	}
	// Waiting ends with its context.
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if got := s.WaitForChange(short, s.ChangeVersion()); got != s.ChangeVersion() {
		t.Fatalf("got %q", got)
	}
}
