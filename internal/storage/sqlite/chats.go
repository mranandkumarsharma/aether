package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"aether/internal/execution"
)

const sessionColumns = `id, agent_id, created_at, chat, title, model, notes, updated_at`

func scanSession(r row) (execution.Session, error) {
	var s execution.Session
	var created, updated int64
	err := r.Scan(&s.ID, &s.AgentID, &created, &s.Chat, &s.Title, &s.Model, &s.Notes, &updated)
	s.CreatedAt, s.UpdatedAt = fromNanos(created), fromNanos(updated)
	if updated == 0 {
		s.UpdatedAt = s.CreatedAt
	}
	return s, err
}

// GetSession returns a session.
func (s *Executions) GetSession(ctx context.Context, id string) (execution.Session, error) {
	sess, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return execution.Session{}, execution.ErrNotFound
	}
	if err != nil {
		return execution.Session{}, fmt.Errorf("read session: %w", err)
	}
	return sess, nil
}

// ListChats returns chats, the most recently used first.
func (s *Executions) ListChats(ctx context.Context, limit int) ([]execution.Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE chat = 1 ORDER BY updated_at DESC, id LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list chats: %w", err)
	}
	defer rows.Close()
	out := []execution.Session{}
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("read chat: %w", err)
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// UpdateChat changes a chat's title and settings.
func (s *Executions) UpdateChat(ctx context.Context, sess execution.Session) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET title = ?, model = ?, notes = ? WHERE id = ? AND chat = 1`,
		sess.Title, sess.Model, sess.Notes, sess.ID)
	if err != nil {
		return fmt.Errorf("update chat: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return execution.ErrNotFound
	}
	return nil
}

// ListSessionExecutions returns a session's executions, oldest first.
func (s *Executions) ListSessionExecutions(ctx context.Context, sessionID string) ([]execution.Execution, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+executionColumns+` FROM executions WHERE session_id = ? ORDER BY created_at, id`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list turns: %w", err)
	}
	defer rows.Close()
	out := []execution.Execution{}
	for rows.Next() {
		x, err := scanExecution(rows)
		if err != nil {
			return nil, fmt.Errorf("read turn: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AddTurn stores a queued execution in an existing chat, once every earlier
// turn has finished.
func (s *Executions) AddTurn(ctx context.Context, x execution.Execution) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var chat bool
		if err := tx.QueryRowContext(ctx, `SELECT chat FROM sessions WHERE id = ?`, x.SessionID).Scan(&chat); errors.Is(err, sql.ErrNoRows) || (err == nil && !chat) {
			return execution.ErrNotFound
		} else if err != nil {
			return fmt.Errorf("read chat: %w", err)
		}
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE session_id = ? AND state NOT IN (?, ?, ?)`,
			x.SessionID, execution.StateCompleted, execution.StateFailed, execution.StateCancelled).Scan(&open); err != nil {
			return fmt.Errorf("read chat: %w", err)
		}
		if open > 0 {
			return fmt.Errorf("%w: the last answer has not finished", execution.ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ? WHERE id = ?`, x.CreatedAt.UnixNano(), x.SessionID); err != nil {
			return fmt.Errorf("update chat: %w", err)
		}
		return insertExecution(ctx, tx, x)
	})
}
