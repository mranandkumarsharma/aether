package workflow_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"aether/internal/workflow"
)

var askStep = workflow.Step{ID: "pick", Type: workflow.StepAsk, Name: "colour",
	Message: "Which colour for {{steps.first.output}}?", Options: []string{"red", "blue"}}

func TestAskWaitsForAnAnswerThatLaterStepsUse(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	id := e.start(t, "the logo", agentStep("first", "echo", "{{input}}"), askStep,
		agentStep("paint", "echo", "paint it {{vars.colour}}"))

	run, steps := e.drive(t, id)
	if run.State != workflow.RunWaiting || len(steps) != 2 || steps[1].Prompt != "Which colour for echo: the logo?" {
		t.Fatalf("run = %s, steps = %+v", run.State, steps)
	}
	// Only one of the options is accepted, and an approval is not an answer.
	if err := workflow.Answer(ctx, e.store, id, "pick", "green"); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("accepted an answer that is not an option: %v", err)
	}
	if err := workflow.Answer(ctx, e.store, id, "pick", "   "); !errors.Is(err, workflow.ErrInvalid) {
		t.Fatalf("accepted an empty answer: %v", err)
	}
	if err := workflow.Decide(ctx, e.store, id, "pick", true); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("approved a question: %v", err)
	}
	if err := workflow.Answer(ctx, e.store, id, "first", "red"); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("answered a step that asks nothing: %v", err)
	}
	if err := workflow.Answer(ctx, e.store, id, "pick", " blue "); err != nil {
		t.Fatal(err)
	}
	run, steps = e.drive(t, id)
	if run.State != workflow.RunCompleted || steps[1].Output != "blue" || steps[2].Output != "echo: paint it blue" {
		t.Fatalf("run = %s, steps = %+v", run.State, steps)
	}
	if err := workflow.Answer(ctx, e.store, id, "pick", "red"); !errors.Is(err, workflow.ErrConflict) {
		t.Fatalf("answered twice: %v", err)
	}
}

func TestAskTakesFreeTextAndSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	free := workflow.Step{ID: "why", Type: workflow.StepAsk, Name: "reason", Message: "Why?"}
	id := e.start(t, "x", free, agentStep("log", "echo", "because {{vars.reason}}"))
	if run, _ := e.drive(t, id); run.State != workflow.RunWaiting {
		t.Fatalf("run = %s", run.State)
	}
	// A new runner, as after the daemon restarts, still takes the answer.
	e.runner = e.newRunner()
	if err := workflow.Answer(ctx, e.store, id, "why", "it was\nlate"); err != nil {
		t.Fatal(err)
	}
	run, steps := e.drive(t, id)
	if run.State != workflow.RunCompleted || steps[1].Output != "echo: because it was\nlate" {
		t.Fatalf("run = %s, steps = %+v", run.State, steps)
	}
	if err := workflow.Answer(ctx, e.store, id, "why", strings.Repeat("x", 5000)); err == nil {
		t.Error("accepted a very long answer")
	}
}

func TestBadAsksAreRefused(t *testing.T) {
	for why, s := range map[string]workflow.Step{
		"no message":      {ID: "a", Type: workflow.StepAsk, Name: "x"},
		"no variable":     {ID: "a", Type: workflow.StepAsk, Message: "?"},
		"bad variable":    {ID: "a", Type: workflow.StepAsk, Message: "?", Name: "Not A Name"},
		"one option":      {ID: "a", Type: workflow.StepAsk, Message: "?", Name: "x", Options: []string{"yes"}},
		"repeated option": {ID: "a", Type: workflow.StepAsk, Message: "?", Name: "x", Options: []string{"yes", "yes"}},
		"padded option":   {ID: "a", Type: workflow.StepAsk, Message: "?", Name: "x", Options: []string{"yes ", "no"}},
		"too many":        {ID: "a", Type: workflow.StepAsk, Message: "?", Name: "x", Options: strings.Split("a b c d e f g h i j k", " ")},
		"stray field":     {ID: "a", Type: workflow.StepAsk, Message: "?", Name: "x", Value: "v"},
	} {
		if _, err := workflow.New("flow", []workflow.Step{s}); err == nil {
			t.Errorf("%s: accepted", why)
		}
	}
	// A later step may use the answer; an earlier one may not.
	use := agentStep("use", "echo", "{{vars.x}}")
	ask := workflow.Step{ID: "a", Type: workflow.StepAsk, Message: "?", Name: "x"}
	if _, err := workflow.New("flow", []workflow.Step{ask, use}); err != nil {
		t.Errorf("a later step could not use the answer: %v", err)
	}
	if _, err := workflow.New("flow", []workflow.Step{use, ask}); err == nil {
		t.Error("an earlier step used the answer")
	}
}
