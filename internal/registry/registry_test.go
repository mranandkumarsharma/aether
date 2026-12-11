package registry_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"aether/internal/agent"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/registry"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
)

// setup uses the real store and tool runtime, with the test model provider.
func setup(t *testing.T) (*registry.Registry, *sqlite.Store, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"data", "work"} {
		if err := os.Mkdir(filepath.Join(base, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := sqlite.Open(context.Background(), filepath.Join(base, "data", "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runtime, err := tools.New(filepath.Join(base, "data"), store)
	if err != nil {
		t.Fatal(err)
	}
	return registry.New(store, runtime, inference.Registry{"fake": fake.Provider{}}), store, filepath.Join(base, "work")
}

func newAgent(t *testing.T, name, model string) agent.Agent {
	t.Helper()
	a, err := agent.New(name, "x", model)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestReplacingKeepsAnUnchangedAgent(t *testing.T) {
	r, _, _ := setup(t)
	ctx := context.Background()
	first, created, err := r.Register(ctx, newAgent(t, "a", "fake:echo"), nil, true)
	if err != nil || !created {
		t.Fatalf("first = %v, %v", created, err)
	}
	again, created, err := r.Register(ctx, newAgent(t, "a", "fake:echo"), nil, true)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("unchanged = %s %v %v, want %s", again.ID, created, err, first.ID)
	}
	if _, _, err := r.Register(ctx, newAgent(t, "a", "fake:echo"), nil, false); !errors.Is(err, agent.ErrExists) {
		t.Fatalf("create over an existing name = %v", err)
	}
}

func TestNothingIsStoredWhenARuleFails(t *testing.T) {
	r, store, work := setup(t)
	ctx := context.Background()
	bad := newAgent(t, "tool", "fake:echo")
	bad.Tools = []string{"no_such_tool"}
	folder := newAgent(t, "folder", "fake:echo")
	folder.Tools, folder.AllowedPaths = []string{"read_file"}, []string{work + "/missing"}
	for _, a := range []agent.Agent{bad, folder, newAgent(t, "provider", "nobody:model")} {
		if _, _, err := r.Register(ctx, a, nil, true); err == nil {
			t.Errorf("registered %s", a.Name)
		}
	}
	if all, err := store.ListAllAgents(ctx); err != nil || len(all) != 0 {
		t.Fatalf("stored = %v, %v", all, err)
	}
}

// One agent may write a folder and another may run commands there, but never
// both, even when they register at the same moment.
func TestConflictingRegistrationsCannotBothPass(t *testing.T) {
	for range 20 {
		r, _, work := setup(t)
		writer := newAgent(t, "writer", "fake:echo")
		writer.Tools, writer.WritePaths = []string{"write_file"}, []string{work}
		runner := newAgent(t, "runner", "fake:echo")
		runner.Tools = []string{"run_command"}
		runner.Options = agent.Options{CommandDir: work, Commands: []agent.Command{{Name: "c", Argv: []string{"/bin/sh"}}}}

		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, a := range []agent.Agent{writer, runner} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, errs[i] = r.Register(context.Background(), a, nil, true)
			}()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("writer: %v; runner: %v", errs[0], errs[1])
		}
	}
}
