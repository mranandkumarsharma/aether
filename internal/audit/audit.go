// Package audit keeps a record of what people and agents did: signing in,
// changes to accounts and grants, approvals, and tool calls. Entries are only
// ever added. Each carries a hash of itself and of the entry before it, so an
// entry changed or removed later breaks the chain and Verify finds it.
//
// The chain shows tampering by anyone who edits the file without rewriting
// every later entry. It cannot stop someone who can write the file from
// rewriting the whole chain; that needs a copy of the newest hash kept
// elsewhere.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

// What happened. Each names one kind of entry.
const (
	SignedIn        = "signed_in"
	SignInFailed    = "sign_in_failed"
	SignInLimited   = "sign_in_limited"
	SignedOut       = "signed_out"
	PasswordChanged = "password_changed"
	AccountAdded    = "account_added"
	AccountChanged  = "account_changed"
	AccountRemoved  = "account_removed"
	GrantsChanged   = "grants_changed"
	Approved        = "approved"
	Denied          = "denied"
	ToolRan         = "tool_ran"
	ToolFailed      = "tool_failed"
	ToolRefused     = "tool_refused"
	Answered        = "answered"
	RuleMade        = "rule_made"
	RuleRemoved     = "rule_removed"
	// WorkflowChanged and WorkflowRemoved are an admin's changes to the
	// workflows of another account.
	WorkflowChanged = "workflow_changed"
	WorkflowRemoved = "workflow_removed"
	// SearchModelChanged is a folder set to be searched by meaning with a model.
	SearchModelChanged = "search_model_changed"
)

// Actions lists every kind of entry, for filters.
var Actions = []string{SignedIn, SignInFailed, SignInLimited, SignedOut, PasswordChanged,
	AccountAdded, AccountChanged, AccountRemoved, GrantsChanged, Approved, Denied,
	ToolRan, ToolFailed, ToolRefused, Answered, RuleMade, RuleRemoved, WorkflowChanged, WorkflowRemoved, SearchModelChanged}

// Event is one entry.
type Event struct {
	ID int64     `json:"id"`
	At time.Time `json:"at"`
	// Account is whose account the entry is about; its holder may read it.
	Account string `json:"account"`
	// Actor is who did it: an account, "agent NAME", or empty when unknown,
	// as for a wrong name at sign-in.
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Detail string `json:"detail,omitempty"`
	// From is the client's address, when the entry came from a request.
	From string `json:"from,omitempty"`
}

// Query selects entries, newest first.
type Query struct {
	Account string // only this account's, when set
	Action  string // only this kind, when set
	Before  int64  // only entries older than this ID, when set
	Limit   int    // at most this many; 100 when zero, never more than 500
}

// Check is the result of Verify.
type Check struct {
	Intact  bool `json:"intact"`
	Checked int  `json:"checked"`
	// Broken is the first entry whose hash or link does not match.
	Broken int64 `json:"broken,omitempty"`
}

// Log is the record.
type Log struct {
	db   *sql.DB
	now  func() time.Time
	keep time.Duration

	mu    sync.Mutex // orders writers, so each links to the one before
	added int
}

// DefaultKeep is how long entries are kept.
const DefaultKeep = 180 * 24 * time.Hour

const pruneEvery = 1000

// Open opens, or creates, the record at path.
func Open(ctx context.Context, path string) (*Log, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open audit log: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS events (
		id      INTEGER PRIMARY KEY,
		at      INTEGER NOT NULL,
		account TEXT NOT NULL,
		actor   TEXT NOT NULL,
		action  TEXT NOT NULL,
		detail  TEXT NOT NULL,
		origin  TEXT NOT NULL,
		prev    BLOB NOT NULL,
		hash    BLOB NOT NULL
	);
	CREATE INDEX IF NOT EXISTS events_by_account ON events (account, id)`); err != nil {
		db.Close()
		return nil, fmt.Errorf("create audit log: %w", err)
	}
	l := &Log{db: db, now: time.Now, keep: DefaultKeep}
	if err := l.prune(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return l, nil
}

// Close closes the record.
func (l *Log) Close() error { return l.db.Close() }

// Record adds an entry. Long or odd text is cut and cleaned, so an entry can
// always be shown as one plain line.
func (l *Log) Record(ctx context.Context, e Event) error {
	e.Account = clean(e.Account, 64)
	e.Actor = clean(e.Actor, 96)
	e.Action = clean(e.Action, 32)
	e.Detail = clean(e.Detail, 300)
	e.From = clean(e.From, 128)
	if e.Action == "" {
		return errors.New("an audit entry needs an action")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	at := l.now().UTC()
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	defer tx.Rollback()
	var prev []byte
	if err := tx.QueryRowContext(ctx, `SELECT hash FROM events ORDER BY id DESC LIMIT 1`).Scan(&prev); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("record audit entry: %w", err)
	}
	if prev == nil {
		prev = []byte{}
	}
	sum := digest(prev, at.UnixNano(), e)
	if _, err := tx.ExecContext(ctx, `INSERT INTO events (at, account, actor, action, detail, origin, prev, hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		at.UnixNano(), e.Account, e.Actor, e.Action, e.Detail, e.From, prev, sum); err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record audit entry: %w", err)
	}
	if l.added++; l.added%pruneEvery == 0 {
		return l.prune(ctx)
	}
	return nil
}

// List returns entries, newest first.
func (l *Log) List(ctx context.Context, q Query) ([]Event, error) {
	if q.Limit <= 0 {
		q.Limit = 100
	}
	q.Limit = min(q.Limit, 500)
	where, args := []string{"1 = 1"}, []any{}
	if q.Account != "" {
		where, args = append(where, "account = ?"), append(args, q.Account)
	}
	if q.Action != "" {
		where, args = append(where, "action = ?"), append(args, q.Action)
	}
	if q.Before > 0 {
		where, args = append(where, "id < ?"), append(args, q.Before)
	}
	rows, err := l.db.QueryContext(ctx, `SELECT id, at, account, actor, action, detail, origin FROM events WHERE `+
		strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, append(args, q.Limit)...)
	if err != nil {
		return nil, fmt.Errorf("read audit log: %w", err)
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Account, &e.Actor, &e.Action, &e.Detail, &e.From); err != nil {
			return nil, fmt.Errorf("read audit log: %w", err)
		}
		e.At = time.Unix(0, at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// Verify walks the chain from the oldest entry kept. Each entry's hash must
// match its contents and the hash of the entry before it.
func (l *Log) Verify(ctx context.Context) (Check, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rows, err := l.db.QueryContext(ctx, `SELECT id, at, account, actor, action, detail, origin, prev, hash FROM events ORDER BY id`)
	if err != nil {
		return Check{}, fmt.Errorf("read audit log: %w", err)
	}
	defer rows.Close()
	c := Check{Intact: true}
	var last []byte
	for rows.Next() {
		var e Event
		var at int64
		var prev, sum []byte
		if err := rows.Scan(&e.ID, &at, &e.Account, &e.Actor, &e.Action, &e.Detail, &e.From, &prev, &sum); err != nil {
			return Check{}, fmt.Errorf("read audit log: %w", err)
		}
		// The oldest entry kept links to one pruned away: it is the anchor.
		linked := last == nil || bytes.Equal(prev, last)
		if !linked || !bytes.Equal(sum, digest(prev, at, e)) {
			return Check{Intact: false, Checked: c.Checked, Broken: e.ID}, nil
		}
		last = sum
		c.Checked++
	}
	return c, rows.Err()
}

// prune removes entries older than the keeping time, from the oldest up to the
// first one still kept. An old time after that, from a clock that was wrong,
// stays: taking it out of the middle would break the chain.
func (l *Log) prune(ctx context.Context) error {
	cutoff := l.now().Add(-l.keep).UnixNano()
	if _, err := l.db.ExecContext(ctx, `DELETE FROM events WHERE at < ?1
		AND id < COALESCE((SELECT MIN(id) FROM events WHERE at >= ?1), 9223372036854775807)`, cutoff); err != nil {
		return fmt.Errorf("prune audit log: %w", err)
	}
	return nil
}

// digest hashes an entry with the hash before it. Each field carries its
// length, so moving text from one field to the next changes the hash.
func digest(prev []byte, at int64, e Event) []byte {
	h := sha256.New()
	field := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	var t [8]byte
	binary.BigEndian.PutUint64(t[:], uint64(at))
	field(prev)
	field(t[:])
	for _, s := range []string{e.Account, e.Actor, e.Action, e.Detail, e.From} {
		field([]byte(s))
	}
	return h.Sum(nil)
}

// clean keeps text to one line of printable characters, at most n runes.
func clean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
