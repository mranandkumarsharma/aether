package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

const workflowColumns = `id, name, version, steps, created_at`

func scanWorkflow(r row) (workflow.Definition, error) {
	var d workflow.Definition
	var steps string
	var created int64
	if err := r.Scan(&d.ID, &d.Name, &d.Version, &steps, &created); err != nil {
		return d, err
	}
	d.Name, _, _ = strings.Cut(d.Name, "~")
	d.CreatedAt = fromNanos(created)
	if err := json.Unmarshal([]byte(steps), &d.Steps); err != nil {
		return d, fmt.Errorf("decode workflow steps: %w", err)
	}
	return d, nil
}

// PutWorkflow returns the current version if the steps are unchanged, and
// otherwise stores the next version. Runs keep the version they started with.
func (s *Workflows) PutWorkflow(ctx context.Context, d workflow.Definition) (workflow.Definition, error) {
	steps, err := json.Marshal(d.Steps)
	if err != nil {
		return d, fmt.Errorf("encode workflow: %w", err)
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		current, err := scanWorkflow(tx.QueryRowContext(ctx,
			`SELECT `+workflowColumns+` FROM workflows WHERE name = ?`, d.Name))
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fmt.Errorf("read workflow: %w", err)
		default:
			old, err := json.Marshal(current.Steps)
			if err != nil {
				return fmt.Errorf("encode workflow: %w", err)
			}
			if string(old) == string(steps) {
				d = current
				return nil
			}
			d.Version = current.Version + 1
			_, err = tx.ExecContext(ctx, `UPDATE workflows SET name = name || '~' || id WHERE id = ?`, current.ID)
			if err != nil {
				return fmt.Errorf("retire workflow version: %w", err)
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workflows (`+workflowColumns+`) VALUES (?, ?, ?, ?, ?)`,
			d.ID, d.Name, d.Version, string(steps), d.CreatedAt.UnixNano())
		if err != nil {
			return fmt.Errorf("insert workflow: %w", err)
		}
		return nil
	})
	return d, err
}

func (s *Workflows) GetWorkflow(ctx context.Context, id string) (workflow.Definition, error) {
	d, err := scanWorkflow(s.db.QueryRowContext(ctx, `SELECT `+workflowColumns+` FROM workflows WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, workflow.ErrNotFound
	}
	return d, err
}

// ListWorkflows returns the current version of each workflow.
func (s *Workflows) ListWorkflows(ctx context.Context) ([]workflow.Definition, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE name NOT LIKE '%~%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	defer rows.Close()
	var out []workflow.Definition
	for rows.Next() {
		d, err := scanWorkflow(rows)
		if err != nil {
			return nil, fmt.Errorf("read workflow: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Workflows) IsCurrentWorkflow(ctx context.Context, id string) (bool, error) {
	return s.current(ctx, "workflows", id, workflow.ErrNotFound)
}

// CancelRun cancels a run and the execution of its running step in one
// transaction, so no step can slip in between. It returns that execution's ID.
func (s *Workflows) CancelRun(ctx context.Context, runID string) (string, error) {
	var executionID string
	err := s.tx(ctx, func(tx *sql.Tx) error {
		run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM workflow_runs WHERE id = ?`, runID))
		if errors.Is(err, sql.ErrNoRows) {
			return workflow.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read run: %w", err)
		}
		if run.State.Terminal() {
			return fmt.Errorf("%w: run is %s", workflow.ErrConflict, run.State)
		}
		_, err = tx.ExecContext(ctx, `UPDATE workflow_runs SET state = ?, updated_at = ? WHERE id = ?`,
			workflow.RunCancelled, time.Now().UnixNano(), runID)
		if err != nil {
			return fmt.Errorf("cancel run: %w", err)
		}
		var state execution.State
		err = tx.QueryRowContext(ctx,
			`SELECT x.id, x.state FROM workflow_steps s JOIN executions x ON x.id = s.execution_id
			 WHERE s.run_id = ? AND s.state = ?`, runID, workflow.StepRunning).Scan(&executionID, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read step execution: %w", err)
		}
		if state.Terminal() {
			return nil
		}
		_, err = transition(ctx, tx, execution.Transition{
			ExecutionID: executionID, From: state, To: execution.StateCancelled, Event: execution.EventCancelled,
		})
		return err
	})
	if err != nil {
		return "", err
	}
	return executionID, nil
}

// RemoveWorkflow retires a workflow. Its runs are kept.
func (s *Workflows) RemoveWorkflow(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE workflows SET name = name || '~' || id WHERE id = ? AND name NOT LIKE '%~%'`, id)
	if err != nil {
		return fmt.Errorf("remove workflow: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return workflow.ErrNotFound
	}
	return nil
}

const runColumns = `id, workflow_id, state, input, error, created_at, updated_at`

func scanRun(r row) (workflow.Run, error) {
	var run workflow.Run
	var created, updated int64
	err := r.Scan(&run.ID, &run.WorkflowID, &run.State, &run.Input, &run.Error, &created, &updated)
	run.CreatedAt, run.UpdatedAt = fromNanos(created), fromNanos(updated)
	return run, err
}

func (s *Workflows) CreateRun(ctx context.Context, run workflow.Run, steps []workflow.RunStep) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO workflow_runs (`+runColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			run.ID, run.WorkflowID, run.State, run.Input, run.Error, run.CreatedAt.UnixNano(), run.UpdatedAt.UnixNano())
		if err != nil {
			return fmt.Errorf("insert run: %w", err)
		}
		for _, st := range steps {
			_, err := tx.ExecContext(ctx,
				`INSERT INTO workflow_steps (run_id, position, step_id, type, agent_id, state) VALUES (?, ?, ?, ?, ?, ?)`,
				run.ID, st.Position, st.ID, st.Type, st.AgentID, st.State)
			if err != nil {
				return fmt.Errorf("insert step: %w", err)
			}
		}
		return nil
	})
}

func (s *Workflows) GetRun(ctx context.Context, id string) (workflow.Run, []workflow.RunStep, error) {
	var run workflow.Run
	var steps []workflow.RunStep
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		run, err = scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM workflow_runs WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return workflow.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read run: %w", err)
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT position, step_id, type, agent_id, state, execution_id, prompt, output
			 FROM workflow_steps WHERE run_id = ? ORDER BY position`, id)
		if err != nil {
			return fmt.Errorf("read steps: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var st workflow.RunStep
			if err := rows.Scan(&st.Position, &st.ID, &st.Type, &st.AgentID, &st.State, &st.ExecutionID, &st.Prompt, &st.Output); err != nil {
				return fmt.Errorf("read step: %w", err)
			}
			steps = append(steps, st)
		}
		return rows.Err()
	})
	return run, steps, err
}

func (s *Workflows) listRuns(ctx context.Context, query string, args ...any) ([]workflow.Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runColumns+` FROM workflow_runs `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()
	var out []workflow.Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("read run: %w", err)
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func (s *Workflows) ActiveRuns(ctx context.Context) ([]workflow.Run, error) {
	return s.listRuns(ctx, `WHERE state = ? ORDER BY created_at, id`, workflow.RunRunning)
}

func (s *Workflows) ListRuns(ctx context.Context, limit int) ([]workflow.Run, error) {
	return s.listRuns(ctx, `ORDER BY created_at DESC, id LIMIT ?`, limit)
}

// changeOne fails with ErrConflict unless exactly one row was updated.
func changeOne(res sql.Result, err error) error {
	if err != nil {
		return fmt.Errorf("update workflow: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return workflow.ErrConflict
	}
	return nil
}

func (s *Workflows) StartStep(ctx context.Context, runID string, position int, prompt string, sess execution.Session, x execution.Execution) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		err := changeOne(tx.ExecContext(ctx,
			`UPDATE workflow_steps SET state = ?, execution_id = ?, prompt = ?
			 WHERE run_id = ? AND position = ? AND state = ? AND execution_id = ''
			   AND EXISTS (SELECT 1 FROM workflow_runs WHERE id = ? AND state = ?)`,
			workflow.StepRunning, x.ID, prompt, runID, position, workflow.StepPending, runID, workflow.RunRunning))
		if err != nil {
			return err
		}
		return createExecution(ctx, tx, sess, x)
	})
}

func (s *Workflows) Apply(ctx context.Context, c workflow.Change) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		err := changeOne(tx.ExecContext(ctx,
			`UPDATE workflow_runs SET state = ?, error = ?, updated_at = ? WHERE id = ? AND state = ?`,
			c.RunTo, c.Error, time.Now().UnixNano(), c.RunID, c.RunFrom))
		if err != nil || c.Position < 0 {
			return err
		}
		return changeOne(tx.ExecContext(ctx,
			`UPDATE workflow_steps SET state = ?, output = ?, prompt = CASE WHEN ? = '' THEN prompt ELSE ? END
			 WHERE run_id = ? AND position = ? AND state = ?`,
			c.StepTo, c.Output, c.Prompt, c.Prompt, c.RunID, c.Position, c.StepFrom))
	})
}
