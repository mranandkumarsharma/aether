package sqlite

import (
	"context"
	"errors"
	"fmt"
	"time"

	"aether/internal/execution"
	"aether/internal/id"
	"aether/internal/rules"
)

func (s *Rules) PutRule(ctx context.Context, r rules.Rule) (rules.Rule, error) {
	if r.ID == "" {
		r.ID = id.New("rule")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO approval_rules (id, tool, agent, host, created_at, until) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (tool, agent, host) DO UPDATE SET until = excluded.until`,
		r.ID, r.Tool, r.Agent, r.Host, r.CreatedAt.UnixNano(), r.Until.UnixNano())
	if err != nil {
		return rules.Rule{}, fmt.Errorf("put rule: %w", err)
	}
	return s.getRule(ctx, `tool = ? AND agent = ? AND host = ?`, r.Tool, r.Agent, r.Host)
}

func (s *Rules) getRule(ctx context.Context, where string, args ...any) (rules.Rule, error) {
	var r rules.Rule
	var created, until, last int64
	err := s.db.QueryRowContext(ctx, `SELECT id, tool, agent, host, created_at, until, uses, last_used FROM approval_rules WHERE `+where, args...).
		Scan(&r.ID, &r.Tool, &r.Agent, &r.Host, &created, &until, &r.Uses, &last)
	r.CreatedAt, r.Until = fromNanos(created), fromNanos(until)
	if last != 0 {
		r.LastUsed = fromNanos(last)
	}
	return r, err
}

func (s *Rules) ListRules(ctx context.Context) ([]rules.Rule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, tool, agent, host, created_at, until, uses, last_used FROM approval_rules ORDER BY tool, agent, host`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rules.Rule
	for rows.Next() {
		var r rules.Rule
		var created, until, last int64
		if err := rows.Scan(&r.ID, &r.Tool, &r.Agent, &r.Host, &created, &until, &r.Uses, &last); err != nil {
			return nil, err
		}
		r.CreatedAt, r.Until = fromNanos(created), fromNanos(until)
		if last != 0 {
			r.LastUsed = fromNanos(last)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Rules) RemoveRule(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM approval_rules WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, execution.ErrNotFound)
	}
	return nil
}

func (s *Rules) RuleUsed(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE approval_rules SET uses = uses + 1, last_used = ? WHERE id = ?`, at.UnixNano(), id)
	return err
}
