// Package sqlite persists agents, executions, and events in SQLite (WAL).
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/migrations"
)

type Store struct {
	db *sql.DB
}

var _ execution.Store = (*Store)(nil)

// Open opens or creates the database at an absolute path and migrates it.
func Open(ctx context.Context, path string) (*Store, error) {
	// Create the file first so it is never readable by other users. SQLite
	// gives the WAL files the same permissions.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close database file: %w", err)
	}

	query := url.Values{
		"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(1)"},
		"_txlock": {"immediate"},
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// One connection serializes writes, which suits a single-machine runtime.
	db.SetMaxOpenConns(1)

	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY)`)
	if err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}
	var current int
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	// Glob returns names in lexical order.
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		return fmt.Errorf("list migrations: %w", err)
	}
	latest := 0
	for _, name := range names {
		prefix, _, _ := strings.Cut(name, "_")
		version, err := strconv.Atoi(prefix)
		if err != nil {
			return fmt.Errorf("migration %s: bad version: %w", name, err)
		}
		latest = version
		if version <= current {
			continue
		}
		if err := s.apply(ctx, name, version); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	if current > latest {
		return fmt.Errorf("database schema version %d is newer than this binary supports (%d)", current, latest)
	}
	return nil
}

func (s *Store) apply(ctx context.Context, name string, version int) error {
	script, err := fs.ReadFile(migrations.FS, name)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, version)
		return err
	})
}

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() // A no-op after Commit.
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}

type row interface{ Scan(...any) error }

const agentColumns = `id, name, version, instructions, model, tools, allowed_paths, write_paths, python_tools, options, created_at`

func scanAgent(r row) (agent.Agent, error) {
	var a agent.Agent
	var created int64
	var tools, paths, writes, custom, options string
	if err := r.Scan(&a.ID, &a.Name, &a.Version, &a.Instructions, &a.Model, &tools, &paths, &writes, &custom, &options, &created); err != nil {
		return a, err
	}
	a.CreatedAt = fromNanos(created)
	a.Name, _, _ = strings.Cut(a.Name, "~")
	if err := errors.Join(
		json.Unmarshal([]byte(tools), &a.Tools),
		json.Unmarshal([]byte(paths), &a.AllowedPaths),
		json.Unmarshal([]byte(writes), &a.WritePaths),
		json.Unmarshal([]byte(custom), &a.Custom),
		json.Unmarshal([]byte(options), &a.Options),
	); err != nil {
		return a, fmt.Errorf("decode agent permissions: %w", err)
	}
	return a, nil
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertAgent(ctx context.Context, db executor, a agent.Agent) error {
	var encoded [5]string
	for i, v := range []any{a.Tools, a.AllowedPaths, a.WritePaths, a.Custom, a.Options} {
		data, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("encode agent: %w", err)
		}
		encoded[i] = string(data)
	}
	_, err := db.ExecContext(ctx,
		`INSERT INTO agents (`+agentColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Name, a.Version, a.Instructions, a.Model,
		encoded[0], encoded[1], encoded[2], encoded[3], encoded[4], a.CreatedAt.UnixNano())
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: agents.name") {
		return fmt.Errorf("%w: %q", agent.ErrExists, a.Name)
	}
	if err != nil {
		return fmt.Errorf("insert agent: %w", err)
	}
	return nil
}

func (s *Store) CreateAgent(ctx context.Context, a agent.Agent) error {
	return insertAgent(ctx, s.db, a)
}

// sameDefinition ignores identity, version, and creation time.
func sameDefinition(a, b agent.Agent) bool {
	normalize := func(x agent.Agent) string {
		x.ID, x.Version, x.CreatedAt = "", 0, time.Time{}
		data, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(data)
	}
	return normalize(a) == normalize(b)
}

// PutAgent returns the current agent of this name if its definition is the
// same, and otherwise stores a as the next version. Earlier versions are kept
// for the executions that use them.
func (s *Store) PutAgent(ctx context.Context, a agent.Agent) (agent.Agent, error) {
	out := a
	err := s.tx(ctx, func(tx *sql.Tx) error {
		current, err := scanAgent(tx.QueryRowContext(ctx,
			`SELECT `+agentColumns+` FROM agents WHERE name = ?`, a.Name))
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fmt.Errorf("read agent: %w", err)
		case sameDefinition(current, a):
			out = current
			return nil
		default:
			out.Version = current.Version + 1
			_, err := tx.ExecContext(ctx, `UPDATE agents SET name = name || '~' || id WHERE id = ?`, current.ID)
			if err != nil {
				return fmt.Errorf("retire agent version: %w", err)
			}
		}
		return insertAgent(ctx, tx, out)
	})
	if err != nil {
		return agent.Agent{}, err
	}
	return out, nil
}

// ListAllAgents includes replaced versions.
func (s *Store) ListAllAgents(ctx context.Context) ([]agent.Agent, error) {
	return s.listAgents(ctx, `SELECT `+agentColumns+` FROM agents ORDER BY name`)
}

// ListRecentExecutions returns executions, newest first.
func (s *Store) ListRecentExecutions(ctx context.Context, limit int) ([]execution.Execution, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+executionColumns+` FROM executions ORDER BY created_at DESC, id LIMIT ?`, limit)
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

func (s *Store) GetAgent(ctx context.Context, id string) (agent.Agent, error) {
	a, err := scanAgent(s.db.QueryRowContext(ctx, `SELECT `+agentColumns+` FROM agents WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return agent.Agent{}, agent.ErrNotFound
	}
	if err != nil {
		return agent.Agent{}, fmt.Errorf("read agent: %w", err)
	}
	return a, nil
}

// current reports whether a row exists and has not been replaced. A replaced
// version is stored under name~version.
func (s *Store) current(ctx context.Context, table, id string, missing error) (bool, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM `+table+` WHERE id = ?`, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, missing
	}
	if err != nil {
		return false, fmt.Errorf("read version: %w", err)
	}
	return !strings.Contains(name, "~"), nil
}

func (s *Store) IsCurrentAgent(ctx context.Context, id string) (bool, error) {
	return s.current(ctx, "agents", id, agent.ErrNotFound)
}

// RemoveAgent retires the current version of an agent and forgets its memory.
// Its history is kept, and the name can be used again.
func (s *Store) RemoveAgent(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var name string
		err := tx.QueryRowContext(ctx,
			`SELECT name FROM agents WHERE id = ? AND name NOT LIKE '%~%'`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return agent.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read agent: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM memories WHERE agent_name = ?`, name); err != nil {
			return fmt.Errorf("delete memories: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE agents SET name = name || '~' || id WHERE id = ?`, id); err != nil {
			return fmt.Errorf("remove agent: %w", err)
		}
		return nil
	})
}

// ListAgents returns the current version of each agent.
func (s *Store) ListAgents(ctx context.Context) ([]agent.Agent, error) {
	return s.listAgents(ctx, `SELECT `+agentColumns+` FROM agents WHERE name NOT LIKE '%~%' ORDER BY name`)
}

func (s *Store) listAgents(ctx context.Context, query string) ([]agent.Agent, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	defer rows.Close()
	var out []agent.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, fmt.Errorf("read agent: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

const executionColumns = `id, agent_id, agent_version, session_id, state, input, output, error, created_at, updated_at, started_at, paused_nanos`

func scanExecution(r row) (execution.Execution, error) {
	var x execution.Execution
	var created, updated int64
	var started sql.NullInt64
	err := r.Scan(&x.ID, &x.AgentID, &x.AgentVersion, &x.SessionID, &x.State,
		&x.Input, &x.Output, &x.Error, &created, &updated, &started, &x.Paused)
	x.CreatedAt, x.UpdatedAt = fromNanos(created), fromNanos(updated)
	if started.Valid {
		x.StartedAt = fromNanos(started.Int64)
	}
	return x, err
}

func (s *Store) CreateExecution(ctx context.Context, sess execution.Session, x execution.Execution) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return createExecution(ctx, tx, sess, x) })
}

func createExecution(ctx context.Context, tx *sql.Tx, sess execution.Session, x execution.Execution) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, created_at) VALUES (?, ?, ?)`,
		sess.ID, sess.AgentID, sess.CreatedAt.UnixNano())
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO executions (id, agent_id, agent_version, session_id, state, input, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		x.ID, x.AgentID, x.AgentVersion, x.SessionID, x.State, x.Input,
		x.CreatedAt.UnixNano(), x.UpdatedAt.UnixNano())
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

func (s *Store) GetExecution(ctx context.Context, id string) (execution.Execution, error) {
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

func (s *Store) ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error) {
	if len(states) == 0 {
		return nil, nil
	}
	args := make([]any, len(states))
	for i, state := range states {
		args[i] = state
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(states)), ",")
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+executionColumns+` FROM executions WHERE state IN (`+placeholders+`) ORDER BY created_at, id`,
		args...)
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

func (s *Store) Transition(ctx context.Context, t execution.Transition) (execution.Execution, error) {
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

func (s *Store) ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]execution.Event, error) {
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

func (s *Store) ListEventsByType(ctx context.Context, executionID string, t execution.EventType) ([]execution.Event, error) {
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

func fromNanos(n int64) time.Time { return time.Unix(0, n).UTC() }
