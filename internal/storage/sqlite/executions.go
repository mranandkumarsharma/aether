package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"aether/internal/execution"
)

// These two are read often; a test checks that each uses its index.
const (
	recentExecutions  = `SELECT ` + executionColumns + ` FROM executions ORDER BY created_at DESC, id LIMIT ?`
	executionApproval = `SELECT ` + approvalColumns + ` FROM approvals WHERE execution_id = ? ORDER BY created_at, id`
)

// ListRecentExecutions returns executions, newest first.
func (s *Executions) ListRecentExecutions(ctx context.Context, limit int) ([]execution.Execution, error) {
	return s.executions(ctx, recentExecutions, limit)
}

// baseName is the name of an agent or a workflow as its owner knows it: a
// replaced or removed version is kept as name~something.
const baseName = `CASE WHEN instr(name, '~') > 0 THEN substr(name, 1, instr(name, '~') - 1) ELSE name END`

// ExecutionsOfAgent returns the executions of every version of an agent,
// newest first, given the ID of any of them.
func (s *Executions) ExecutionsOfAgent(ctx context.Context, agentID string, limit int) ([]execution.Execution, error) {
	return s.executions(ctx, `SELECT `+executionColumns+` FROM executions
		WHERE agent_id IN (SELECT id FROM agents WHERE `+baseName+` = (SELECT `+baseName+` FROM agents WHERE id = ?))
		ORDER BY created_at DESC, id LIMIT ?`, agentID, limit)
}

// executions reads the executions a query finds.
func (s *Executions) executions(ctx context.Context, query string, args ...any) ([]execution.Execution, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list executions: %w", err)
	}
	defer rows.Close()
	var out []execution.Execution
	for rows.Next() {
		x, err := scanExecution(rows)
		if err != nil {
			return nil, fmt.Errorf("read execution: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// maxSummaries bounds how many runs a count of activity reads.
const maxSummaries = 20000

// ExecutionsSince returns the runs created at or after a time, oldest first,
// with only what counting them needs. Of too many, the latest are returned.
func (s *Executions) ExecutionsSince(ctx context.Context, since time.Time) ([]execution.RunSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (SELECT agent_id, state, created_at, updated_at FROM executions
		WHERE created_at >= ? ORDER BY created_at DESC LIMIT ?) ORDER BY created_at`, since.UnixNano(), maxSummaries)
	if err != nil {
		return nil, fmt.Errorf("count executions: %w", err)
	}
	defer rows.Close()
	var out []execution.RunSummary
	for rows.Next() {
		var r execution.RunSummary
		var created, updated int64
		if err := rows.Scan(&r.AgentID, &r.State, &created, &updated); err != nil {
			return nil, fmt.Errorf("count executions: %w", err)
		}
		r.CreatedAt, r.UpdatedAt = fromNanos(created), fromNanos(updated)
		out = append(out, r)
	}
	return out, rows.Err()
}

// TokensSince returns the tokens of each model answer given at or after a time.
func (s *Executions) TokensSince(ctx context.Context, since time.Time) ([]execution.TokenUse, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT created_at,
		COALESCE(json_extract(payload, '$.usage.input_tokens'), 0), COALESCE(json_extract(payload, '$.usage.output_tokens'), 0)
		FROM execution_events WHERE type = ? AND created_at >= ? ORDER BY created_at DESC LIMIT ?`,
		string(execution.EventModelResponded), since.UnixNano(), maxSummaries*4)
	if err != nil {
		return nil, fmt.Errorf("count tokens: %w", err)
	}
	defer rows.Close()
	var out []execution.TokenUse
	for rows.Next() {
		var u execution.TokenUse
		var at int64
		if err := rows.Scan(&at, &u.Input, &u.Output); err != nil {
			return nil, fmt.Errorf("count tokens: %w", err)
		}
		u.At = fromNanos(at)
		out = append(out, u)
	}
	return out, rows.Err()
}

const executionColumns = `id, agent_id, agent_version, session_id, state, input, output, error, created_at, updated_at, started_at, paused_nanos, script_tool, script_arguments, held`

func scanExecution(r row) (execution.Execution, error) {
	var x execution.Execution
	var created, updated int64
	var started sql.NullInt64
	err := r.Scan(&x.ID, &x.AgentID, &x.AgentVersion, &x.SessionID, &x.State,
		&x.Input, &x.Output, &x.Error, &created, &updated, &started, &x.Paused,
		&x.Script.Tool, &x.Script.Arguments, &x.Held)
	x.CreatedAt, x.UpdatedAt = fromNanos(created), fromNanos(updated)
	if started.Valid {
		x.StartedAt = fromNanos(started.Int64)
	}
	return x, err
}

func (s *Executions) CreateExecution(ctx context.Context, sess execution.Session, x execution.Execution) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return createExecution(ctx, tx, sess, x) })
}

func createExecution(ctx context.Context, tx *sql.Tx, sess execution.Session, x execution.Execution) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, created_at, chat, title, model, notes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.AgentID, sess.CreatedAt.UnixNano(), sess.Chat, sess.Title, sess.Model, sess.Notes, sess.CreatedAt.UnixNano())
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	return insertExecution(ctx, tx, x)
}

func insertExecution(ctx context.Context, tx *sql.Tx, x execution.Execution) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO executions (id, agent_id, agent_version, session_id, state, input, created_at, updated_at,
			                     script_tool, script_arguments, held)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.AgentID, x.AgentVersion, x.SessionID, x.State, x.Input,
		x.CreatedAt.UnixNano(), x.UpdatedAt.UnixNano(), x.Script.Tool, x.Script.Arguments, x.Held)
	if err != nil {
		return fmt.Errorf("insert execution: %w", err)
	}
	for _, t := range []execution.EventType{execution.EventCreated, execution.EventQueued} {
		if err := appendEvent(ctx, tx, x.ID, t, nil, x.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Executions) GetExecution(ctx context.Context, id string) (execution.Execution, error) {
	x, err := scanExecution(s.db.QueryRowContext(ctx,
		`SELECT `+executionColumns+` FROM executions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return execution.Execution{}, execution.ErrNotFound
	}
	if err != nil {
		return execution.Execution{}, fmt.Errorf("read execution: %w", err)
	}
	return x, nil
}

func (s *Executions) ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error) {
	if len(states) == 0 {
		return nil, nil
	}
	args := make([]any, len(states))
	for i, state := range states {
		args[i] = state
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(states)), ",")
	return s.executions(ctx,
		`SELECT `+executionColumns+` FROM executions WHERE state IN (`+placeholders+`) ORDER BY created_at, id`, args...)
}

func (s *Executions) Transition(ctx context.Context, t execution.Transition) (execution.Execution, error) {
	var out execution.Execution
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = transition(ctx, tx, t)
		return err
	})
	if err != nil {
		return execution.Execution{}, err
	}
	return out, nil
}

// transition changes state and records everything that goes with it, within
// the caller's transaction.
func transition(ctx context.Context, tx *sql.Tx, t execution.Transition) (execution.Execution, error) {
	var out execution.Execution
	if !execution.CanTransition(t.From, t.To) {
		return out, fmt.Errorf("%w: %s to %s", execution.ErrInvalidTransition, t.From, t.To)
	}
	now := time.Now().UTC()
	var startedAt any
	if t.To == execution.StateRunning {
		startedAt = now.UnixNano()
	}
	waiting := t.To == execution.StateWaitingForApproval || t.To == execution.StateRecoveryRequired
	res, err := tx.ExecContext(ctx,
		`UPDATE executions
		 SET state = ?, output = ?, error = ?, updated_at = ?, started_at = COALESCE(started_at, ?),
		     paused_nanos = paused_nanos + CASE WHEN ? THEN 0 ELSE COALESCE(? - paused_at, 0) END,
		     paused_at = CASE WHEN ? THEN COALESCE(paused_at, ?) END
		 WHERE id = ? AND state = ?`,
		t.To, t.Output, t.Error, now.UnixNano(), startedAt,
		waiting, now.UnixNano(), waiting, now.UnixNano(), t.ExecutionID, t.From)
	if err != nil {
		return out, fmt.Errorf("update execution: %w", err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return out, fmt.Errorf("update execution: %w", err)
	}
	out, err = scanExecution(tx.QueryRowContext(ctx,
		`SELECT `+executionColumns+` FROM executions WHERE id = ?`, t.ExecutionID))
	if errors.Is(err, sql.ErrNoRows) {
		return out, execution.ErrNotFound
	}
	if err != nil {
		return out, fmt.Errorf("read execution: %w", err)
	}
	if changed == 0 {
		return out, fmt.Errorf("%w: expected %s, found %s", execution.ErrConflict, t.From, out.State)
	}
	if t.To.Terminal() {
		if err := closeInvocations(ctx, tx, t.ExecutionID, now); err != nil {
			return out, err
		}
		// A workflow step waiting on this execution can go on.
		if err := pokeWaitingOn(ctx, tx, t.ExecutionID); err != nil {
			return out, err
		}
	}
	if err := insertInvocations(ctx, tx, t.Invocations); err != nil {
		return out, err
	}
	if t.Approval != nil {
		if err := insertApproval(ctx, tx, *t.Approval); err != nil {
			return out, err
		}
	}
	if err := appendEvent(ctx, tx, t.ExecutionID, t.Event, t.Payload, now); err != nil {
		return out, err
	}
	return out, appendRequested(ctx, tx, t.Invocations, now)
}
