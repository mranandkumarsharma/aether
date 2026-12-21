package workflow_test

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/scheduler"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
	"aether/internal/workflow"
)

var (
	loadBlocked = flag.Int("load-blocked", 40, "runs waiting on a person inside an agent step, for the load test")
	loadActive  = flag.Int("load-active", 10, "runs of three agent steps that must finish, for the load test")
)

// readCounter counts the runs the runner reads in full.
type readCounter struct {
	*sqlite.Store
	reads atomic.Int64
}

func (c *readCounter) GetRun(ctx context.Context, id string) (workflow.Run, []workflow.RunStep, error) {
	c.reads.Add(1)
	return c.Store.GetRun(ctx, id)
}

// TestLoad measures how the runner copes with many runs: blocked ones that
// wait inside an agent step for an approval, as runs often do, and active ones
// whose three steps must go one after another. It runs the real runner and
// scheduler on a real database, on the real clock. Bigger numbers:
//
//	go test ./internal/workflow -run TestLoad -v -load-blocked 1000 -load-active 50
func TestLoad(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, docs := filepath.Join(base, "data"), filepath.Join(base, "docs")
	for _, dir := range []string{data, docs} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := sqlite.Open(ctx, filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runtime, err := tools.New(data, store)
	if err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := execution.NewEngine(store, inference.Registry{"fake": fake.Provider{}}, runtime, execution.DefaultLimits())
	sched := scheduler.New(engine, store, 8, quiet)
	counted := &readCounter{Store: store}
	runner := workflow.NewRunner(counted, engine, sched.Wake, quiet)
	sched.Finished = runner.Wake

	echo, _ := agent.New("echo", "", "fake:echo")
	writer, _ := agent.New("writer", "", "fake:call-write_file")
	writer.Tools, writer.AllowedPaths, writer.WritePaths = []string{"read_file", "write_file"}, []string{docs}, []string{docs}
	if err := runtime.Prepare(&writer); err != nil {
		t.Fatal(err)
	}
	for _, a := range []agent.Agent{echo, writer} {
		if err := store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	save := func(name string, steps ...workflow.Step) workflow.Definition {
		d, err := workflow.New(name, steps)
		if err == nil {
			d, err = store.PutWorkflow(ctx, d)
		}
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	args, _ := json.Marshal(map[string]string{"path": "docs/out.txt", "content": "x"})
	blocked := save("blocked", workflow.Step{ID: "w", Type: workflow.StepAgent, Agent: "writer", Input: string(args)})
	chain := save("chain", agentStep("a", "echo", "{{input}}"), agentStep("b", "echo", "{{steps.a.output}}"), agentStep("c", "echo", "{{steps.b.output}}"))
	start := func(d workflow.Definition, input string) string {
		run, err := workflow.StartRun(ctx, store, d, input)
		if err == nil {
			err = store.CreateRun(ctx, run)
		}
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}

	go sched.Run(ctx)
	go runner.Run(ctx)
	runner.Wake()

	// The blocked runs reach their approvals and stay there.
	for range *loadBlocked {
		start(blocked, "x")
	}
	runner.Wake()
	deadline := time.Now().Add(5 * time.Minute)
	for {
		waiting, err := store.ListExecutions(ctx, execution.StateWaitingForApproval)
		if err != nil {
			t.Fatal(err)
		}
		if len(waiting) == *loadBlocked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d blocked runs reached their approval", len(waiting), *loadBlocked)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Now the measured part: the active runs, all at once.
	counted.reads.Store(0)
	began := time.Now()
	var ids []string
	for i := range *loadActive {
		ids = append(ids, start(chain, "job "+string(rune('a'+i%26))))
	}
	runner.Wake()
	var took []time.Duration
	for _, id := range ids {
		for {
			run, _, err := store.GetRun(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if run.State == workflow.RunCompleted {
				took = append(took, run.UpdatedAt.Sub(run.CreatedAt))
				break
			}
			if run.State != workflow.RunRunning || time.Now().After(deadline) {
				t.Fatalf("run %s: %s %s", id, run.State, run.Error)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	all := time.Since(began)
	slices.Sort(took)
	steps := 3 * *loadActive
	t.Logf("blocked %d, active %d: all done in %s; a run took p50 %s, p99 %s; runs read in full %d (%.1f a step)",
		*loadBlocked, *loadActive, all.Round(time.Millisecond), took[len(took)/2].Round(time.Millisecond),
		took[min(len(took)-1, len(took)*99/100)].Round(time.Millisecond), counted.reads.Load(), float64(counted.reads.Load())/float64(steps))
	// The runner reads a run when something happened to it, so the work for a
	// step does not grow with the runs that are only waiting. (Before due
	// times it read every active run after any change: 35 reads a step with
	// 1,000 waiting runs.)
	if perStep := float64(counted.reads.Load()) / float64(steps); perStep > 2 {
		t.Errorf("%.1f runs read in full a step; the waiting runs are being read", perStep)
	}
}
