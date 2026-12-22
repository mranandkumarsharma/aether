// Package sqlite persists agents, executions, and events in SQLite (WAL).
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"aether/internal/execution"
	"aether/internal/rules"
	"aether/internal/search"
	"aether/internal/telegram"
	"aether/internal/workflow"
	"aether/migrations"
)

// database is the one connection every area shares, with its transactions.
type database struct{ db *conn }

// Each area of the data has its own type, holding only its own queries. They
// share the connection, so one transaction can still cover several tables: a
// state change and its events are written together or not at all.
type (
	// Agents holds agent versions.
	Agents struct{ database }
	// Executions holds runs with their events, tool calls, and approvals.
	Executions struct{ database }
	// Workflows holds workflow definitions and their runs.
	Workflows struct{ database }
	// Memory holds what agents were allowed to remember.
	Memory struct{ database }
	// Servers holds the MCP servers the user added.
	Servers struct{ database }
	// Maintenance looks after the database as a whole.
	Maintenance struct{ database }
	// Search holds the folders searched, their files and passages.
	Search struct{ database }
	// Telegram holds the owner's paired chat and what was sent to it.
	Telegram struct{ database }
	// Rules holds the rules that let routine calls run without asking.
	Rules struct{ database }
)

// Store is every area together. Consumers declare the part they need.
type Store struct {
	database
	Agents
	Executions
	Workflows
	Memory
	Servers
	Maintenance
	Search
	Telegram
	Rules
}

var (
	_ execution.Store    = (*Store)(nil)
	_ workflow.Store     = (*Store)(nil)
	_ search.VectorStore = (*Store)(nil)
	_ telegram.Store     = (*Store)(nil)
	_ rules.Store        = (*Store)(nil)
)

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

	shared := database{&conn{DB: db, changes: newChanges()}}
	if err := shared.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{
		database: shared, Agents: Agents{shared}, Executions: Executions{shared},
		Workflows: Workflows{shared}, Memory: Memory{shared}, Servers: Servers{shared},
		Maintenance: Maintenance{shared}, Search: Search{shared}, Telegram: Telegram{shared}, Rules: Rules{shared},
	}, nil
}

// Close closes the connection.
func (s *Store) Close() error { return s.db.Close() }

func (s database) migrate(ctx context.Context) error {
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

func (s database) apply(ctx context.Context, name string, version int) error {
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

func (s database) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() // A no-op after Commit.
	// Rows changed on this transaction's connection, before and after: a
	// transaction that only read is not a change.
	var before, after int64
	if err := tx.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&before); err != nil {
		return fmt.Errorf("count changes: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&after); err != nil {
		return fmt.Errorf("count changes: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	if after > before {
		s.db.changes.bump()
	}
	return nil
}

type row interface{ Scan(...any) error }

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func fromNanos(n int64) time.Time { return time.Unix(0, n).UTC() }

// current reports whether a row exists and has not been replaced. A replaced
// version is stored under name~version.
func (s database) current(ctx context.Context, table, id string, missing error) (bool, error) {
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
