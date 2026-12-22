package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"aether/internal/execution"
)

const invocationColumns = `id, execution_id, call_id, iteration, ordinal, name, version, arguments, read_only, state, output, error, created_at, updated_at`

func scanInvocation(r row) (execution.ToolInvocation, error) {
	var i execution.ToolInvocation
	var created, updated int64
	err := r.Scan(&i.ID, &i.ExecutionID, &i.CallID, &i.Iteration, &i.Ordinal, &i.Name, &i.Version,
		&i.Arguments, &i.ReadOnly, &i.State, &i.Output, &i.Error, &created, &updated)
	i.CreatedAt, i.UpdatedAt = fromNanos(created), fromNanos(updated)
	return i, err
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func listInvocations(ctx context.Context, q querier, executionID string) ([]execution.ToolInvocation, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+invocationColumns+` FROM tool_invocations WHERE execution_id = ? ORDER BY iteration, ordinal`,
		executionID)
	if err != nil {
		return nil, fmt.Errorf("list tool invocations: %w", err)
	}
	defer rows.Close()
	var out []execution.ToolInvocation
	for rows.Next() {
		i, err := scanInvocation(rows)
		if err != nil {
			return nil, fmt.Errorf("read tool invocation: %w", err)
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s *Executions) ListInvocations(ctx context.Context, executionID string) ([]execution.ToolInvocation, error) {
	return listInvocations(ctx, s.db, executionID)
}

// CalledTools gives an execution's tool calls with their name, arguments
// and state only: not their output, which may be large.
func (s *Executions) CalledTools(ctx context.Context, executionID string) ([]execution.ToolInvocation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, arguments, state FROM tool_invocations WHERE execution_id = ? ORDER BY iteration, ordinal`, executionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []execution.ToolInvocation
	for rows.Next() {
		i := execution.ToolInvocation{ExecutionID: executionID}
		if err := rows.Scan(&i.ID, &i.Name, &i.Arguments, &i.State); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func insertInvocations(ctx context.Context, tx *sql.Tx, invocations []execution.ToolInvocation) error {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", 14), ",")
	for _, i := range invocations {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO tool_invocations (`+invocationColumns+`) VALUES (`+placeholders+`)`,
			i.ID, i.ExecutionID, i.CallID, i.Iteration, i.Ordinal, i.Name, i.Version, i.Arguments,
			i.ReadOnly, i.State, i.Output, i.Error, i.CreatedAt.UnixNano(), i.UpdatedAt.UnixNano())
		if err != nil {
			return fmt.Errorf("insert tool invocation: %w", err)
		}
	}
	return nil
}

func appendRequested(ctx context.Context, tx *sql.Tx, invocations []execution.ToolInvocation, at time.Time) error {
	for _, i := range invocations {
		if err := appendInvocationEvent(ctx, tx, i.ExecutionID, execution.EventToolRequested, i.ID, i.Name, "", at); err != nil {
			return err
		}
	}
	return nil
}

// appendInvocationEvent records a tool event. Tool output stays out of the
// journal; it is stored once, on the invocation.
func appendInvocationEvent(ctx context.Context, tx *sql.Tx, executionID string, t execution.EventType, id, name, message string, at time.Time) error {
	fields := map[string]string{"invocation_id": id, "name": name}
	if message != "" {
		fields["error"] = message
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("encode tool event: %w", err)
	}
	return appendEvent(ctx, tx, executionID, t, data, at)
}

var invocationEvents = map[execution.InvocationState]execution.EventType{
	execution.InvocationAuthorized: "tool.authorized",
	execution.InvocationRunning:    "tool.started",
	execution.InvocationSucceeded:  "tool.succeeded",
	execution.InvocationFailed:     "tool.failed",
	execution.InvocationUnknown:    "tool.unknown",
	execution.InvocationDenied:     "tool.denied",
}

func (s *Executions) UpdateInvocation(ctx context.Context, u execution.InvocationUpdate) error {
	if !execution.CanTransitionInvocation(u.From, u.To) {
		return fmt.Errorf("%w: tool invocation %s to %s", execution.ErrInvalidTransition, u.From, u.To)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().UTC()
		var name string
		// The execution check stops a cancelled run from recording more work.
		err := tx.QueryRowContext(ctx,
			`UPDATE tool_invocations SET state = ?, output = ?, error = ?, updated_at = ?
			 WHERE id = ? AND execution_id = ? AND state = ?
			   AND EXISTS (SELECT 1 FROM executions WHERE id = ? AND state = ?)
			 RETURNING name`,
			u.To, u.Output, u.Error, now.UnixNano(), u.InvocationID, u.ExecutionID, u.From,
			u.ExecutionID, execution.StateWaitingForTool).Scan(&name)
		if err == sql.ErrNoRows {
			return fmt.Errorf("%w: tool invocation %s", execution.ErrConflict, u.InvocationID)
		}
		if err != nil {
			return fmt.Errorf("update tool invocation: %w", err)
		}
		return appendInvocationEvent(ctx, tx, u.ExecutionID, invocationEvents[u.To], u.InvocationID, name, u.Error, now)
	})
}

// closeInvocations settles unfinished invocations of an execution that is
// ending. A side effect that may be in flight becomes UNKNOWN.
func closeInvocations(ctx context.Context, tx *sql.Tx, executionID string, now time.Time) error {
	invocations, err := listInvocations(ctx, tx, executionID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE approvals SET state = ?, decided_at = ? WHERE execution_id = ? AND state = ?`,
		execution.ApprovalCancelled, now.UnixNano(), executionID, execution.ApprovalPending)
	if err != nil {
		return fmt.Errorf("cancel approvals: %w", err)
	}
	const message = "execution ended before the tool finished"
	for _, i := range invocations {
		if !i.State.Pending() {
			continue
		}
		to := execution.InvocationFailed
		if i.State == execution.InvocationRunning && !i.ReadOnly {
			to = execution.InvocationUnknown
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE tool_invocations SET state = ?, error = ?, updated_at = ? WHERE id = ?`,
			to, message, now.UnixNano(), i.ID)
		if err != nil {
			return fmt.Errorf("close tool invocation: %w", err)
		}
		if err := appendInvocationEvent(ctx, tx, executionID, invocationEvents[to], i.ID, i.Name, message, now); err != nil {
			return err
		}
	}
	return nil
}
