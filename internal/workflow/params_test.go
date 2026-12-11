package workflow_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"aether/internal/workflow"
)

// saveWith stores a workflow that declares params.
func (e *env) saveWith(t *testing.T, name string, params []string, steps ...workflow.Step) workflow.Definition {
	t.Helper()
	d, err := workflow.NewWithParams(name, params, steps)
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.store.PutWorkflow(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return d
}

func setVar(id, name, value string) workflow.Step {
	return workflow.Step{ID: id, Type: workflow.StepSetVariable, Name: name, Value: value}
}

func TestVariablesGoIntoAWorkflowAndComeBack(t *testing.T) {
	e := newEnv(t)
	e.saveWith(t, "greet", []string{"who", "mood"}, setVar("make", "greeting", "hello {{vars.who}}{{vars.mood}}"))
	call := inside("sub", "greet", "x")
	call.With = map[string]string{"who": "{{input}}"}
	call.Returns = []string{"greeting"}
	parent := e.save(t, "parent", call, agentStep("say", "echo", "{{vars.greeting}}"))
	run, steps := e.drive(t, e.begin(t, parent, "Ann"))
	// mood was not given, so it is empty.
	if run.State != workflow.RunCompleted || ids(steps) != "sub:DONE say:DONE" || steps[1].Output != "echo: hello Ann" {
		t.Fatalf("run = %s %q, steps = %s %q", run.State, run.Error, ids(steps), steps[len(steps)-1].Output)
	}
}

func TestParamsAreEmptyWhenARunStartsByHand(t *testing.T) {
	e := newEnv(t)
	d := e.saveWith(t, "greet", []string{"who"}, agentStep("say", "echo", "hi {{vars.who}}!"))
	run, steps := e.drive(t, e.begin(t, d, "x"))
	if run.State != workflow.RunCompleted || steps[0].Output != "echo: hi !" {
		t.Fatalf("run = %s %q, output %q", run.State, run.Error, steps[0].Output)
	}
}

func TestVariablesAreCheckedWhenSaving(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.saveWith(t, "greet", []string{"who"}, setVar("make", "greeting", "hi"))
	withStep := func(with map[string]string, returns ...string) workflow.Definition {
		s := inside("sub", "greet", "x")
		s.With, s.Returns = with, returns
		d, err := workflow.New("caller", []workflow.Step{s})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if err := workflow.CheckWorkflows(ctx, e.store, withStep(map[string]string{"who": "Ann"}, "greeting", "who")); err != nil {
		t.Fatalf("a good call: %v", err)
	}
	for name, d := range map[string]workflow.Definition{
		"a param it lacks":     withStep(map[string]string{"nobody": "x"}),
		"a variable never set": withStep(nil, "missing"),
		"one of two never set": withStep(map[string]string{"who": "x"}, "greeting", "missing"),
	} {
		if err := workflow.CheckWorkflows(ctx, e.store, d); !errors.Is(err, workflow.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestVariablesOfAStepAreChecked(t *testing.T) {
	step := func(mod func(*workflow.Step)) workflow.Step {
		s := inside("sub", "other", "x")
		mod(&s)
		return s
	}
	for name, s := range map[string]workflow.Step{
		"a bad name given":   step(func(s *workflow.Step) { s.With = map[string]string{"Bad Name": "x"} }),
		"a value from later": step(func(s *workflow.Step) { s.With = map[string]string{"a": "{{vars.later}}"} }),
		"a bad name back":    step(func(s *workflow.Step) { s.Returns = []string{"Bad Name"} }),
		"a name back twice":  step(func(s *workflow.Step) { s.Returns = []string{"a", "a"} }),
		"too many given": step(func(s *workflow.Step) {
			s.With = map[string]string{}
			for _, n := range "abcdefghijklmnopq" {
				s.With[string(n)] = "x"
			}
		}),
	} {
		if _, err := workflow.New("flow", []workflow.Step{s}); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	// What comes back may be used by later steps, and not before.
	back := inside("sub", "other", "x")
	back.Returns = []string{"got"}
	if _, err := workflow.New("flow", []workflow.Step{back, agentStep("use", "echo", "{{vars.got}}")}); err != nil {
		t.Errorf("using a returned variable: %v", err)
	}
	if _, err := workflow.New("flow", []workflow.Step{agentStep("use", "echo", "{{vars.got}}"), back}); err == nil {
		t.Error("used a returned variable before it came back")
	}
	// A step may use its own workflow's params, and only those.
	use := agentStep("use", "echo", "{{vars.who}}")
	if _, err := workflow.NewWithParams("flow", []string{"who"}, []workflow.Step{use}); err != nil {
		t.Errorf("using a param: %v", err)
	}
	if _, err := workflow.New("flow", []workflow.Step{use}); err == nil {
		t.Error("used a param that is not declared")
	}
	for name, params := range map[string][]string{
		"a bad name": {"Bad Name"}, "a repeat": {"a", "a"}, "too many": strings.Split("abcdefghijklmnopq", ""),
	} {
		if _, err := workflow.NewWithParams("flow", params, []workflow.Step{use}); err == nil {
			t.Errorf("params with %s were accepted", name)
		}
	}
}

func TestChangedChildFailsTheStepAtRunTime(t *testing.T) {
	e := newEnv(t)
	call := inside("sub", "greet", "x")
	call.With = map[string]string{"who": "Ann"}
	call.Returns = []string{"greeting"}
	e.saveWith(t, "greet", []string{"who"}, setVar("make", "greeting", "hi"))
	parent := e.save(t, "parent", call)

	// The child no longer has the param the parent gives.
	e.saveWith(t, "greet", nil, setVar("make", "greeting", "hi"))
	run, _ := e.drive(t, e.begin(t, parent, "x"))
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, `no param "who"`) {
		t.Fatalf("run = %s %q", run.State, run.Error)
	}

	// The child sets the variable only on a branch that is not taken.
	branch := workflow.Step{ID: "maybe", Type: workflow.StepIfElse,
		Condition: &workflow.Condition{All: []workflow.Comparison{{Left: "a", Op: "equals", Right: "b"}}},
		Then:      []workflow.Step{setVar("make", "greeting", "hi")}}
	e.saveWith(t, "greet", []string{"who"}, branch)
	run, steps := e.drive(t, e.begin(t, parent, "x"))
	if run.State != workflow.RunFailed || !strings.Contains(run.Error, `did not set "greeting"`) || ids(steps) != "sub:FAILED" {
		t.Fatalf("run = %s %q, steps = %s", run.State, run.Error, ids(steps))
	}
}

func TestParamsAreStoredAndMakeANewVersion(t *testing.T) {
	e := newEnv(t)
	first := e.saveWith(t, "greet", []string{"who"}, setVar("make", "g", "hi"))
	same := e.saveWith(t, "greet", []string{"who"}, setVar("make", "g", "hi"))
	more := e.saveWith(t, "greet", []string{"who", "mood"}, setVar("make", "g", "hi"))
	if same.ID != first.ID || more.Version != 2 || len(more.Params) != 2 {
		t.Fatalf("first %s v%d, same %s, more %s v%d %v", first.ID, first.Version, same.ID, more.ID, more.Version, more.Params)
	}
	got, err := e.store.GetWorkflow(context.Background(), more.ID)
	if err != nil || strings.Join(got.Params, ",") != "who,mood" {
		t.Fatalf("stored params = %v, %v", got.Params, err)
	}
}
