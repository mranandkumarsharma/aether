package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// The sweep that ends unanswered approvals reads only those still pending.
func TestTheSweepUsesThePendingIndex(t *testing.T) {
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+pendingBefore, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if got := strings.Join(plan, " | "); !strings.Contains(got, "approvals_pending") || strings.Contains(got, "SCAN approvals") {
		t.Fatalf("plan: %s", got)
	}
}
