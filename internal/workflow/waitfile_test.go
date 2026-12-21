package workflow_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/workflow"
)

func TestWaitForAFile(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "report.pdf")
	id := e.start(t, path,
		workflow.Step{ID: "wait", Type: workflow.StepWaitFile, Path: "{{input}}", Duration: "10m"},
		agentStep("after", "echo", "got {{steps.wait.output}}"))

	run, rows := e.drive(t, id)
	if run.State != workflow.RunRunning || rows[0].State != workflow.StepSleeping {
		t.Fatalf("before the file: run %s, rows %+v", run.State, rows)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.pass(5 * time.Second)
	run, rows = e.drive(t, id)
	if run.State != workflow.RunCompleted || rows[0].Output != path || rows[1].Output != "echo: got "+path {
		t.Fatalf("after the file: run %s, rows %+v", run.State, rows)
	}

	// No file in time: the step fails.
	id = e.start(t, filepath.Join(dir, "never.pdf"), workflow.Step{ID: "wait", Type: workflow.StepWaitFile, Path: "{{input}}", Duration: "1m"})
	e.drive(t, id)
	e.pass(2 * time.Minute)
	run, rows = e.drive(t, id)
	if run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, "in time") {
		t.Errorf("timed out: run %s, rows %+v", run.State, rows)
	}
}

func TestWaitForAFileIsChecked(t *testing.T) {
	for _, s := range []workflow.Step{
		{ID: "w", Type: workflow.StepWaitFile},
		{ID: "w", Type: workflow.StepWaitFile, Path: "/a", Duration: "10s"},
		{ID: "w", Type: workflow.StepWaitFile, Path: "/a", Duration: "30d"},
	} {
		if _, err := workflow.New("f", []workflow.Step{s}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	// A relative path fails when the run gets there.
	e := newEnv(t)
	run, rows := e.drive(t, e.start(t, "notes.txt", workflow.Step{ID: "w", Type: workflow.StepWaitFile, Path: "{{input}}"}))
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, "not a full path") {
		t.Errorf("run %s %q, rows %+v", run.State, run.Error, rows)
	}
}
