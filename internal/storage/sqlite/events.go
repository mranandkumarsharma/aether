package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	_ "modernc.org/sqlite"

	"aether/internal/execution"
)

// appendEvent assigns the next sequence number within the caller's transaction.
func appendEvent(ctx context.Context, tx *sql.Tx, executionID string, t execution.EventType, data json.RawMessage, at time.Time) error {
	if data == nil {
		data = json.RawMessage(`{}`)
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO execution_events (execution_id, sequence, type, schema_version, payload, created_at)
		 SELECT ?, COALESCE(MAX(sequence), 0) + 1, ?, ?, ?, ?
		 FROM execution_events WHERE execution_id = ?`,
		executionID, t, execution.EventSchemaVersion, string(data), at.UnixNano(), executionID)
	if err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	return nil
}

const eventColumns = `execution_id, sequence, type, schema_version, payload, created_at`

func scanEvent(r row) (execution.Event, error) {
	var e execution.Event
	var data string
	var created int64
	err := r.Scan(&e.ExecutionID, &e.Sequence, &e.Type, &e.SchemaVersion, &data, &created)
	e.Payload, e.CreatedAt = json.RawMessage(data), fromNanos(created)
	return e, err
}

func (s *Executions) ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]execution.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM execution_events
		 WHERE execution_id = ? AND sequence > ? ORDER BY sequence LIMIT ?`,
		executionID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []execution.Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("read event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Executions) ListEventsByType(ctx context.Context, executionID string, t execution.EventType) ([]execution.Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+eventColumns+` FROM execution_events
		 WHERE execution_id = ? AND type = ? ORDER BY sequence`,
		executionID, t)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []execution.Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("read event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
