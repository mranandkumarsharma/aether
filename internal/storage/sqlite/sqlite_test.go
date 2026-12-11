package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/migrations"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seed(t *testing.T, s *Store) (agent.Agent, execution.Execution) {
	t.Helper()
	ctx := context.Background()
	a, err := agent.New("a1", "", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sess := execution.Session{ID: "sess_1", AgentID: a.ID, CreatedAt: now}
	x := execution.Execution{
		ID: "exec_1", AgentID: a.ID, AgentVersion: 1, SessionID: sess.ID,
		State: execution.StateQueued, Input: "in", CreatedAt: now, UpdatedAt: now,
	}
	if err := s.CreateExecution(ctx, sess, x); err != nil {
		t.Fatal(err)
	}
	return a, x
}

func TestDataSurvivesReopen(t *testing.T) {
	// The unusual characters check that the path is escaped in the DSN.
	path := filepath.Join(t.TempDir(), "a dir?#%", "aether.db")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	s := open(t, path)
	a, x := seed(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("database is not at the requested path: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("database mode = %v", info.Mode().Perm())
	}

	s = open(t, path)
	ctx := context.Background()
	if got, err := s.GetAgent(ctx, a.ID); err != nil || !reflect.DeepEqual(got, a) {
		t.Fatalf("agent = %+v, err = %v", got, err)
	}
	events, err := s.ListEvents(ctx, x.ID, 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %v, err = %v", events, err)
	}
}

// Without an index these scan, and sort, the whole table on every refresh of
// the web page.
func TestFrequentQueriesUseIndexes(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	for query, index := range map[string]string{
		recentExecutions:  "executions_created",
		executionApproval: "approvals_execution",
	} {
		rows, err := s.database.db.Query("EXPLAIN QUERY PLAN "+query, 1)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if !strings.Contains(strings.Join(plan, "; "), "USING INDEX "+index) {
			t.Errorf("%s: plan = %q", index, plan)
		}
	}
}

func TestRetiredVersionsAreMarked(t *testing.T) {
	ctx := context.Background()
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	first, err := agent.New("a", "one", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	second, err := agent.New("a", "two", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	gone, err := agent.New("b", "x", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []agent.Agent{first, gone} {
		if err := s.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PutAgent(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveAgent(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListAllAgents(ctx)
	if err != nil || len(all) != 3 {
		t.Fatalf("agents = %d, %v", len(all), err)
	}
	for _, a := range all {
		// The first version of "a" was replaced, and "b" was removed.
		if want := a.Instructions != "two"; a.Retired != want || (a.Name != "a" && a.Name != "b") {
			t.Errorf("%s %q: retired = %v", a.Name, a.Instructions, a.Retired)
		}
	}
	current, err := s.ListAgents(ctx)
	if err != nil || len(current) != 1 || current[0].Retired {
		t.Fatalf("current = %+v, %v", current, err)
	}
}

func TestDuplicateAgentName(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	a, _ := seed(t, s)
	a.ID = "agent_other"
	if err := s.CreateAgent(context.Background(), a); !errors.Is(err, agent.ErrExists) {
		t.Fatalf("err = %v", err)
	}
}

func TestTransitionRejections(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	_, x := seed(t, s)
	cases := map[string]struct {
		t    execution.Transition
		want error
	}{
		"invalid": {
			execution.Transition{ExecutionID: x.ID, From: execution.StateQueued, To: execution.StateCompleted},
			execution.ErrInvalidTransition,
		},
		"stale": {
			execution.Transition{ExecutionID: x.ID, From: execution.StateRunning, To: execution.StateCompleted},
			execution.ErrConflict,
		},
		"missing": {
			execution.Transition{ExecutionID: "none", From: execution.StateQueued, To: execution.StateRunning},
			execution.ErrNotFound,
		},
	}
	ctx := context.Background()
	for name, c := range cases {
		if _, err := s.Transition(ctx, c.t); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	events, err := s.ListEvents(ctx, x.ID, 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("rejected transitions wrote events: %v, %v", events, err)
	}
}

func TestOnlyOneConcurrentTransitionWins(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "aether.db"))
	_, x := seed(t, s)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for range cap(results) {
		wg.Go(func() {
			_, err := s.Transition(context.Background(), execution.Transition{
				ExecutionID: x.ID, From: execution.StateQueued, To: execution.StateRunning,
				Event: execution.EventStarted,
			})
			results <- err
		})
	}
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, execution.ErrConflict):
			t.Error(err)
		}
	}
	if wins != 1 {
		t.Fatalf("winners = %d", wins)
	}
}

func TestUpgradesStep1Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aether.db")
	first, err := migrations.FS.ReadFile("0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		string(first),
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY)`,
		`INSERT INTO schema_migrations VALUES (1)`,
		`INSERT INTO agents VALUES ('agent_old', 'old', 1, '', 'fake:echo', 1)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	a, err := open(t, path).GetAgent(context.Background(), "agent_old")
	if err != nil || a.Name != "old" || len(a.Tools) != 0 || len(a.AllowedPaths) != 0 {
		t.Fatalf("agent = %+v, err = %v", a, err)
	}
}

func TestRefusesNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aether.db")
	s := open(t, path)
	if _, err := s.db.Exec(`INSERT INTO schema_migrations (version) VALUES (999)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if newer, err := Open(context.Background(), path); err == nil {
		newer.Close()
		t.Fatal("opened a database from a newer version")
	}
}
