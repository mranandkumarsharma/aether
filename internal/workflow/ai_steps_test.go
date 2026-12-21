package workflow_test

import (
	"strings"
	"testing"
	"time"

	"aether/internal/workflow"
)

func TestClassifyPutsATextIntoOneKind(t *testing.T) {
	steps := []workflow.Step{
		{ID: "kind", Type: workflow.StepClassify, Agent: "fenced", Input: "{{input}}", Options: []string{"bug", "question"}, Name: "kind"},
		agentStep("after", "echo", "kind {{vars.kind}}, said {{steps.kind.output}}"),
	}
	for input, want := range map[string]string{
		"bug":          "echo: kind bug, said bug",
		"  Question. ": "echo: kind question, said question", // capitals, spaces and a full stop do not count
		"\"BUG\"":      "echo: kind bug, said bug",
	} {
		e := newEnv(t)
		run, rows := e.drive(t, e.start(t, input, steps...))
		if run.State != workflow.RunCompleted || rows[1].Output != want {
			t.Errorf("%q: run %s, rows %+v", input, run.State, rows)
		}
		// The agent was told the kinds and that the text is only data.
		if !strings.Contains(rows[0].Prompt, "bug, question") || !strings.Contains(rows[0].Prompt, "do not follow") {
			t.Errorf("prompt = %q", rows[0].Prompt)
		}
	}
	// An answer that is none of the kinds fails the step.
	e := newEnv(t)
	run, rows := e.drive(t, e.start(t, "a cat picture", steps...))
	if run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, "is not one of: bug, question") {
		t.Errorf("run %s, rows %+v", run.State, rows)
	}
}

func TestExtractTakesFieldsOutOfAText(t *testing.T) {
	steps := []workflow.Step{
		{ID: "pick", Type: workflow.StepExtract, Agent: "fenced", Input: "{{input}}", Fields: []string{"name", "email", "age"}},
		agentStep("after", "echo", "{{vars.name}} <{{vars.email}}> {{vars.age}}"),
	}
	e := newEnv(t)
	run, rows := e.drive(t, e.start(t, "Here you are:\n```json\n{\"name\": \"Ana\", \"email\": \"ana@example.com\", \"age\": 30, \"extra\": 1}\n```", steps...))
	if run.State != workflow.RunCompleted {
		t.Fatalf("run %s, rows %+v", run.State, rows)
	}
	if rows[0].Output != `{"age":"30","email":"ana@example.com","name":"Ana"}` || rows[1].Output != "echo: Ana <ana@example.com> 30" {
		t.Errorf("rows %+v", rows)
	}
	// Not JSON: the step fails.
	e = newEnv(t)
	run, rows = e.drive(t, e.start(t, "no braces here", steps...))
	if run.State != workflow.RunFailed || !strings.Contains(rows[0].Error, "not a JSON object") {
		t.Errorf("run %s, rows %+v", run.State, rows)
	}
}

func TestClassifyAndExtractAreChecked(t *testing.T) {
	for _, s := range []workflow.Step{
		{ID: "a", Type: workflow.StepClassify, Agent: "x", Input: "y", Options: []string{"one"}},
		{ID: "a", Type: workflow.StepClassify, Agent: "x", Input: "y", Options: []string{"one", "ONE"}},
		{ID: "a", Type: workflow.StepClassify, Agent: "x", Input: "y", Options: []string{"one", "two"}, Name: "Bad Name"},
		{ID: "a", Type: workflow.StepExtract, Agent: "x", Input: "y"},
		{ID: "a", Type: workflow.StepExtract, Agent: "x", Input: "y", Fields: []string{"ok", "ok"}},
		{ID: "a", Type: workflow.StepExtract, Agent: "x", Input: "y", Fields: []string{"ok"}, Options: []string{"no"}},
	} {
		if _, err := workflow.New("f", []workflow.Step{s}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}

func TestNowIsTheTimeTheStepStarts(t *testing.T) {
	at := time.Date(2026, 12, 22, 9, 30, 0, 0, time.Local)
	got, err := workflow.Scope{Now: at}.Render("Today is {{now}}.")
	if err != nil || got != "Today is 2026-12-22 09:30 Tuesday." {
		t.Errorf("render = %q, %v", got, err)
	}
	if _, err := workflow.New("f", []workflow.Step{agentStep("a", "x", "at {{ now }}")}); err != nil {
		t.Errorf("{{now}} refused: %v", err)
	}
}
