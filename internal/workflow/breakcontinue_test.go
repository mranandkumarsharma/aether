package workflow

import "testing"

func TestBreakAndContinue(t *testing.T) {
	stopAt := func(id, word string, kind StepType) Step {
		return Step{ID: id, Type: StepIfElse, Condition: when("equals", "{{vars.item}}", word), Then: []Step{{ID: id + "x", Type: kind}}}
	}
	flow := []Step{
		{ID: "each", Type: StepForEach, Items: "{{input}}", Format: "lines", Body: []Step{
			stopAt("skip", "b", StepContinue),
			stopAt("end", "stop", StepBreak),
			agentStep("work", "on {{vars.item}}"),
		}},
		agentStep("after", "done"),
	}
	// b is skipped, stop ends the loop, c is never reached; the run goes on.
	check(t, flow, "a\nb\nstop\nc", "work: on a\nafter: done")
	check(t, flow, "a\nc", "work: on a\nwork: on c\nafter: done")

	// In a while, break stops it before its limit.
	loop := []Step{
		set("n", "count", "0"),
		{ID: "again", Type: StepWhile, Condition: when("not_equals", "x", "y"), MaxIterations: 50, Body: []Step{
			agentStep("tick", "tick"),
			{ID: "once", Type: StepBreak},
		}},
		agentStep("after", "done"),
	}
	check(t, loop, "x", "tick: tick\nafter: done")

	// Outside a loop they are refused when saved.
	for _, kind := range []StepType{StepBreak, StepContinue} {
		if _, err := New("f", []Step{agentStep("a", "x"), {ID: "b", Type: kind}}); err == nil {
			t.Errorf("%s outside a loop was accepted", kind)
		}
	}
}
