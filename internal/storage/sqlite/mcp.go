package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"aether/internal/mcp"
)

var ErrServerNotFound = errors.New("MCP server not found")

// PutMCPServer adds a server or replaces the one of the same name.
func (s *Store) PutMCPServer(ctx context.Context, server mcp.Server) error {
	data, err := json.Marshal(server)
	if err != nil {
		return fmt.Errorf("encode server: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO mcp_servers (name, config, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET config = excluded.config`,
		server.Name, string(data), time.Now().UnixNano())
	if err != nil {
		return fmt.Errorf("save server: %w", err)
	}
	return nil
}

func scanServer(r row) (mcp.Server, error) {
	var server mcp.Server
	var data string
	if err := r.Scan(&data); err != nil {
		return server, err
	}
	if err := json.Unmarshal([]byte(data), &server); err != nil {
		return server, fmt.Errorf("decode server: %w", err)
	}
	return server, nil
}

func (s *Store) MCPServer(ctx context.Context, name string) (mcp.Server, error) {
	server, err := scanServer(s.db.QueryRowContext(ctx, `SELECT config FROM mcp_servers WHERE name = ?`, name))
	if errors.Is(err, sql.ErrNoRows) {
		return server, ErrServerNotFound
	}
	return server, err
}

func (s *Store) MCPServers(ctx context.Context) ([]mcp.Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT config FROM mcp_servers ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list servers: %w", err)
	}
	defer rows.Close()
	var out []mcp.Server
	for rows.Next() {
		server, err := scanServer(rows)
		if err != nil {
			return nil, fmt.Errorf("read server: %w", err)
		}
		out = append(out, server)
	}
	return out, rows.Err()
}

func (s *Store) DeleteMCPServer(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mcp_servers WHERE name = ?`, name)
	if err != nil {
		return fmt.Errorf("delete server: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return ErrServerNotFound
	}
	return nil
}
