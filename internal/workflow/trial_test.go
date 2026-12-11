package workflow_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"aether/internal/workflow"
)

func TestTrialFillsInTextFromTheSample(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sample := workflow.Sample{
		Input:   "hello",
		Outputs: map[string]string{"first": "one"},
		Vars:    map[string]string{"who": "Ann", "box": `{"size": 3}`},
	}
	say := agentStep("say", "echo", "{{input}} / {{steps.first.output}} / {{vars.who}} / {{vars.box.size}}")
	got, err := workflow.TrialOf(ctx, e.store, say, sample)
	if err != nil || got.Text != "hello / one / Ann / 3" || got.Tool != "" || got.AgentID == "" {
		t.Fatalf("agent trial = %+v, %v", got, err)
	}
	read := toolStep("read", "read_file", map[string]any{"path": "docs/{{vars.who}}.txt"})
	got, err = workflow.TrialOf(ctx, e.store, read, sample)
	if err != nil || got.Tool != "read_file" || got.Text != `{"path":"docs/Ann.txt"}` {
		t.Fatalf("tool trial = %+v, %v", got, err)
	}
}

func TestTrialSaysWhatIsWrong(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for name, c := range map[string]struct {
		step   workflow.Step
		sample workflow.Sample
		want   string
	}{
		"a value the sample lacks": {agentStep("a", "echo", "{{vars.nope}}"), workflow.Sample{Input: "x"}, "nope"},
		"an answer it lacks":       {agentStep("a", "echo", "{{steps.x.output}}"), workflow.Sample{Input: "x"}, `"x"`},
		"no such agent":            {agentStep("a", "ghost", "hi"), workflow.Sample{}, "ghost"},
		"not a step with a model":  {workflow.Step{ID: "s", Type: workflow.StepSleepFor, Duration: "1m"}, workflow.Sample{}, "only an agent or tool"},
		"a tool the agent lacks":   {toolStep("t", "run_command", nil), workflow.Sample{}, "run_command"},
		"a bad variable name":      {agentStep("a", "echo", "hi"), workflow.Sample{Vars: map[string]string{"Bad Name": "x"}}, "variable name"},
		"too large":                {agentStep("a", "echo", "hi"), workflow.Sample{Vars: map[string]string{"big": strings.Repeat("x", 70<<10)}}, "longer than"},
	} {
		_, err := workflow.TrialOf(ctx, e.store, c.step, c.sample)
		if !errors.Is(err, workflow.ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want it to mention %q", name, err, c.want)
		}
	}
}
