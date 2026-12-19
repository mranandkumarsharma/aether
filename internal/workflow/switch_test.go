package workflow

import (
	"strings"
	"testing"
)

// triage asks an agent for a word, then sends the run down the case for it.
func triage(ignoreCase bool) []Step {
	return []Step{
		{ID: "classify", Type: StepAgent, Agent: "a", Input: "{{input}}"},
		{ID: "route", Type: StepSwitch, Value: "{{steps.classify.output}}", IgnoreCase: ignoreCase,
			Cases: []Case{
				{Match: "echo: bug", Steps: []Step{{ID: "fix", Type: StepAgent, Agent: "a", Input: "fix it"}}},
				{Match: "echo: question", Steps: []Step{{ID: "reply", Type: StepAgent, Agent: "a", Input: "answer it"}}},
				{Match: "echo: spam"},
			},
			Else: []Step{{ID: "look", Type: StepAgent, Agent: "a", Input: "have a look"}}},
		{ID: "after", Type: StepAgent, Agent: "a", Input: "done"},
	}
}

func TestSwitchRunsTheMatchingCase(t *testing.T) {
	for input, want := range map[string]string{
		"bug":       "fix: fix it",
		"question":  "reply: answer it",
		"bug   ":    "fix: fix it", // spaces at the end do not count
		"something": "look: have a look",
		"spam":      "", // a case with no steps does nothing
	} {
		w := newWorld(t, triage(false), input)
		if a := w.run(); a.Kind != ActionDone {
			t.Fatalf("%q: ended %+v, trace %v", input, a, w.trace)
		}
		got := strings.Join(w.trace, " | ")
		if want != "" && !strings.Contains(got, want) {
			t.Errorf("%q: trace %q lacks %q", input, got, want)
		}
		if steps := len(w.trace); want == "" && steps != 2 {
			t.Errorf("%q: the empty case ran steps: %v", input, w.trace)
		}
		if !strings.HasSuffix(got, "after: done") {
			t.Errorf("%q: the run did not carry on after the switch: %q", input, got)
		}
	}
}

func TestSwitchCanIgnoreCapitals(t *testing.T) {
	w := newWorld(t, triage(false), "BUG")
	w.run()
	if !strings.Contains(strings.Join(w.trace, " | "), "look:") {
		t.Errorf("BUG matched a lower-case case without ignore_case: %v", w.trace)
	}
	w = newWorld(t, triage(true), "BUG")
	w.run()
	if !strings.Contains(strings.Join(w.trace, " | "), "fix:") {
		t.Errorf("BUG did not match with ignore_case: %v", w.trace)
	}
}

func TestSwitchStepsAreLabelledWithTheirCase(t *testing.T) {
	d, err := New("flow", triage(false))
	if err != nil {
		t.Fatal(err)
	}
	p := Compile(d)
	st := p.Initial(map[string]string{"classify": "x", "fix": "x", "reply": "x", "look": "x", "after": "x"})
	env := Env{Input: "bug", Output: func(int) (string, bool) { return "echo: bug", true }}
	a := p.Next(&st, env)
	p.Settle(&st, a.StepID, a.Position)
	a = p.Next(&st, env)
	if a.StepID != "fix" || a.Label != `route = "echo: bug"` {
		t.Errorf("got %s labelled %q", a.StepID, a.Label)
	}
}

func TestBadSwitchesAreRefused(t *testing.T) {
	agent := Step{ID: "x", Type: StepAgent, Agent: "a", Input: "hi"}
	many := make([]Case, maxCases+1)
	for i := range many {
		many[i] = Case{Match: strings.Repeat("m", i+1)}
	}
	for why, s := range map[string]Step{
		"no value":       {ID: "s", Type: StepSwitch, Cases: []Case{{Match: "a"}}},
		"no cases":       {ID: "s", Type: StepSwitch, Value: "{{input}}"},
		"repeated match": {ID: "s", Type: StepSwitch, Value: "{{input}}", Cases: []Case{{Match: "a"}, {Match: " a "}}},
		"same ignoring capitals": {ID: "s", Type: StepSwitch, Value: "{{input}}", IgnoreCase: true,
			Cases: []Case{{Match: "Yes"}, {Match: "yes"}}},
		"too many cases": {ID: "s", Type: StepSwitch, Value: "{{input}}", Cases: many},
		"long match":     {ID: "s", Type: StepSwitch, Value: "{{input}}", Cases: []Case{{Match: strings.Repeat("x", maxMatch+1)}}},
		"unknown answer": {ID: "s", Type: StepSwitch, Value: "{{steps.nope.output}}", Cases: []Case{{Match: "a"}}},
		"stray field":    {ID: "s", Type: StepSwitch, Value: "{{input}}", Cases: []Case{{Match: "a"}}, Body: []Step{agent}},
		"repeated id inside": {ID: "s", Type: StepSwitch, Value: "{{input}}", Cases: []Case{
			{Match: "a", Steps: []Step{agent}}, {Match: "b", Steps: []Step{agent}}}},
	} {
		if _, err := New("flow", []Step{s}); err == nil {
			t.Errorf("%s: accepted", why)
		}
	}
}

func TestSwitchCasesSeeEarlierAnswersAndTheirOwnSteps(t *testing.T) {
	steps := triage(false)
	// A step after the switch may use an answer from inside a case.
	steps = append(steps, Step{ID: "report", Type: StepAgent, Agent: "a", Input: "fixed: {{steps.fix.output}}"})
	if _, err := New("flow", steps); err != nil {
		t.Errorf("a later step could not use an answer from a case: %v", err)
	}
	if !strings.Contains(strings.Join(stepIDs(steps), ","), "fix") {
		t.Error("walk does not reach the steps of a case")
	}
}

// stepIDs lists every step, inside blocks too.
func stepIDs(steps []Step) []string {
	var out []string
	walk(steps, func(s *Step) { out = append(out, s.ID) })
	return out
}
