package workflow_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"aether/internal/workflow"
)

// drop puts a file in a folder, as if written a minute ago, so that it has settled.
func drop(t *testing.T, folder, name string) {
	t.Helper()
	path := filepath.Join(folder, name)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func watching(folder, pattern string, on bool) []workflow.Trigger {
	return []workflow.Trigger{{ID: "inbox", Type: workflow.TriggerFolder, Folder: folder, Pattern: pattern, Enabled: on}}
}

// inputs lists the inputs of every run, sorted.
func (e *env) inputs(t *testing.T) []string {
	var out []string
	for _, r := range e.runs(t) {
		out = append(out, r.Input)
	}
	slices.Sort(out)
	return out
}

func (e *env) look(t *testing.T) {
	t.Helper()
	e.pass(10 * time.Second)
	if err := e.runner.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestFolderTriggerStartsARunForEachNewFile(t *testing.T) {
	e := newEnv(t)
	folder := t.TempDir()
	drop(t, folder, "old.pdf")
	step := agentStep("a", "echo", "{{input}}")
	e.put(t, watching(folder, "*.pdf", true), step)

	// What is there when it starts watching is left alone.
	e.look(t)
	if got := e.inputs(t); len(got) != 0 {
		t.Fatalf("started for files already there: %v", got)
	}
	// New files that match start one run each, with the path as input. Hidden,
	// partial, and other files, and folders, do not.
	drop(t, folder, "new.pdf")
	drop(t, folder, "LOUD.PDF")
	drop(t, folder, "notes.txt")
	drop(t, folder, ".hidden.pdf")
	drop(t, folder, "half.pdf.crdownload")
	if err := os.Mkdir(filepath.Join(folder, "sub.pdf"), 0o700); err != nil {
		t.Fatal(err)
	}
	e.look(t)
	want := []string{filepath.Join(folder, "LOUD.PDF"), filepath.Join(folder, "new.pdf")}
	if got := e.inputs(t); !slices.Equal(got, want) {
		t.Fatalf("inputs = %v, want %v", got, want)
	}
	for _, r := range e.runs(t) {
		if r.TriggerID != "inbox" {
			t.Errorf("run names trigger %q", r.TriggerID)
		}
	}
	// Looking again starts nothing more.
	e.look(t)
	if got := e.inputs(t); len(got) != 2 {
		t.Fatalf("looking again started more: %v", got)
	}
	// A file still being written waits until it has settled.
	if err := os.WriteFile(filepath.Join(folder, "fresh.pdf"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.look(t)
	if got := e.inputs(t); len(got) != 2 {
		t.Fatalf("a file being written started a run: %v", got)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(folder, "fresh.pdf"), old, old); err != nil {
		t.Fatal(err)
	}
	e.look(t)
	if got := e.inputs(t); len(got) != 3 {
		t.Fatalf("a settled file did not start a run: %v", got)
	}
	// A file that goes away and comes back is new again.
	if err := os.Remove(filepath.Join(folder, "new.pdf")); err != nil {
		t.Fatal(err)
	}
	e.look(t)
	drop(t, folder, "new.pdf")
	e.look(t)
	if got := e.inputs(t); len(got) != 4 {
		t.Fatalf("a file that came back did not start a run: %v", got)
	}
}

func TestFolderTriggerRulesOfOperation(t *testing.T) {
	e := newEnv(t)
	folder := t.TempDir()
	step := agentStep("a", "echo", "{{input}}")
	e.put(t, watching(folder, "", true), step)
	e.look(t)

	// A crowd of new files starts a few runs at each look, until all have one.
	for i := range 7 {
		drop(t, folder, string(rune('a'+i))+".txt")
	}
	e.look(t)
	if got := e.inputs(t); len(got) != 5 {
		t.Fatalf("first look started %d runs", len(got))
	}
	e.look(t)
	if got := e.inputs(t); len(got) != 7 {
		t.Fatalf("second look left %d runs", len(got))
	}
	// Files that arrive while Aether is off are picked up when it starts again.
	drop(t, folder, "while-off.txt")
	e.runner = e.newRunner()
	e.look(t)
	if got := e.inputs(t); len(got) != 8 {
		t.Fatalf("a file that came while off was missed: %d runs", len(got))
	}
	// Switched off, it starts nothing; switched on again, what is there then is
	// left alone.
	e.put(t, watching(folder, "", false), step)
	drop(t, folder, "during.txt")
	e.look(t)
	e.put(t, watching(folder, "", true), step)
	e.look(t)
	drop(t, folder, "after.txt")
	e.look(t)
	got := e.inputs(t)
	if len(got) != 9 || !slices.Contains(got, filepath.Join(folder, "after.txt")) {
		t.Fatalf("after switching back on: %v", got)
	}
	// A folder it cannot look in is noted once, not at every look.
	e.put(t, watching(filepath.Join(folder, "missing"), "", true), step)
	for range 3 {
		e.look(t)
	}
	events, err := e.store.TimerLog(context.Background(), workflow.TimerKey("timed", "inbox"), 50)
	if err != nil {
		t.Fatal(err)
	}
	problems := 0
	for _, ev := range events {
		if strings.Contains(ev.Detail, "could not look in the folder") {
			problems++
		}
	}
	if problems != 1 {
		t.Errorf("the missing folder was noted %d times: %+v", problems, events)
	}
}

func TestBadFolderTriggersAreRefused(t *testing.T) {
	step := agentStep("a", "echo", "{{input}}")
	for why, tr := range map[string]workflow.Trigger{
		"relative":     {ID: "f", Type: workflow.TriggerFolder, Folder: "Downloads"},
		"not clean":    {ID: "f", Type: workflow.TriggerFolder, Folder: "/Users/x/../y"},
		"bad pattern":  {ID: "f", Type: workflow.TriggerFolder, Folder: "/tmp", Pattern: "[a"},
		"with a timer": {ID: "f", Type: workflow.TriggerFolder, Folder: "/tmp", Every: "1h"},
		"with input":   {ID: "f", Type: workflow.TriggerFolder, Folder: "/tmp", Input: "x"},
		"no folder":    {ID: "f", Type: workflow.TriggerFolder},
		"timer folder": {ID: "f", Type: workflow.TriggerTimer, Every: "1h", Folder: "/tmp"},
	} {
		if _, err := workflow.New("flow", []workflow.Step{step}, tr); err == nil {
			t.Errorf("%s: accepted", why)
		}
	}
	if _, err := workflow.New("flow", []workflow.Step{step},
		workflow.Trigger{ID: "f", Type: workflow.TriggerFolder, Folder: "/Users/x/Drop Box", Pattern: "*.pdf"}); err != nil {
		t.Errorf("a good folder trigger was refused: %v", err)
	}
}

func TestWebhookStartsOneRunAtATime(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	hook := workflow.Trigger{ID: "hook1", Type: workflow.TriggerWebhook, Enabled: true}
	d := e.put(t, []workflow.Trigger{hook}, agentStep("a", "echo", "{{input}}"))

	run, err := workflow.StartFromHook(ctx, e.store, d, hook, "", e.now)
	if err != nil || run.Input != "webhook call" || run.TriggerID != "hook1" {
		t.Fatalf("run = %+v, %v", run, err)
	}
	if _, err := workflow.StartFromHook(ctx, e.store, d, hook, "again", e.now); !isBusy(err) {
		t.Fatalf("a second call while busy: %v", err)
	}
	e.drive(t, run.ID)
	next, err := workflow.StartFromHook(ctx, e.store, d, hook, "again", e.now)
	if err != nil || next.Input != "again" {
		t.Fatalf("after the first finished: %+v, %v", next, err)
	}
}

func isBusy(err error) bool { return errors.Is(err, workflow.ErrBusy) }
