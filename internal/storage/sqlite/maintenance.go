package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

// ErrBackupExists means a backup would have replaced a file.
var ErrBackupExists = errors.New("a file is already there")

// Backup writes a complete, compact copy of the database to a new file that
// only the user can read.
func (s *Maintenance) Backup(ctx context.Context, path string) error {
	// Created first, so that the copy is never readable by others. SQLite
	// writes into a file only while it is empty.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return ErrBackupExists
	}
	if err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("create backup file: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write backup: %w", err)
	}
	return nil
}

// errOnlyCounting abandons the transaction of a dry run.
var errOnlyCounting = errors.New("only counting")

// DeleteHistory removes runs that finished before the given time, with their
// events, tool calls, and approvals. Unfinished runs are never touched, nor is
// a run belonging to a workflow run that is being kept, a workflow run started
// by one that is being kept, or a turn of a chat with a later turn that is
// being kept. With dryRun, it only reports how many it would remove.
func (s *Maintenance) DeleteHistory(ctx context.Context, before time.Time, dryRun bool) (executions, workflowRuns int, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		remove := func(query string, args ...any) (int, error) {
			res, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				return 0, fmt.Errorf("delete history: %w", err)
			}
			n, err := res.RowsAffected()
			return int(n), err
		}

		const oldRuns = `SELECT r.id FROM workflow_runs r WHERE r.state IN (?1, ?2, ?3) AND r.updated_at < ?4
			AND NOT EXISTS (SELECT 1 FROM workflow_runs p WHERE p.id = r.parent_run_id
				AND NOT (p.state IN (?1, ?2, ?3) AND p.updated_at < ?4))`
		finished := []any{workflow.RunCompleted, workflow.RunFailed, workflow.RunCancelled, before.UnixNano()}
		if _, err := remove(`DELETE FROM workflow_steps WHERE run_id IN (`+oldRuns+`)`, finished...); err != nil {
			return err
		}
		if workflowRuns, err = remove(`DELETE FROM workflow_runs WHERE id IN (`+oldRuns+`)`, finished...); err != nil {
			return err
		}

		// Chosen after the workflow runs, so only the remaining ones protect.
		const old = `SELECT e.id FROM executions e WHERE e.state IN (?1, ?2, ?3) AND e.updated_at < ?4
			AND e.id NOT IN (SELECT execution_id FROM workflow_steps)
			AND NOT EXISTS (SELECT 1 FROM executions o JOIN sessions s ON s.id = o.session_id
				WHERE o.session_id = e.session_id AND s.chat = 1
				AND NOT (o.state IN (?1, ?2, ?3) AND o.updated_at < ?4))`
		done := []any{execution.StateCompleted, execution.StateFailed, execution.StateCancelled, before.UnixNano()}
		// Rows that refer to others go first.
		for _, table := range []string{"approvals", "tool_invocations", "execution_events"} {
			if _, err := remove(`DELETE FROM `+table+` WHERE execution_id IN (`+old+`)`, done...); err != nil {
				return err
			}
		}
		if executions, err = remove(`DELETE FROM executions WHERE id IN (`+old+`)`, done...); err != nil {
			return err
		}
		if _, err := remove(`DELETE FROM sessions WHERE id NOT IN (SELECT session_id FROM executions)`); err != nil {
			return err
		}
		if dryRun {
			return errOnlyCounting
		}
		return nil
	})
	if errors.Is(err, errOnlyCounting) {
		return executions, workflowRuns, nil
	}
	if err != nil {
		return 0, 0, err
	}
	if !dryRun && executions+workflowRuns > 0 {
		// Gives the freed space back to the disk.
		if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
			return executions, workflowRuns, fmt.Errorf("history was deleted, but the file was not compacted: %w", err)
		}
	}
	return executions, workflowRuns, nil
}
