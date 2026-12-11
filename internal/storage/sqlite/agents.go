package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"aether/internal/agent"
)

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
