package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"aether/internal/execution"
	"aether/internal/memory"
)

const sessionColumns = `id, agent_id, created_at, chat, title, model, notes, updated_at, archived`

func scanSession(r row) (execution.Session, error) {
	var s execution.Session
	var created, updated int64
	err := r.Scan(&s.ID, &s.AgentID, &created, &s.Chat, &s.Title, &s.Model, &s.Notes, &updated, &s.Archived)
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

// UpdateChat changes a chat's title, settings, and whether it is archived.
func (s *Executions) UpdateChat(ctx context.Context, sess execution.Session) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET title = ?, model = ?, notes = ?, archived = ? WHERE id = ? AND chat = 1`,
		sess.Title, sess.Model, sess.Notes, sess.Archived, sess.ID)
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
		// A new message brings an archived chat back.
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ?, archived = 0 WHERE id = ?`, x.CreatedAt.UnixNano(), x.SessionID); err != nil {
			return fmt.Errorf("update chat: %w", err)
		}
		return insertExecution(ctx, tx, x)
	})
}

// savedBy selects the IDs of the tool calls a chat's turns made. A memory's ID
// is the ID of the remember call that saved it, so these find what the chat saved.
const savedBy = `SELECT id FROM tool_invocations WHERE execution_id IN (SELECT id FROM executions WHERE session_id = ?)`

// ChatMemories returns what the turns of a chat saved to memory, oldest first.
func (s *Executions) ChatMemories(ctx context.Context, id string) ([]memory.Memory, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, text, created_at FROM memories WHERE id IN (`+savedBy+`) ORDER BY created_at, id`, id)
	if err != nil {
		return nil, fmt.Errorf("read chat memories: %w", err)
	}
	defer rows.Close()
	out := []memory.Memory{}
	for rows.Next() {
		var m memory.Memory
		var at int64
		if err := rows.Scan(&m.ID, &m.Text, &at); err != nil {
			return nil, fmt.Errorf("read chat memory: %w", err)
		}
		m.CreatedAt = fromNanos(at)
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteChat removes a chat and every turn of it, with their events, tool
// calls, and approvals; with forget, also what its turns saved to memory. It
// refuses while a turn has not finished, since the engine may still be at work
// on it or a person may still have to decide.
func (s *Executions) DeleteChat(ctx context.Context, id string, forget bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var chat bool
		if err := tx.QueryRowContext(ctx, `SELECT chat FROM sessions WHERE id = ?`, id).Scan(&chat); errors.Is(err, sql.ErrNoRows) || (err == nil && !chat) {
			return execution.ErrNotFound
		} else if err != nil {
			return fmt.Errorf("read chat: %w", err)
		}
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE session_id = ? AND state NOT IN (?, ?, ?)`,
			id, execution.StateCompleted, execution.StateFailed, execution.StateCancelled).Scan(&open); err != nil {
			return fmt.Errorf("read chat: %w", err)
		}
		if open > 0 {
			return fmt.Errorf("%w: a turn has not finished; stop it or answer it first", execution.ErrConflict)
		}
		if forget {
			// Before the tool calls that name them are gone.
			if _, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE id IN (`+savedBy+`)`, id); err != nil {
				return fmt.Errorf("forget chat memories: %w", err)
			}
		}
		const turns = `SELECT id FROM executions WHERE session_id = ?`
		// Rows that refer to others go first.
		for _, query := range []string{
			`DELETE FROM approvals WHERE execution_id IN (` + turns + `)`,
			`DELETE FROM tool_invocations WHERE execution_id IN (` + turns + `)`,
			`DELETE FROM execution_events WHERE execution_id IN (` + turns + `)`,
			`DELETE FROM executions WHERE session_id = ?`,
			`DELETE FROM sessions WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(ctx, query, id); err != nil {
				return fmt.Errorf("delete chat: %w", err)
			}
		}
		return nil
	})
}

// ExecutionSources says, for each of the executions given, what it was part
// of: a chat, or a step of a workflow run. Executions on their own are left
// out.
func (s *Executions) ExecutionSources(ctx context.Context, ids []string) (map[string]execution.Source, error) {
	out := make(map[string]execution.Source, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	in := "(" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
	for _, q := range []struct{ kind, query string }{
		{execution.SourceChat, `SELECT e.id, s.id, s.title FROM executions e JOIN sessions s ON s.id = e.session_id
			WHERE s.chat = 1 AND e.id IN ` + in},
		{execution.SourceWorkflow, `SELECT st.execution_id, st.run_id, w.name FROM workflow_steps st
			JOIN workflow_runs r ON r.id = st.run_id JOIN workflows w ON w.id = r.workflow_id
			WHERE st.execution_id IN ` + in},
	} {
		rows, err := s.db.QueryContext(ctx, q.query, args...)
		if err != nil {
			return nil, fmt.Errorf("find what runs belong to: %w", err)
		}
		for rows.Next() {
			var id string
			src := execution.Source{Kind: q.kind}
			if err := rows.Scan(&id, &src.ID, &src.Name); err != nil {
				rows.Close()
				return nil, fmt.Errorf("find what runs belong to: %w", err)
			}
			if q.kind == execution.SourceWorkflow {
				// Replaced and removed versions are kept as name~id.
				src.Name, _, _ = strings.Cut(src.Name, "~")
			}
			out[id] = src
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, fmt.Errorf("find what runs belong to: %w", err)
		}
	}
	return out, nil
}

// like turns search words into a LIKE pattern that matches them anywhere,
// with % and _ taken literally.
func like(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// SearchChats returns chats, archived or not, the most recently used first:
// with words, those whose title or any message has them; each with its number
// of turns and the latest message that matched (or its latest, with no words).
func (s *Executions) SearchChats(ctx context.Context, q string, archived bool, limit int) ([]execution.ChatHit, error) {
	pattern := like(q)
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+`, turns, hit FROM (
		SELECT s.*, (SELECT COUNT(*) FROM executions e WHERE e.session_id = s.id) AS turns,
			COALESCE((SELECT CASE WHEN e.input LIKE ?1 ESCAPE '\' THEN e.input ELSE e.output END FROM executions e
				WHERE e.session_id = s.id AND (e.input LIKE ?1 ESCAPE '\' OR e.output LIKE ?1 ESCAPE '\')
				ORDER BY e.created_at DESC LIMIT 1), '') AS hit
		FROM sessions s WHERE s.chat = 1 AND s.archived = ?4)
		WHERE ?2 = '' OR title LIKE ?1 ESCAPE '\' OR hit != ''
		ORDER BY updated_at DESC, id LIMIT ?3`, pattern, q, limit, archived)
	if err != nil {
		return nil, fmt.Errorf("search chats: %w", err)
	}
	defer rows.Close()
	out := []execution.ChatHit{}
	for rows.Next() {
		var h execution.ChatHit
		var created, updated int64
		if err := rows.Scan(&h.ID, &h.AgentID, &created, &h.Chat, &h.Title, &h.Model, &h.Notes, &updated, &h.Archived, &h.Turns, &h.Match); err != nil {
			return nil, fmt.Errorf("read chat: %w", err)
		}
		h.CreatedAt, h.UpdatedAt = fromNanos(created), fromNanos(updated)
		if updated == 0 {
			h.UpdatedAt = h.CreatedAt
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SearchDirectExecutions returns the runs started on their own, neither a
// chat's turn nor a workflow's step, newest first; with words, those whose
// task, answer, or agent's name has them.
func (s *Executions) SearchDirectExecutions(ctx context.Context, q string, limit int) ([]execution.Execution, error) {
	cols := strings.ReplaceAll("e."+executionColumns, ", ", ", e.")
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM executions e JOIN sessions s ON s.id = e.session_id
		WHERE s.chat = 0 AND NOT EXISTS (SELECT 1 FROM workflow_steps st WHERE st.execution_id = e.id)
		AND (?2 = '' OR e.input LIKE ?1 ESCAPE '\' OR e.output LIKE ?1 ESCAPE '\'
			OR EXISTS (SELECT 1 FROM agents a WHERE a.id = e.agent_id AND a.name LIKE ?1 ESCAPE '\'))
		ORDER BY e.created_at DESC, e.id LIMIT ?3`, like(q), q, limit)
	if err != nil {
		return nil, fmt.Errorf("search runs: %w", err)
	}
	defer rows.Close()
	out := []execution.Execution{}
	for rows.Next() {
		x, err := scanExecution(rows)
		if err != nil {
			return nil, fmt.Errorf("read run: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
