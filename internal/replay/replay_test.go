package replay_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/replay"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
)

// openSQLite opens a replay's database, as the daemon does.
func openSQLite(ctx context.Context, path string) (replay.Store, error) {
	return sqlite.Open(ctx, path)
}

// live is a real engine on a real database, with the real tools, for runs to
// record.
type live struct {
	store   *sqlite.Store
	engine  *execution.Engine
	runtime *tools.Runtime
	dir     string
}

func newLive(t *testing.T) *live {
	t.Helper()
	ctx := context.Background()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(base, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runtime, err := tools.New(filepath.Join(base, "home"), nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "work")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	limits := execution.Limits{MaxDuration: time.Minute, MaxModelCall: 10, MaxToolCalls: 10}
	return &live{store: store, runtime: runtime, dir: dir,
		engine: execution.NewEngine(store, inference.Registry{"fake": fake.Provider{}}, runtime, limits)}
}

// run makes an agent with a model and tools, runs input to its end, and
// answers any approval with approve.
func (l *live) run(t *testing.T, model, input string, approve bool, toolNames ...string) string {
	t.Helper()
	ctx := context.Background()
	a, err := agent.New("worker", "Be brief.", model)
	if err != nil {
		t.Fatal(err)
	}
	a.Tools, a.AllowedPaths, a.WritePaths = toolNames, []string{l.dir}, []string{l.dir}
	if err := l.store.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	x, err := l.engine.Create(ctx, a.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		x, _ = l.store.GetExecution(ctx, x.ID)
		if x.State.Terminal() {
			return x.ID
		}
		if x.State == execution.StateWaitingForApproval {
			invs, _ := l.store.ListInvocations(ctx, x.ID)
			for _, inv := range invs {
				if ap, found, _ := l.store.ApprovalFor(ctx, inv.ID); found && ap.State == execution.ApprovalPending {
					if _, err := l.engine.Decide(ctx, ap.ID, approve); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if err := l.engine.Run(ctx, x.ID); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("the run did not end: %s", x.State)
	return ""
}

func (l *live) capture(t *testing.T, id string) replay.Case {
	t.Helper()
	c, err := replay.Capture(context.Background(), l.store, l.runtime, id)
	if err != nil {
		t.Fatal(err)
	}
	// A case is a file: it must survive being written and read.
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var back replay.Case
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	return back
}

func TestARunReplaysTheSameWithoutTouchingAnything(t *testing.T) {
	l := newLive(t)
	note := filepath.Join(l.dir, "note.txt")
	if err := os.WriteFile(note, []byte("buy milk"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": "work/note.txt"})
	c := l.capture(t, l.run(t, "fake:call-read_file", string(args), true, "read_file"))
	if c.Result.State != "COMPLETED" || len(c.Turns) != 2 || len(c.Turns[0].Calls) != 1 || !strings.Contains(c.Turns[0].Calls[0].Output, "buy milk") {
		t.Fatalf("case = %+v", c)
	}
	// The file is gone: a replay that read it would fail.
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}
	out, err := replay.Run(context.Background(), c, replay.Options{Open: openSQLite})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Same || out.Answers != 2 || len(out.Calls) != 1 || !strings.Contains(out.Result.Output, "buy milk") {
		t.Fatalf("replay = %+v", out)
	}
}

func TestApprovalsReplayAsTheyWereAnswered(t *testing.T) {
	for _, approve := range []bool{true, false} {
		l := newLive(t)
		target := filepath.Join(l.dir, "out.txt")
		args, _ := json.Marshal(map[string]string{"path": "work/out.txt", "content": "hello"})
		c := l.capture(t, l.run(t, "fake:call-write_file", string(args), approve, "write_file"))
		if err := os.Remove(target); err != nil && approve {
			t.Fatal(err)
		}
		out, err := replay.Run(context.Background(), c, replay.Options{Open: openSQLite})
		if err != nil {
			t.Fatal(err)
		}
		if !out.Same {
			t.Fatalf("approve=%v: %v", approve, out.Differences)
		}
		if _, err := os.Stat(target); err == nil {
			t.Fatalf("approve=%v: the replay wrote the file", approve)
		}
	}
}

func TestAReplayThatDiffersSaysHow(t *testing.T) {
	l := newLive(t)
	c := l.capture(t, l.run(t, "fake:echo", "hello", true))
	changed := c
	changed.Result.Output = "something else"
	out, err := replay.Run(context.Background(), changed, replay.Options{Open: openSQLite})
	if err != nil {
		t.Fatal(err)
	}
	if out.Same || len(out.Differences) != 1 || !strings.Contains(out.Differences[0], `answered "echo: hello"`) {
		t.Fatalf("differences = %v", out.Differences)
	}
	// A run that asks the model more than was recorded fails, and says so.
	short := c
	short.Turns = nil
	out, err = replay.Run(context.Background(), short, replay.Options{Open: openSQLite})
	if err != nil {
		t.Fatal(err)
	}
	if out.Same || out.Result.State != "FAILED" || !strings.Contains(out.Result.Error, "after its 0 recorded answers") {
		t.Fatalf("short = %+v", out)
	}
}

func TestWhatIfAnotherModel(t *testing.T) {
	l := newLive(t)
	note := filepath.Join(l.dir, "note.txt")
	os.WriteFile(note, []byte("buy milk"), 0o600)
	args, _ := json.Marshal(map[string]string{"path": "work/note.txt"})
	c := l.capture(t, l.run(t, "fake:call-read_file", string(args), true, "read_file"))
	// Another model, with the recorded tool results: here it makes no call.
	out, err := replay.Run(context.Background(), c, replay.Options{Open: openSQLite, Model: "fake:echo", Providers: inference.Registry{"fake": fake.Provider{}}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result.State != "COMPLETED" || len(out.Calls) != 0 || out.Answers != 1 || out.Result.Output != "echo: "+string(args) {
		t.Fatalf("what if = %+v", out)
	}
	// Calls the recorded run never made are refused, not run.
	other, _ := json.Marshal(map[string]string{"path": "work/secret.txt"})
	c.Input = string(other)
	out, err = replay.Run(context.Background(), c, replay.Options{Open: openSQLite, Model: "fake:call-read_file", Providers: inference.Registry{"fake": fake.Provider{}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Calls) != 1 || out.Calls[0].State != "FAILED" || !strings.Contains(out.Calls[0].Error, "no such call") {
		t.Fatalf("an unrecorded call = %+v", out.Calls)
	}
}

func TestOnlyAFinishedRunIsACase(t *testing.T) {
	l := newLive(t)
	ctx := context.Background()
	a, _ := agent.New("idle", "", "fake:echo")
	l.store.CreateAgent(ctx, a)
	x, _ := l.engine.Create(ctx, a.ID, "x")
	if _, err := replay.Capture(ctx, l.store, l.runtime, x.ID); err != replay.ErrNotFinished {
		t.Fatalf("err = %v", err)
	}
}

// A tool that runs by itself asks while a run holds text from outside. A call
// a person refused then must be refused in the replay too, not run.
func TestACallRefusedOnlyBecauseOfOutsideTextReplays(t *testing.T) {
	l := newLive(t)
	c := l.capture(t, l.run(t, "fake:call-write_file", `{"path":"work/out.txt","content":"hi"}`, false, "write_file"))
	// As recorded for a tool that needs no approval of its own.
	c.Tools[0].NeedsApproval, c.Tools[0].ReadOnly = false, true
	out, err := replay.Run(context.Background(), c, replay.Options{Open: openSQLite})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Same {
		t.Errorf("differences: %v", out.Differences)
	}
}
