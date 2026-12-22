package workflow_test

import (
	"context"
	"testing"

	"aether/internal/agent"
	"aether/internal/workflow"
)

// An agent step's prompt may carry what an earlier step read from outside, so
// its execution starts holding that text, and its calls that are not quiet ask.
func TestAnAgentStepAfterAStepThatReadFromOutsideHoldsThatText(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	// recall_runs gives past runs' text, which may have come from outside.
	past, err := agent.New("past", "", "fake:echo")
	if err != nil {
		t.Fatal(err)
	}
	past.Tools = []string{"recall_runs"}
	if err := e.store.CreateAgent(ctx, past); err != nil {
		t.Fatal(err)
	}
	recall := workflow.Step{ID: "look", Type: workflow.StepTool, Agent: "past", Tool: "recall_runs", Arguments: map[string]any{"query": "x"}}
	for name, c := range map[string]struct {
		first workflow.Step
		held  bool
	}{
		"from outside": {recall, true},
		"own files":    {toolStep("look", "read_file", map[string]any{"path": "docs/a.txt"}), false},
	} {
		t.Run(name, func(t *testing.T) {
			id := e.start(t, "x", c.first, agentStep("say", "echo", "about {{steps.look.output}}"))
			run, steps := e.drive(t, id)
			if run.State != workflow.RunCompleted || ids(steps) != "look:DONE say:DONE" {
				t.Fatalf("run = %s %s, steps = %s", run.State, run.Error, ids(steps))
			}
			x, err := e.store.GetExecution(ctx, steps[1].ExecutionID)
			if err != nil {
				t.Fatal(err)
			}
			if x.Held != c.held {
				t.Fatalf("the agent step holds text from outside: %v", x.Held)
			}
			// The tool step itself was written by a person and did not ask.
			if held, err := e.engine.Holds(ctx, steps[0].ExecutionID); err != nil || held != c.held {
				t.Fatalf("the first step holds %v, %v", held, err)
			}
		})
	}
}
