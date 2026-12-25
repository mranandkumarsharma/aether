package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

const workflowColumns = `id, name, version, steps, triggers, created_at, params, limits`

func scanWorkflow(r row) (workflow.Definition, error) {
	var d workflow.Definition
	var steps, triggers, params, limits string
	var created int64
	if err := r.Scan(&d.ID, &d.Name, &d.Version, &steps, &triggers, &created, &params, &limits); err != nil {
		return d, err
	}
	if err := json.Unmarshal([]byte(limits), &d.Limits); err != nil {
		return d, fmt.Errorf("decode workflow limits: %w", err)
	}
	if err := json.Unmarshal([]byte(params), &d.Params); err != nil {
		return d, fmt.Errorf("decode workflow params: %w", err)
	}
	if err := json.Unmarshal([]byte(triggers), &d.Triggers); err != nil {
		return d, fmt.Errorf("decode workflow triggers: %w", err)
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
	triggers, err := json.Marshal(append([]workflow.Trigger{}, d.Triggers...))
	if err != nil {
		return d, fmt.Errorf("encode workflow: %w", err)
	}
	params, err := json.Marshal(append([]string{}, d.Params...))
	if err != nil {
		return d, fmt.Errorf("encode workflow: %w", err)
	}
	limits, err := json.Marshal(d.Limits)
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
			oldTriggers, err := json.Marshal(append([]workflow.Trigger{}, current.Triggers...))
			if err != nil {
				return fmt.Errorf("encode workflow: %w", err)
			}
			oldParams, err := json.Marshal(append([]string{}, current.Params...))
			if err != nil {
				return fmt.Errorf("encode workflow: %w", err)
			}
			oldLimits, err := json.Marshal(current.Limits)
			if err != nil {
				return fmt.Errorf("encode workflow: %w", err)
			}
			if string(old) == string(steps) && string(oldTriggers) == string(triggers) && string(oldParams) == string(params) &&
				string(oldLimits) == string(limits) {
				d = current
				return nil
			}
			// A trigger taken out leaves nothing to one of its name put in later.
			for _, t := range current.Triggers {
				same := func(n workflow.Trigger) bool { return n.ID == t.ID && n.Type == t.Type }
				if !slices.ContainsFunc(d.Triggers, same) {
					if err := forgetTrigger(ctx, tx, workflow.TimerKey(d.Name, t.ID)); err != nil {
						return err
					}
				}
			}
			d.Version = current.Version + 1
			_, err = tx.ExecContext(ctx, `UPDATE workflows SET name = name || '~' || id WHERE id = ?`, current.ID)
			if err != nil {
				return fmt.Errorf("retire workflow version: %w", err)
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO workflows (`+workflowColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			d.ID, d.Name, d.Version, string(steps), string(triggers), d.CreatedAt.UnixNano(), string(params), string(limits))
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

// AheadInLine says whether a run of the workflow of a name, of any of its
// versions, was stored before run and has not finished: the line is the order
// runs were made in (rowid). Older versions are kept under "name~id".
func (s *Workflows) AheadInLine(ctx context.Context, workflowName string, run workflow.Run) (bool, error) {
	var ahead bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
		   WHERE (w.name = ?1 OR (instr(w.name, '~') > 0 AND substr(w.name, 1, instr(w.name, '~') - 1) = ?1))
		     AND r.state IN (?2, ?3) AND r.id != ?4 AND r.parent_run_id = ''
		     AND r.rowid < (SELECT rowid FROM workflow_runs WHERE id = ?4))`,
		workflowName, workflow.RunRunning, workflow.RunWaiting, run.ID).Scan(&ahead)
	if err != nil {
		return false, fmt.Errorf("read the line of runs: %w", err)
	}
	return ahead, nil
}

// Unfinished counts the runs of the workflow of a name, of any version, that
// have not finished and were not started by another run.
func (s *Workflows) Unfinished(ctx context.Context, workflowName string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(*) FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
		   WHERE (w.name = ?1 OR (instr(w.name, '~') > 0 AND substr(w.name, 1, instr(w.name, '~') - 1) = ?1))
		     AND r.state IN (?2, ?3) AND r.parent_run_id = ''`,
		workflowName, workflow.RunRunning, workflow.RunWaiting).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count runs: %w", err)
	}
	return n, nil
}

// Followers returns the current workflows with a switched-on after trigger
// that follows the workflow of a name. The database finds them, so a finished
// run does not read every workflow.
func (s *Workflows) Followers(ctx context.Context, workflowName string) ([]workflow.Definition, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE name NOT LIKE '%~%' AND EXISTS (
		   SELECT 1 FROM json_each(workflows.triggers) AS t
		   WHERE json_extract(t.value, '$.type') = 'after' AND json_extract(t.value, '$.workflow') = ?
		     AND json_extract(t.value, '$.enabled') = 1)
		 ORDER BY name`, workflowName)
	if err != nil {
		return nil, fmt.Errorf("find followers: %w", err)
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

// WorkflowVersions returns every stored version of the workflow of a name, the
// newest first. Older versions are kept under a name with "~" and their ID.
func (s *Workflows) WorkflowVersions(ctx context.Context, workflowName string) ([]workflow.Definition, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+workflowColumns+` FROM workflows
		 WHERE name = ?1 OR (instr(name, '~') > 0 AND substr(name, 1, instr(name, '~') - 1) = ?1)
		 ORDER BY version DESC`, workflowName)
	if err != nil {
		return nil, fmt.Errorf("list workflow versions: %w", err)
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

// CancelRun cancels a run, the runs its workflow steps started that are still
// going, and the executions of their running steps, all in one transaction, so
// no step can slip in between. It returns the IDs of those executions.
func (s *Workflows) CancelRun(ctx context.Context, runID string) ([]string, error) {
	var executionIDs []string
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
		executionIDs, err = stopRunTree(ctx, tx, runID, workflow.RunCancelled, "")
		return err
	})
	if err != nil {
		return nil, err
	}
	return executionIDs, nil
}

// FailRun fails a run that has not finished, with a reason, and cancels what it
// started, in one transaction. It is how a run that has gone over a limit stops.
func (s *Workflows) FailRun(ctx context.Context, runID, reason string, followers ...workflow.Run) ([]string, error) {
	var stopped []string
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
		if stopped, err = stopRunTree(ctx, tx, runID, workflow.RunFailed, reason); err != nil {
			return err
		}
		for _, next := range followers {
			if err := insertRun(ctx, tx, next); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stopped, nil
}

// RunTokens adds up the tokens the model reported for the executions of a run's
// own steps. Runs its workflow steps started are not counted.
func (s *Workflows) RunTokens(ctx context.Context, runID string) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(COALESCE(json_extract(e.payload, '$.usage.input_tokens'), 0)
		                  + COALESCE(json_extract(e.payload, '$.usage.output_tokens'), 0)), 0)
		FROM execution_events e
		WHERE e.type = ? AND e.execution_id IN
		  (SELECT execution_id FROM workflow_steps WHERE run_id = ? AND execution_id != '')`,
		execution.EventModelResponded, runID).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("count run tokens: %w", err)
	}
	return total, nil
}

// stopRunTree moves a run that has not finished to a final state, cancels its
// running step's execution, then cancels the runs it started that are going.
func stopRunTree(ctx context.Context, tx *sql.Tx, runID string, to workflow.RunState, reason string) ([]string, error) {
	now := time.Now().UnixNano()
	_, err := tx.ExecContext(ctx, `UPDATE workflow_runs SET state = ?, error = ?, updated_at = ?, version = version + 1, due_at = 0 WHERE id = ?`,
		to, reason, now, runID)
	if err != nil {
		return nil, fmt.Errorf("cancel run: %w", err)
	}
	if err := pokeAfterEnd(ctx, tx, runID); err != nil {
		return nil, err
	}
	// Every execution the run has going: one, or one a lane.
	type going struct {
		id    string
		state execution.State
	}
	var all []going
	rows, err := tx.QueryContext(ctx,
		`SELECT x.id, x.state FROM workflow_steps s JOIN executions x ON x.id = s.execution_id
		 WHERE s.run_id = ? AND s.state = ?`, runID, workflow.StepRunning)
	if err != nil {
		return nil, fmt.Errorf("read step executions: %w", err)
	}
	for rows.Next() {
		var g going
		if err := rows.Scan(&g.id, &g.state); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read step execution: %w", err)
		}
		all = append(all, g)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var ids []string
	for _, g := range all {
		if g.state.Terminal() {
			continue
		}
		if _, err = transition(ctx, tx, execution.Transition{
			ExecutionID: g.id, From: g.state, To: execution.StateCancelled, Event: execution.EventCancelled,
		}); err != nil {
			return nil, err
		}
		ids = append(ids, g.id)
	}
	rows, err = tx.QueryContext(ctx, `SELECT id FROM workflow_runs WHERE parent_run_id = ? AND state NOT IN (?, ?, ?)`,
		runID, workflow.RunCompleted, workflow.RunFailed, workflow.RunCancelled)
	if err != nil {
		return nil, fmt.Errorf("read child runs: %w", err)
	}
	var children []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read child run: %w", err)
		}
		children = append(children, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, id := range children {
		more, err := stopRunTree(ctx, tx, id, workflow.RunCancelled, "")
		if err != nil {
			return nil, err
		}
		ids = append(ids, more...)
	}
	return ids, nil
}

// RemoveWorkflow retires a workflow. Its runs are kept; the state of its
// triggers is not, so that another workflow of its name starts with neither
// its webhooks' secrets nor its timers' missed times.
func (s *Workflows) RemoveWorkflow(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		d, err := scanWorkflow(tx.QueryRowContext(ctx, `SELECT `+workflowColumns+` FROM workflows WHERE id = ? AND name NOT LIKE '%~%'`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return workflow.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read workflow: %w", err)
		}
		for _, t := range d.Triggers {
			if err := forgetTrigger(ctx, tx, workflow.TimerKey(d.Name, t.ID)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workflows SET name = name || '~' || id WHERE id = ?`, id); err != nil {
			return fmt.Errorf("remove workflow: %w", err)
		}
		return nil
	})
}

// forgetTrigger drops a trigger's next time, webhook secret and what it has
// seen. Its log is history, and is kept.
func forgetTrigger(ctx context.Context, tx *sql.Tx, key string) error {
	for _, table := range []string{"workflow_timers", "workflow_hook_secrets", "workflow_folder_seen"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE key = ?`, key); err != nil {
			return fmt.Errorf("forget trigger: %w", err)
		}
	}
	return nil
}

const (
	runColumns    = `id, workflow_id, state, input, error, created_at, updated_at, trigger_id, parent_run_id, depth`
	runDetailCols = runColumns + `, version, engine, poked`
	stepColumns   = `position, step_id, type, agent_id, state, execution_id, prompt, output, error, block, wake_at, child_run_id`
	// stepTimes are kept by the database as steps are written, not given.
	stepTimes = `, started_at, finished_at`
)

func scanRun(r row) (workflow.Run, error) {
	var run workflow.Run
	var created, updated int64
	err := r.Scan(&run.ID, &run.WorkflowID, &run.State, &run.Input, &run.Error, &created, &updated, &run.TriggerID, &run.ParentRunID, &run.Depth)
	run.CreatedAt, run.UpdatedAt = fromNanos(created), fromNanos(updated)
	return run, err
}

// scanListed reads a run as listRuns selects it, with how often it was poked.
func scanListed(r row) (workflow.Run, error) {
	var run workflow.Run
	var created, updated int64
	err := r.Scan(&run.ID, &run.WorkflowID, &run.State, &run.Input, &run.Error, &created, &updated, &run.TriggerID, &run.ParentRunID, &run.Depth, &run.Poked)
	run.CreatedAt, run.UpdatedAt = fromNanos(created), fromNanos(updated)
	return run, err
}

// scanRunDetail also reads the run's version and state.
func scanRunDetail(r row) (workflow.Run, error) {
	var run workflow.Run
	var created, updated int64
	var engine string
	err := r.Scan(&run.ID, &run.WorkflowID, &run.State, &run.Input, &run.Error, &created, &updated, &run.TriggerID, &run.ParentRunID, &run.Depth, &run.Version, &engine, &run.Poked)
	if err != nil {
		return run, err
	}
	run.CreatedAt, run.UpdatedAt = fromNanos(created), fromNanos(updated)
	if engine != "" {
		if err := json.Unmarshal([]byte(engine), &run.Engine); err != nil {
			return run, fmt.Errorf("decode run state: %w", err)
		}
	}
	return run, nil
}

func scanStep(r row) (workflow.RunStep, error) {
	var st workflow.RunStep
	var wake sql.NullInt64
	var started, finished int64
	err := r.Scan(&st.Position, &st.ID, &st.Type, &st.AgentID, &st.State, &st.ExecutionID,
		&st.Prompt, &st.Output, &st.Error, &st.Block, &wake, &st.ChildRunID, &started, &finished)
	if wake.Valid {
		st.WakeAt = fromNanos(wake.Int64)
	}
	if started > 0 {
		st.StartedAt = fromNanos(started)
	}
	if finished > 0 {
		st.FinishedAt = fromNanos(finished)
	}
	return st, err
}

func (s *Workflows) CreateRun(ctx context.Context, run workflow.Run) error {
	return insertRun(ctx, s.db, run)
}

// insertRun stores a new run, in a transaction or not.
func insertRun(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, run workflow.Run) error {
	engine, err := json.Marshal(run.Engine)
	if err != nil {
		return fmt.Errorf("encode run state: %w", err)
	}
	// A new run is due at once.
	_, err = db.ExecContext(ctx,
		`INSERT INTO workflow_runs (`+runColumns+`, engine, due_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.WorkflowID, run.State, run.Input, run.Error, run.CreatedAt.UnixNano(), run.UpdatedAt.UnixNano(),
		run.TriggerID, run.ParentRunID, run.Depth, string(engine), dueNow)
	if err != nil {
		return fmt.Errorf("insert run: %w", err)
	}
	return nil
}

func (s *Workflows) GetRun(ctx context.Context, id string) (workflow.Run, []workflow.RunStep, error) {
	var run workflow.Run
	var steps []workflow.RunStep
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		run, err = scanRunDetail(tx.QueryRowContext(ctx, `SELECT `+runDetailCols+` FROM workflow_runs WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return workflow.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read run: %w", err)
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT `+stepColumns+stepTimes+` FROM workflow_steps WHERE run_id = ? ORDER BY position`, id)
		if err != nil {
			return fmt.Errorf("read steps: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			st, err := scanStep(rows)
			if err != nil {
				return fmt.Errorf("read step: %w", err)
			}
			steps = append(steps, st)
		}
		return rows.Err()
	})
	return run, steps, err
}

func (s *Workflows) listRuns(ctx context.Context, query string, args ...any) ([]workflow.Run, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runColumns+`, poked FROM workflow_runs `+query, args...)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	defer rows.Close()
	var out []workflow.Run
	for rows.Next() {
		run, err := scanListed(rows)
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

// WaitingRuns returns the runs that are waiting for a person.
func (s *Workflows) WaitingRuns(ctx context.Context) ([]workflow.Run, error) {
	return s.listRuns(ctx, `WHERE state = ? ORDER BY created_at, id`, workflow.RunWaiting)
}

// HeldRuns gives the runs that are going but held until a person acts, with the
// state that holds each: a step's run that waits for an approval or a check, or
// a run started by a step that is itself held.
func (s *Workflows) HeldRuns(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE held(run_id, state) AS (
			SELECT st.run_id, x.state FROM executions x JOIN workflow_steps st ON st.execution_id = x.id
			WHERE x.state IN (?, ?)
			UNION
			SELECT id, state FROM workflow_runs WHERE state = ?
			UNION
			SELECT r.parent_run_id, h.state FROM held h JOIN workflow_runs r ON r.id = h.run_id
			WHERE r.parent_run_id <> ''
		)
		SELECT h.run_id, min(h.state) FROM held h JOIN workflow_runs r ON r.id = h.run_id
		WHERE r.state = ? GROUP BY h.run_id`,
		execution.StateRecoveryRequired, execution.StateWaitingForApproval, workflow.RunWaiting, workflow.RunRunning)
	if err != nil {
		return nil, fmt.Errorf("list held runs: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			return nil, fmt.Errorf("read held run: %w", err)
		}
		out[id] = state
	}
	return out, rows.Err()
}

func (s *Workflows) ListRuns(ctx context.Context, limit int) ([]workflow.Run, error) {
	return s.listRuns(ctx, `ORDER BY created_at DESC, id LIMIT ?`, limit)
}

// SearchRuns returns workflow runs, newest first, whose input, workflow name,
// or any step's prompt or output has the words.
func (s *Workflows) SearchRuns(ctx context.Context, q string, limit int) ([]workflow.Run, error) {
	p := like(q)
	return s.listRuns(ctx, `WHERE input LIKE ?1 ESCAPE '\'
		OR workflow_id IN (SELECT id FROM workflows WHERE name LIKE ?1 ESCAPE '\')
		OR id IN (SELECT run_id FROM workflow_steps WHERE output LIKE ?1 ESCAPE '\' OR prompt LIKE ?1 ESCAPE '\')
		ORDER BY created_at DESC, id LIMIT ?2`, p, limit)
}

// ListRunsOf returns the runs of every version of the workflow of a name,
// newest first.
func (s *Workflows) ListRunsOf(ctx context.Context, workflowName string, limit int) ([]workflow.Run, error) {
	return s.listRuns(ctx, `WHERE workflow_id IN (SELECT id FROM workflows
		WHERE name = ? OR (instr(name, '~') > 0 AND substr(name, 1, instr(name, '~') - 1) = ?))
		ORDER BY created_at DESC, id LIMIT ?`, workflowName, workflowName, limit)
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

// Advance applies one move of a run, if the run is still as it was worked out.
// The state, the step records, and any execution are written together, so a
// step cannot start twice and a crash cannot leave half a move.
func (s *Workflows) Advance(ctx context.Context, a workflow.Advance) error {
	engine, err := json.Marshal(a.Engine)
	if err != nil {
		return fmt.Errorf("encode run state: %w", err)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().UnixNano()
		// A move made for a person (an answer, a decision, run again) makes
		// the run due; the runner sets its own run's next time after a visit.
		due := "due_at, poked = poked"
		if a.Poke {
			due = "1, poked = poked + 1"
		}
		err := changeOne(tx.ExecContext(ctx,
			`UPDATE workflow_runs SET state = ?, error = ?, engine = ?, version = version + 1, updated_at = ?, due_at = `+due+`
			 WHERE id = ? AND state = ? AND version = ?`,
			a.To, a.Error, string(engine), now, a.RunID, a.From, a.Version))
		if err != nil {
			return err
		}
		if a.To.Terminal() {
			if err := pokeAfterEnd(ctx, tx, a.RunID); err != nil {
				return err
			}
		}
		for _, st := range a.Write {
			var wake any
			if !st.WakeAt.IsZero() {
				wake = st.WakeAt.UnixNano()
			}
			// A step starts when its record is made, and finishes the first time
			// it is written done or failed.
			var finished int64
			if st.State == workflow.StepDone || st.State == workflow.StepFailed {
				finished = now
			}
			_, err := tx.ExecContext(ctx,
				`INSERT INTO workflow_steps (run_id, `+stepColumns+stepTimes+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				 ON CONFLICT (run_id, position) DO UPDATE SET step_id = excluded.step_id, type = excluded.type,
				   agent_id = excluded.agent_id, state = excluded.state, execution_id = excluded.execution_id,
				   prompt = excluded.prompt, output = excluded.output, error = excluded.error,
				   block = excluded.block, wake_at = excluded.wake_at, child_run_id = excluded.child_run_id,
				   finished_at = CASE WHEN workflow_steps.finished_at = 0 THEN excluded.finished_at ELSE workflow_steps.finished_at END`,
				a.RunID, st.Position, st.ID, st.Type, st.AgentID, st.State, st.ExecutionID,
				st.Prompt, st.Output, st.Error, st.Block, wake, st.ChildRunID, now, finished)
			if err != nil {
				return fmt.Errorf("write step: %w", err)
			}
		}
		if a.Child != nil {
			if err := insertRun(ctx, tx, *a.Child); err != nil {
				return err
			}
		}
		for _, child := range a.Children {
			if err := insertRun(ctx, tx, child); err != nil {
				return err
			}
		}
		for _, start := range a.Starts {
			if err := createExecution(ctx, tx, start.Session, start.Execution); err != nil {
				return err
			}
		}
		return nil
	})
}

// Timer returns when a timer fires next and the run it last started.
func (s *Workflows) Timer(ctx context.Context, key string) (workflow.Timer, bool, error) {
	t := workflow.Timer{Key: key}
	var next int64
	err := s.db.QueryRowContext(ctx, `SELECT next_at, last_run_id, spec FROM workflow_timers WHERE key = ?`, key).Scan(&next, &t.LastRun, &t.Spec)
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	if err != nil {
		return t, false, fmt.Errorf("read timer: %w", err)
	}
	t.Next = fromNanos(next)
	return t, true, nil
}

// StartTimer begins a timer, unless it has begun.
func (s *Workflows) StartTimer(ctx context.Context, key, spec string, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO workflow_timers (key, next_at, spec) VALUES (?, ?, ?)`, key, next.UnixNano(), spec)
	if err != nil {
		return fmt.Errorf("start timer: %w", err)
	}
	return nil
}

// RescheduleTimer records the schedule of a timer and when it fires next.
func (s *Workflows) RescheduleTimer(ctx context.Context, key, spec string, next time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workflow_timers SET spec = ?, next_at = ? WHERE key = ?`, spec, next.UnixNano(), key)
	if err != nil {
		return fmt.Errorf("reschedule timer: %w", err)
	}
	return nil
}

// ClaimTimer moves a timer on to its next time, if it is still due as it was
// when read. Only one of several callers wins, and that one starts the run.
func (s *Workflows) ClaimTimer(ctx context.Context, key string, due, next time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE workflow_timers SET next_at = ? WHERE key = ? AND next_at = ?`,
		next.UnixNano(), key, due.UnixNano())
	if err != nil {
		return false, fmt.Errorf("claim timer: %w", err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// LogTimer adds an event to a timer's history, and drops the oldest beyond the
// latest fifty.
func (s *Workflows) LogTimer(ctx context.Context, key string, e workflow.TimerEvent) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_timer_log (key, at, outcome, run_id, detail) VALUES (?, ?, ?, ?, ?)`,
			key, e.At.UnixNano(), e.Outcome, e.RunID, e.Detail); err != nil {
			return fmt.Errorf("log timer: %w", err)
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_timer_log WHERE key = ? AND id NOT IN
			(SELECT id FROM workflow_timer_log WHERE key = ? ORDER BY id DESC LIMIT 50)`, key, key)
		if err != nil {
			return fmt.Errorf("trim timer log: %w", err)
		}
		return nil
	})
}

// TimerLog returns the latest events of a timer, the newest first.
func (s *Workflows) TimerLog(ctx context.Context, key string, limit int) ([]workflow.TimerEvent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT at, outcome, run_id, detail FROM workflow_timer_log WHERE key = ? ORDER BY id DESC LIMIT ?`, key, limit)
	if err != nil {
		return nil, fmt.Errorf("read timer log: %w", err)
	}
	defer rows.Close()
	var out []workflow.TimerEvent
	for rows.Next() {
		var e workflow.TimerEvent
		var at int64
		if err := rows.Scan(&at, &e.Outcome, &e.RunID, &e.Detail); err != nil {
			return nil, fmt.Errorf("read timer event: %w", err)
		}
		e.At = fromNanos(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// NoteTimerRun records the run a timer started.
func (s *Workflows) NoteTimerRun(ctx context.Context, key, runID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE workflow_timers SET last_run_id = ? WHERE key = ?`, runID, key)
	if err != nil {
		return fmt.Errorf("record timer run: %w", err)
	}
	return nil
}

// HookSecret returns the hash of a webhook's secret, and when it was made.
func (s *Workflows) HookSecret(ctx context.Context, key string) (string, time.Time, bool, error) {
	var hash string
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT hash, created_at FROM workflow_hook_secrets WHERE key = ?`, key).Scan(&hash, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, fmt.Errorf("read webhook secret: %w", err)
	}
	return hash, fromNanos(at), true, nil
}

// SetHookSecret keeps the hash of a webhook's new secret, in place of any old one.
func (s *Workflows) SetHookSecret(ctx context.Context, key, hash string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO workflow_hook_secrets (key, hash, created_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET hash = excluded.hash, created_at = excluded.created_at`, key, hash, at.UnixNano())
	if err != nil {
		return fmt.Errorf("keep webhook secret: %w", err)
	}
	return nil
}

// FolderSeen returns the names of the files a folder trigger has seen.
func (s *Workflows) FolderSeen(ctx context.Context, key string) ([]string, error) {
	var text string
	err := s.db.QueryRowContext(ctx, `SELECT names FROM workflow_folder_seen WHERE key = ?`, key).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read seen files: %w", err)
	}
	var names []string
	if err := json.Unmarshal([]byte(text), &names); err != nil {
		return nil, fmt.Errorf("read seen files: %w", err)
	}
	return names, nil
}

// SetFolderSeen records the names of the files a folder trigger has seen.
func (s *Workflows) SetFolderSeen(ctx context.Context, key string, names []string) error {
	if names == nil {
		names = []string{}
	}
	text, err := json.Marshal(names)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO workflow_folder_seen (key, names) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET names = excluded.names`, key, string(text))
	if err != nil {
		return fmt.Errorf("record seen files: %w", err)
	}
	return nil
}

// RunsSince returns every workflow run created at or after a time, oldest
// first, with only what counting them needs.
func (s *Workflows) RunsSince(ctx context.Context, since time.Time) ([]workflow.RunSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT workflow_id, state, created_at, updated_at FROM workflow_runs
		WHERE created_at >= ? ORDER BY created_at DESC LIMIT ?) ORDER BY created_at`, since.UnixNano(), maxSummaries)
	if err != nil {
		return nil, fmt.Errorf("count workflow runs: %w", err)
	}
	defer rows.Close()
	var out []workflow.RunSummary
	for rows.Next() {
		var r workflow.RunSummary
		var created, updated int64
		if err := rows.Scan(&r.WorkflowID, &r.State, &created, &updated); err != nil {
			return nil, fmt.Errorf("count workflow runs: %w", err)
		}
		r.CreatedAt, r.UpdatedAt = fromNanos(created), fromNanos(updated)
		out = append(out, r)
	}
	return out, rows.Err()
}

// WorkflowNames returns the name of each workflow version asked for, in one
// query. A version not found is left out.
func (s *Workflows) WorkflowNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM workflows WHERE id IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("name workflows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("name workflows: %w", err)
		}
		out[id], _, _ = strings.Cut(name, "~")
	}
	return out, rows.Err()
}

// dueNow is the due_at of a run to look at as soon as possible, on any clock.
const dueNow = 1

// pokeAfterEnd makes due what waits on a run that has ended: the run whose
// workflow step started it, and the runs of the same workflow, of any version,
// waiting their turn behind it.
func pokeAfterEnd(ctx context.Context, tx *sql.Tx, runID string) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE workflow_runs SET due_at = ?1, poked = poked + 1
		 WHERE state IN (?2, ?3) AND (
		   id = (SELECT parent_run_id FROM workflow_runs WHERE id = ?4)
		   OR (parent_run_id = '' AND NOT EXISTS (SELECT 1 FROM workflow_steps WHERE run_id = workflow_runs.id)
		       AND workflow_id IN (SELECT id FROM workflows WHERE `+baseName+` = (
		         SELECT `+baseName+` FROM workflows WHERE id = (SELECT workflow_id FROM workflow_runs WHERE id = ?4)))))`,
		dueNow, workflow.RunRunning, workflow.RunWaiting, runID)
	if err != nil {
		return fmt.Errorf("wake what waits on the run: %w", err)
	}
	return nil
}

// pokeWaitingOn makes due the runs whose running step waits on an execution,
// when it ends. It is part of the execution's own transition.
func pokeWaitingOn(ctx context.Context, tx *sql.Tx, executionID string) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE workflow_runs SET due_at = ?, poked = poked + 1 WHERE state IN (?, ?)
		 AND id IN (SELECT run_id FROM workflow_steps WHERE execution_id = ? AND state = ?)`,
		dueNow, workflow.RunRunning, workflow.RunWaiting, executionID, workflow.StepRunning)
	if err != nil {
		return fmt.Errorf("wake the run waiting on the execution: %w", err)
	}
	return nil
}

// DueRuns returns the runs the runner should look at now, soonest first.
func (s *Workflows) DueRuns(ctx context.Context, now time.Time, limit int) ([]workflow.Run, error) {
	return s.listRuns(ctx, `WHERE due_at > 0 AND due_at <= ? AND state IN (?, ?) ORDER BY due_at LIMIT ?`,
		now.UnixNano(), workflow.RunRunning, workflow.RunWaiting, limit)
}

// NextDue returns when the next run falls due, if one is waiting for a time.
func (s *Workflows) NextDue(ctx context.Context) (time.Time, bool, error) {
	var next sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MIN(due_at) FROM workflow_runs WHERE due_at > 0 AND state IN (?, ?)`,
		workflow.RunRunning, workflow.RunWaiting).Scan(&next)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read next due run: %w", err)
	}
	if !next.Valid {
		return time.Time{}, false, nil
	}
	return fromNanos(next.Int64), true, nil
}

// SetDue sets when the runner should next look at a run, after a visit: the
// earliest time one of its steps wakes (a sleep, a wait, a timeout, a retry),
// or hint if sooner, or never (0) when it waits only on something that will
// make it due. It changes nothing if the run was made due since it was read
// (its poked count was seen), so that wake-up is kept.
func (s *Workflows) SetDue(ctx context.Context, runID string, seen int64, hint time.Time) error {
	var h int64
	if !hint.IsZero() {
		h = hint.UnixNano()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE workflow_runs SET due_at = COALESCE((SELECT MIN(w) FROM (
		     SELECT wake_at AS w FROM workflow_steps WHERE run_id = ?1 AND state IN (?2, ?3) AND wake_at > 0
		     UNION ALL SELECT ?4 WHERE ?4 > 0)), 0)
		 WHERE id = ?1 AND poked = ?5 AND state IN (?6, ?7)`,
		runID, workflow.StepSleeping, workflow.StepWaiting, h, seen, workflow.RunRunning, workflow.RunWaiting)
	if err != nil {
		return fmt.Errorf("set when the run is due: %w", err)
	}
	return nil
}
