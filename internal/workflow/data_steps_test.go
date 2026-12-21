package workflow

import (
	"strings"
	"testing"
)

func TestDataSteps(t *testing.T) {
	steps := []Step{
		{ID: "order", Type: StepSetVariable, Name: "order", ValueType: "json",
			Value: `{"customer": {"email": "ana@example.com"}, "items": [{"name": "tea"}, {"name": "jam"}], "note": "a, b ,, c"}`},
		{ID: "email", Type: StepPick, Name: "email", Value: "{{vars.order}}", Path: "customer.email"},
		{ID: "second", Type: StepPick, Name: "second", Value: "{{vars.order}}", Path: "items.1.name"},
		{ID: "parts", Type: StepSplit, Name: "parts", Value: "{{vars.order.note}}", Separator: ","},
		{ID: "each", Type: StepForEach, Items: "{{vars.parts}}", Format: "json", As: "part", Body: []Step{
			{ID: "shout", Type: StepAgent, Agent: "a", Input: "{{vars.part}}"},
			{ID: "keep", Type: StepAppend, Name: "loud", Value: "{{steps.shout.output}}"},
		}},
		{ID: "all", Type: StepJoin, Name: "all", Value: "{{vars.loud}}", Separator: " + "},
		{ID: "lines", Type: StepSplit, Name: "lines", Value: "{{input}}"},
		{ID: "report", Type: StepAgent, Agent: "a", Input: "{{vars.email}} / {{vars.second}} / {{vars.all}} / {{vars.lines}}"},
	}
	w := newWorld(t, steps, "one\n\n two \nthree")
	if a := w.run(); a.Kind != ActionDone {
		t.Fatalf("ended %+v, trace %v", a, w.trace)
	}
	last := w.trace[len(w.trace)-1]
	want := `report: ana@example.com / jam / echo: a + echo: b + echo: c / ["one","two","three"]`
	if last != want {
		t.Errorf("got  %q\nwant %q", last, want)
	}
}

func TestDataStepsFailClearly(t *testing.T) {
	for value, want := range map[string]string{
		`not json`: "not JSON",
		`{"a": 1}`: "nothing at customer.email",
	} {
		w := newWorld(t, []Step{{ID: "p", Type: StepPick, Name: "x", Value: value, Path: "customer.email"}}, "")
		a := w.run()
		if a.Kind != ActionFail || !strings.Contains(a.Text, want) {
			t.Errorf("%s: %+v", value, a)
		}
	}
	w := newWorld(t, []Step{{ID: "j", Type: StepJoin, Name: "x", Value: "{{input}}"}}, "not a list")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, "not a JSON list") {
		t.Errorf("join: %+v", a)
	}
	for _, s := range []Step{
		{ID: "p", Type: StepPick, Name: "x", Value: "y"},
		{ID: "p", Type: StepPick, Name: "x", Value: "y", Path: "a..b"},
		{ID: "p", Type: StepSplit, Name: "Bad", Value: "y"},
		{ID: "p", Type: StepAppend, Name: "x"},
	} {
		if _, err := New("f", []Step{s}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}
