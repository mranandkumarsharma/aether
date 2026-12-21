package workflow

import (
	"strings"
	"testing"
)

func TestUndoRunsTheLatestFirstThenTheRunFails(t *testing.T) {
	flow := []Step{
		{ID: "draft", Type: StepAgent, Agent: "a", Input: "make a draft", Undo: []Step{agentStep("unmake", "delete the draft")}},
		{ID: "book", Type: StepAgent, Agent: "a", Input: "book a room", Undo: []Step{agentStep("unbook", "cancel the room")}},
		agentStep("send", "send it"),
	}
	check(t, flow, "x", "draft: make a draft\nbook: book a room\nsend: send it\nunbook: cancel the room\nunmake: delete the draft\nFAIL step send: no",
		failsAlways(map[string]string{"send": "no"}))

	// A step that never finished is not undone.
	check(t, flow, "x", "draft: make a draft\nbook: book a room\nunmake: delete the draft\nFAIL step book: no",
		failsAlways(map[string]string{"book": "no"}))

	// A run that succeeds undoes nothing.
	check(t, flow, "x", "draft: make a draft\nbook: book a room\nsend: send it")

	// An undo step that fails is said too, and stops the undoing.
	w := newWorld(t, flow, "x")
	failsAlways(map[string]string{"send": "no", "unbook": "busy"})(w)
	a := w.run()
	if a.Kind != ActionFail || !strings.Contains(a.Text, "step send: no; then undoing, step unbook: busy") {
		t.Errorf("undo failing: %+v, trace %v", a, w.trace)
	}

	// Only agent, tool and workflow steps may have undo steps.
	if _, err := New("f", []Step{{ID: "s", Type: StepSetVariable, Name: "v", Value: "1", Undo: []Step{agentStep("u", "x")}}}); err == nil {
		t.Error("undo on a set_variable was accepted")
	}
}

// The agents of undo steps are found when a run starts, like any other's.
func TestUndoStepsHaveTheirAgents(t *testing.T) {
	d, err := New("f", []Step{{ID: "a", Type: StepAgent, Agent: "x", Input: "y", Undo: []Step{agentStep("u", "z")}}})
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	walk(d.Steps, func(s *Step) { seen = append(seen, s.ID) })
	if strings.Join(seen, ",") != "a,u" {
		t.Errorf("walked %v", seen)
	}
}
