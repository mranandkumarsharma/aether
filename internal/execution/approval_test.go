package execution_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
)

// writer is an agent that proposes writing out/note.txt once.
type writer struct {
	store  *sqlite.Store
	engine *execution.Engine
	files  execution.Tools
	x      execution.Execution
	file   string
	writes *atomic.Int32
}

// counting records how often a tool actually runs.
type counting struct {
	execution.Tools
	n *atomic.Int32
}

func (c counting) Invoke(ctx context.Context, a agent.Agent, call execution.Call) (string, error) {
	c.n.Add(1)
	return c.Tools.Invoke(ctx, a, call)
}

func newWriter(t *testing.T) writer {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	out, data := filepath.Join(base, "out"), filepath.Join(base, "data")
	for _, d := range []string{out, data} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	store, err := sqlite.Open(ctx, filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	runtime, err := tools.New(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, err := agent.New("writer", "", "test:model")
	if err != nil {
		t.Fatal(err)
	}
	a.Tools, a.WritePaths = []string{"write_file"}, []string{out}
	if err := runtime.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	writes := new(atomic.Int32)
	w := writer{store: store, files: counting{runtime, writes}, file: filepath.Join(out, "note.txt"), writes: writes}
	w.engine = w.engineOn(store)
	w.x, err = w.engine.Create(ctx, a.ID, "write the note")
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (w writer) engineOn(store execution.Store) *execution.Engine {
	model := askThenAnswer(call("write_file", `{"path":"out/note.txt","content":"hello\n"}`))
	return execution.NewEngine(store, inference.Registry{"test": model}, w.files, execution.DefaultLimits())
}

func (w writer) run(t *testing.T) execution.Execution {
	t.Helper()
	if err := w.engine.Run(context.Background(), w.x.ID); err != nil {
		t.Fatal(err)
	}
	return get(t, w.store, w.x.ID)
}

func (w writer) approval(t *testing.T) execution.Approval {
	t.Helper()
	all, err := w.store.ListApprovals(context.Background(), w.x.ID)
	if err != nil || len(all) != 1 {
		t.Fatalf("approvals = %v, %v", all, err)
	}
	return all[0]
}

func (w writer) invocation(t *testing.T) execution.ToolInvocation {
	t.Helper()
	all, err := w.store.ListInvocations(context.Background(), w.x.ID)
	if err != nil || len(all) != 1 {
		t.Fatalf("invocations = %v, %v", all, err)
	}
	return all[0]
}

func (w writer) content() string {
	data, err := os.ReadFile(w.file)
	if err != nil {
		return ""
	}
	return string(data)
}

func TestNothingIsWrittenWithoutApproval(t *testing.T) {
	cases := map[string]struct {
		approve bool
		state   execution.InvocationState
		content string
		writes  int32
	}{
		"approved": {true, execution.InvocationSucceeded, "hello\n", 1},
		"denied":   {false, execution.InvocationDenied, "", 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWriter(t)
			if got := w.run(t).State; got != execution.StateWaitingForApproval {
				t.Fatalf("state = %s", got)
			}
			a := w.approval(t)
			if w.content() != "" || w.writes.Load() != 0 || !strings.Contains(a.Summary, "+hello") {
				t.Fatalf("before approval: content %q, summary %q", w.content(), a.Summary)
			}
			// A restart keeps the request pending.
			ctx := context.Background()
			if err := w.engine.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			if got := get(t, w.store, w.x.ID).State; got != execution.StateWaitingForApproval {
				t.Fatalf("after restart = %s", got)
			}

			if _, err := w.engine.Decide(ctx, a.ID, c.approve); err != nil {
				t.Fatal(err)
			}
			if _, err := w.engine.Decide(ctx, a.ID, !c.approve); !errors.Is(err, execution.ErrConflict) {
				t.Fatalf("second decision: %v", err)
			}
			if got := w.run(t).State; got != execution.StateCompleted {
				t.Fatalf("state = %s", got)
			}
			if i := w.invocation(t); i.State != c.state || w.content() != c.content || w.writes.Load() != c.writes {
				t.Fatalf("invocation = %s, content = %q, writes = %d", i.State, w.content(), w.writes.Load())
			}
			eventTypes(t, w.store, w.x.ID)
		})
	}
}

func TestApprovalIsVoidIfTheFileChanges(t *testing.T) {
	w := newWriter(t)
	w.run(t)
	if err := os.WriteFile(w.file, []byte("someone else's work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.engine.Decide(context.Background(), w.approval(t).ID, true); err != nil {
		t.Fatal(err)
	}
	w.run(t)
	if i := w.invocation(t); i.State != execution.InvocationFailed || !strings.Contains(i.Error, "changed after approval") {
		t.Fatalf("invocation = %+v", i)
	}
	if w.content() != "someone else's work" {
		t.Fatalf("content = %q", w.content())
	}
}

func TestCancelWhileWaiting(t *testing.T) {
	w := newWriter(t)
	w.run(t)
	ctx := context.Background()
	if _, err := w.engine.Cancel(ctx, w.x.ID); err != nil {
		t.Fatal(err)
	}
	if a := w.approval(t); a.State != execution.ApprovalCancelled {
		t.Fatalf("approval = %s", a.State)
	}
	if _, err := w.engine.Decide(ctx, w.approval(t).ID, true); !errors.Is(err, execution.ErrConflict) {
		t.Fatalf("decided a cancelled approval: %v", err)
	}
	if w.writes.Load() != 0 {
		t.Fatal("wrote after cancel")
	}
}

func TestWaitingDoesNotUseUpTheTimeLimit(t *testing.T) {
	w := newWriter(t)
	w.run(t)
	time.Sleep(60 * time.Millisecond)
	if _, err := w.engine.Decide(context.Background(), w.approval(t).ID, true); err != nil {
		t.Fatal(err)
	}
	if got := get(t, w.store, w.x.ID).Paused; got < 60*time.Millisecond {
		t.Fatalf("paused = %s", got)
	}
}

var errCrash = errors.New("simulated crash")

// crashStore stops accepting writes at the nth one, as if the process died.
// after reports whether that write reached the disk first.
type crashStore struct {
	*sqlite.Store
	left  *int
	after bool
}

func (s crashStore) write(do func() error) error {
	*s.left--
	switch {
	case *s.left > 0:
		return do()
	case *s.left == 0 && s.after:
		if err := do(); err != nil {
			return err
		}
	}
	return errCrash
}

func (s crashStore) Transition(ctx context.Context, t execution.Transition) (x execution.Execution, err error) {
	err = s.write(func() error { x, err = s.Store.Transition(ctx, t); return err })
	return x, err
}

func (s crashStore) UpdateInvocation(ctx context.Context, u execution.InvocationUpdate) error {
	return s.write(func() error { return s.Store.UpdateInvocation(ctx, u) })
}

// finish plays the daemon and the user after a restart until the execution
// ends: approving requests and reporting truthfully on unknown outcomes.
func (w writer) finish(t *testing.T) (reconciled bool) {
	t.Helper()
	ctx := context.Background()
	if err := w.engine.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		switch x := get(t, w.store, w.x.ID); x.State {
		case execution.StateCompleted:
			return reconciled
		case execution.StateQueued:
			w.run(t)
		case execution.StateWaitingForApproval:
			if _, err := w.engine.Decide(ctx, w.approval(t).ID, true); err != nil {
				t.Fatal(err)
			}
		case execution.StateRecoveryRequired:
			reconciled = true
			i := w.invocation(t)
			if i.State != execution.InvocationUnknown {
				t.Fatalf("recovery required with invocation %s", i.State)
			}
			if _, err := w.engine.Reconcile(ctx, i.ID, w.content() == "hello\n"); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("stuck in %s: %s", x.State, x.Error)
		}
	}
	t.Fatal("execution did not finish")
	return false
}

// Step 4 acceptance: crash at every durable boundary, before and after each
// write, and never run the side effect twice.
func TestCrashAtEveryBoundaryNeverRepeatsAWrite(t *testing.T) {
	sawReconcile := false
	for _, after := range []bool{false, true} {
		boundary := 1
		for ; boundary < 40; boundary++ {
			w := newWriter(t)
			left := boundary
			w.engine = w.engineOn(crashStore{w.store, &left, after})
			ctx := context.Background()

			// Run until the crash, approving as a user would.
			for left > 0 {
				if err := w.engine.Run(ctx, w.x.ID); err != nil && !errors.Is(err, errCrash) {
					t.Fatalf("boundary %d: %v", boundary, err)
				}
				if left <= 0 || get(t, w.store, w.x.ID).State != execution.StateWaitingForApproval {
					break
				}
				if _, err := w.engine.Decide(ctx, w.approval(t).ID, true); err != nil {
					t.Fatal(err)
				}
			}
			crashed := left <= 0

			w.engine = w.engineOn(w.store) // Restart.
			sawReconcile = w.finish(t) || sawReconcile
			if n := w.writes.Load(); n > 1 {
				t.Fatalf("boundary %d (after=%v): tool ran %d times", boundary, after, n)
			}
			// The file is written unless the crash left the call unstarted
			// but recorded as running, which the user then reports.
			if state := w.invocation(t).State; (state == execution.InvocationSucceeded) != (w.content() == "hello\n") {
				t.Fatalf("boundary %d (after=%v): invocation %s, content %q", boundary, after, state, w.content())
			}
			eventTypes(t, w.store, w.x.ID)
			if !crashed {
				break
			}
		}
		if boundary < 8 || boundary >= 40 {
			t.Fatalf("exercised %d boundaries", boundary)
		}
	}
	if !sawReconcile {
		t.Error("no crash led to an unknown outcome")
	}
}

func TestAnUnansweredApprovalEndsAsADenial(t *testing.T) {
	w := newWriter(t)
	ctx := context.Background()
	if got := w.run(t).State; got != execution.StateWaitingForApproval {
		t.Fatalf("state = %s", got)
	}
	// Not yet: it was asked for just now.
	if ended, err := w.engine.ExpireApprovals(ctx, time.Hour); err != nil || len(ended) != 0 {
		t.Fatalf("ended %v, %v", ended, err)
	}
	// Zero means wait for ever.
	if ended, _ := w.engine.ExpireApprovals(ctx, 0); len(ended) != 0 {
		t.Fatalf("ended with 0: %v", ended)
	}
	time.Sleep(5 * time.Millisecond)
	ended, err := w.engine.ExpireApprovals(ctx, time.Millisecond)
	if err != nil || len(ended) != 1 || ended[0].State != execution.ApprovalDenied {
		t.Fatalf("ended %v, %v", ended, err)
	}
	// The run goes on without the call, and nothing was written.
	if got := w.run(t).State; got != execution.StateCompleted {
		t.Fatalf("state = %s", got)
	}
	i := w.invocation(t)
	if i.State != execution.InvocationDenied || !strings.Contains(i.Error, "no one answered within") || w.content() != "" {
		t.Fatalf("invocation %s %q, content %q", i.State, i.Error, w.content())
	}
	// An answer after it ended changes nothing.
	if _, err := w.engine.Decide(ctx, ended[0].ID, true); !errors.Is(err, execution.ErrConflict) {
		t.Fatalf("late answer: %v", err)
	}
	if execution.Wait(time.Hour) != "1 hour" || execution.Wait(90*time.Minute) != "90 minutes" || execution.Wait(2*time.Hour) != "2 hours" {
		t.Error("wait words")
	}
}
