package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"aether/internal/telegram"
)

// keepClosed is how long an answered row is kept, so a late tap on its
// buttons is told it was answered.
const keepClosed = 30 * 24 * time.Hour

func (s *Telegram) TelegramChat(ctx context.Context) (chat, offset int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT chat, next_update FROM telegram_chat WHERE id = 1`).Scan(&chat, &offset)
	return chat, offset, err
}

func (s *Telegram) SetTelegramChat(ctx context.Context, chat int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE telegram_chat SET chat = ?1 WHERE id = 1 AND chat != ?1`, chat)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		// Row numbers are not used again, so an old button answers nothing.
		_, err = tx.ExecContext(ctx, `DELETE FROM telegram_sent`)
		return err
	})
}

func (s *Telegram) SetTelegramOffset(ctx context.Context, offset int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE telegram_chat SET next_update = MAX(next_update, ?) WHERE id = 1`, offset)
	return err
}

func (s *Telegram) ClaimTelegram(ctx context.Context, key, line string) (int64, bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO telegram_sent (key, line, created_at) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING`,
		key, line, time.Now().UnixNano())
	if err != nil {
		return 0, false, fmt.Errorf("claim telegram message: %w", err)
	}
	var row int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM telegram_sent WHERE key = ?`, key).Scan(&row); err != nil {
		return 0, false, err
	}
	n, err := res.RowsAffected()
	return row, n == 1, err
}

func (s *Telegram) SetTelegramMessage(ctx context.Context, row, message int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE telegram_sent SET message = ? WHERE id = ?`, message, row)
	return err
}

func (s *Telegram) DropTelegram(ctx context.Context, row int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM telegram_sent WHERE id = ? AND message = 0`, row)
	return err
}

func (s *Telegram) TelegramRow(ctx context.Context, row int64) (telegram.Sent, bool, error) {
	var t telegram.Sent
	var closed bool
	err := s.db.QueryRowContext(ctx, `SELECT id, key, line, message, closed FROM telegram_sent WHERE id = ?`, row).
		Scan(&t.Row, &t.Key, &t.Line, &t.Message, &closed)
	if errors.Is(err, sql.ErrNoRows) || closed {
		return telegram.Sent{}, false, nil
	}
	return t, err == nil, err
}

func (s *Telegram) OpenTelegram(ctx context.Context) ([]telegram.Sent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, key, line, message FROM telegram_sent WHERE closed = 0 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []telegram.Sent
	for rows.Next() {
		var t telegram.Sent
		if err := rows.Scan(&t.Row, &t.Key, &t.Line, &t.Message); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Telegram) CloseTelegram(ctx context.Context, row int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE telegram_sent SET closed = 1 WHERE id = ?`, row); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM telegram_sent WHERE closed = 1 AND created_at < ?`, time.Now().Add(-keepClosed).UnixNano())
	return err
}
