package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
)

// changes counts the writes that succeed, so that a reader can wait for the
// next one instead of asking again and again.
type changes struct {
	mu      sync.Mutex
	version uint64
	next    chan struct{} // Closed at the next write.
	// boot tells this daemon's counts from those of an earlier one.
	boot string
}

func newChanges() *changes {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return &changes{next: make(chan struct{}), boot: hex.EncodeToString(b)}
}

func (c *changes) bump() {
	c.mu.Lock()
	c.version++
	close(c.next)
	c.next = make(chan struct{})
	c.mu.Unlock()
}

func (c *changes) current() (string, chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.boot + "." + strconv.FormatUint(c.version, 10), c.next
}

// conn is the database, counting each statement that changed rows. Reads, and
// statements that changed nothing, are not counted.
type conn struct {
	*sql.DB
	changes *changes
}

func (c *conn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	r, err := c.DB.ExecContext(ctx, query, args...)
	c.counted(r, err)
	return r, err
}

func (c *conn) counted(r sql.Result, err error) {
	if err != nil {
		return
	}
	if n, err := r.RowsAffected(); err == nil && n > 0 {
		c.changes.bump()
	}
}

func (c *conn) Exec(query string, args ...any) (sql.Result, error) {
	r, err := c.DB.Exec(query, args...)
	c.counted(r, err)
	return r, err
}

// ChangeVersion names the state of the database: it differs after any write,
// and after the daemon restarts.
func (s *Store) ChangeVersion() string {
	v, _ := s.db.changes.current()
	return v
}

// WaitForChange returns the change version as soon as it differs from since,
// or when ctx ends.
func (s *Store) WaitForChange(ctx context.Context, since string) string {
	for {
		v, next := s.db.changes.current()
		if v != strings.TrimSpace(since) {
			return v
		}
		select {
		case <-next:
		case <-ctx.Done():
			return v
		}
	}
}
