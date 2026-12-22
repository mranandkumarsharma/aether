package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"aether/internal/execution"
)

const approvalColumns = `id, execution_id, invocation_id, tool_name, arguments, summary, precondition, state, created_at, decided_at`

func scanApproval(r row) (execution.Approval, error) {
	var a execution.Approval
	var created int64
	var decided sql.NullInt64
	err := r.Scan(&a.ID, &a.ExecutionID, &a.InvocationID, &a.ToolName, &a.Arguments,
		&a.Summary, &a.Precondition, &a.State, &created, &decided)
	a.CreatedAt = fromNanos(created)
	if decided.Valid {
		a.DecidedAt = fromNanos(decided.Int64)
	}
	return a, err
}

func insertApproval(ctx context.Context, tx *sql.Tx, a execution.Approval) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO approvals (`+approvalColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)`,
		a.ID, a.ExecutionID, a.InvocationID, a.ToolName, a.Arguments, a.Summary, a.Precondition,
		a.State, a.CreatedAt.UnixNano())
	if err != nil {
		return fmt.Errorf("insert approval: %w", err)
	}
	return nil
}

func getApproval(r row) (execution.Approval, error) {
	a, err := scanApproval(r)
	if errors.Is(err, sql.ErrNoRows) {
		return a, execution.ErrApprovalNotFound
	}
	if err != nil {
		return a, fmt.Errorf("read approval: %w", err)
	}
	return a, nil
}

func (s *Executions) GetApproval(ctx context.Context, id string) (execution.Approval, error) {
	return getApproval(s.db.QueryRowContext(ctx, `SELECT `+approvalColumns+` FROM approvals WHERE id = ?`, id))
}

func (s *Executions) ApprovalFor(ctx context.Context, invocationID string) (execution.Approval, bool, error) {
	a, err := getApproval(s.db.QueryRowContext(ctx,
		`SELECT `+approvalColumns+` FROM approvals WHERE invocation_id = ?`, invocationID))
	if errors.Is(err, execution.ErrApprovalNotFound) {
		return execution.Approval{}, false, nil
	}
	return a, err == nil, err
}

func (s *Executions) ListApprovals(ctx context.Context, executionID string) ([]execution.Approval, error) {
	rows, err := s.db.QueryContext(ctx,
		executionApproval, executionID)
	if err != nil {
		return nil, fmt.Errorf("list approvals: %w", err)
	}
	defer rows.Close()
	var out []execution.Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("read approval: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Executions) Decide(ctx context.Context, approvalID string, approve bool) (execution.Approval, error) {
	var a execution.Approval
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		a, err = decide(ctx, tx, approvalID, approve, "the user did not approve this")
		return err
	})
	if err != nil {
		return execution.Approval{}, err
	}
	return a, nil
}

// pendingBefore finds approvals still pending that were asked for before a
// time. The state is written out, not a parameter, so that the partial index
// approvals_pending is used.
const pendingBefore = `SELECT id FROM approvals WHERE state = 'PENDING' AND created_at < ? ORDER BY created_at LIMIT 100`

// ExpireApprovals denies the approvals still pending that were asked for
// before, as if the person had said no, and gives them.
func (s *Executions) ExpireApprovals(ctx context.Context, before time.Time, why string) ([]execution.Approval, error) {
	var out []execution.Approval
	err := s.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, pendingBefore, before.UnixNano())
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			a, err := decide(ctx, tx, id, false, why)
			if err != nil {
				return err
			}
			out = append(out, a)
		}
		return nil
	})
	return out, err
}

// decide approves or denies a pending approval within tx; why is what a
// denial records.
func decide(ctx context.Context, tx *sql.Tx, approvalID string, approve bool, why string) (execution.Approval, error) {
	var a execution.Approval
	err := func() error {
		var err error
		a, err = getApproval(tx.QueryRowContext(ctx,
			`SELECT `+approvalColumns+` FROM approvals WHERE id = ?`, approvalID))
		if err != nil {
			return err
		}
		if a.State != execution.ApprovalPending {
			return fmt.Errorf("%w: approval is already %s", execution.ErrConflict, a.State)
		}
		now := time.Now().UTC()
		state, invocation, event, message := execution.ApprovalApproved, execution.InvocationAuthorized, execution.EventApprovalGranted, ""
		if !approve {
			state, invocation, event, message = execution.ApprovalDenied, execution.InvocationDenied, execution.EventApprovalDenied, why
		}
		a.State, a.DecidedAt = state, now
		_, err = tx.ExecContext(ctx, `UPDATE approvals SET state = ?, decided_at = ? WHERE id = ?`,
			state, now.UnixNano(), a.ID)
		if err != nil {
			return fmt.Errorf("update approval: %w", err)
		}

		data, err := json.Marshal(map[string]string{"approval_id": a.ID, "invocation_id": a.InvocationID})
		if err != nil {
			return fmt.Errorf("encode approval event: %w", err)
		}
		_, err = transition(ctx, tx, execution.Transition{
			ExecutionID: a.ExecutionID, From: execution.StateWaitingForApproval,
			To: execution.StateQueued, Event: event, Payload: data,
		})
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE tool_invocations SET state = ?, error = ?, updated_at = ? WHERE id = ? AND state = ?`,
			invocation, message, now.UnixNano(), a.InvocationID, execution.InvocationRequested)
		if err != nil {
			return fmt.Errorf("update tool invocation: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("%w: tool invocation is no longer waiting", execution.ErrConflict)
		}
		return appendInvocationEvent(ctx, tx, a.ExecutionID, invocationEvents[invocation], a.InvocationID, a.ToolName, message, now)
	}()
	return a, err
}

func (s *Executions) Reconcile(ctx context.Context, invocationID string, succeeded bool) (execution.ToolInvocation, error) {
	var i execution.ToolInvocation
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		i, err = scanInvocation(tx.QueryRowContext(ctx,
			`SELECT `+invocationColumns+` FROM tool_invocations WHERE id = ?`, invocationID))
		if errors.Is(err, sql.ErrNoRows) {
			return execution.ErrToolNotFound
		}
		if err != nil {
			return fmt.Errorf("read tool invocation: %w", err)
		}
		if i.State != execution.InvocationUnknown {
			return fmt.Errorf("%w: tool invocation is %s, not UNKNOWN", execution.ErrConflict, i.State)
		}
		now := time.Now().UTC()
		outcome := "succeeded"
		i.State, i.Output, i.Error, i.UpdatedAt = execution.InvocationSucceeded, "the user confirmed that this happened", "", now
		if !succeeded {
			outcome = "failed"
			i.State, i.Output, i.Error = execution.InvocationFailed, "", "the user confirmed that this did not happen"
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE tool_invocations SET state = ?, output = ?, error = ?, updated_at = ? WHERE id = ?`,
			i.State, i.Output, i.Error, now.UnixNano(), i.ID)
		if err != nil {
			return fmt.Errorf("update tool invocation: %w", err)
		}
		data, err := json.Marshal(map[string]string{"invocation_id": i.ID, "name": i.Name, "outcome": outcome})
		if err != nil {
			return fmt.Errorf("encode reconcile event: %w", err)
		}
		if err := appendEvent(ctx, tx, i.ExecutionID, execution.EventToolReconciled, data, now); err != nil {
			return err
		}

		// Resume only if this was the last thing the execution was waiting on.
		var state execution.State
		var unresolved int
		err = tx.QueryRowContext(ctx,
			`SELECT state, (SELECT COUNT(*) FROM tool_invocations WHERE execution_id = ? AND state IN (?, ?))
			 FROM executions WHERE id = ?`,
			i.ExecutionID, execution.InvocationUnknown, execution.InvocationRunning, i.ExecutionID).Scan(&state, &unresolved)
		if err != nil {
			return fmt.Errorf("read execution: %w", err)
		}
		if state != execution.StateRecoveryRequired || unresolved > 0 {
			return nil
		}
		_, err = transition(ctx, tx, execution.Transition{
			ExecutionID: i.ExecutionID, From: state, To: execution.StateQueued, Event: execution.EventRecovered,
		})
		return err
	})
	if err != nil {
		return execution.ToolInvocation{}, err
	}
	return i, nil
}

// ApproveByRule records an approval given by a person's rule, and authorizes
// its call, at once: the execution does not stop to wait.
func (s *Executions) ApproveByRule(ctx context.Context, a execution.Approval, ruleID string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().UTC()
		a.State, a.CreatedAt, a.DecidedAt = execution.ApprovalApproved, now, now
		if err := insertApproval(ctx, tx, a); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE approvals SET decided_at = ? WHERE id = ?`, now.UnixNano(), a.ID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE tool_invocations SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
			execution.InvocationAuthorized, now.UnixNano(), a.InvocationID, execution.InvocationRequested)
		if err != nil {
			return fmt.Errorf("update tool invocation: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("%w: tool invocation is no longer waiting", execution.ErrConflict)
		}
		data, err := json.Marshal(map[string]string{"approval_id": a.ID, "invocation_id": a.InvocationID, "rule_id": ruleID})
		if err != nil {
			return err
		}
		if err := appendEvent(ctx, tx, a.ExecutionID, execution.EventApprovalGranted, data, now); err != nil {
			return err
		}
		return appendInvocationEvent(ctx, tx, a.ExecutionID, invocationEvents[execution.InvocationAuthorized], a.InvocationID, a.ToolName, "", now)
	})
}
