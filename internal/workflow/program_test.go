package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// world stands in for everything outside the engine. It answers agent steps,
// and records what the run did.
type world struct {
	t     *testing.T
	p     *Program
	st    State
	input string
	now   time.Time
	rows  map[int]string
	trace []string
	// failing returns why an agent step fails on its nth pass, or "".
	failing func(stepID string, pass int) string
	answer  func(stepID, input string, pass int) string
	passes  map[string]int
	// reload makes the run stop and start again from saved state each time it
	// waits, as a restarted daemon would.
	reload bool
}

func newWorld(t *testing.T, steps []Step, input string) *world {
	t.Helper()
	d, err := New("flow", steps)
	if err != nil {
		t.Fatal(err)
	}
	agents := map[string]string{}
	walk(d.Steps, func(s *Step) {
		if s.Type == StepAgent || s.Type == StepTool {
			agents[s.ID] = "agent_" + s.Agent
		}
	})
	p := Compile(d)
	return &world{
		t: t, p: p, st: p.Initial(agents), input: input, rows: map[int]string{}, passes: map[string]int{},
		now:     time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC),
		failing: func(string, int) string { return "" },
		answer:  func(_, input string, _ int) string { return "echo: " + input },
	}
}

// failsAlways makes the named agent steps fail with the given reasons.
func failsAlways(reasons map[string]string) func(*world) {
	return func(w *world) { w.failing = func(id string, _ int) string { return reasons[id] } }
}

func (w *world) env() Env {
	return Env{Input: w.input, Now: w.now, Output: func(i int) (string, bool) { s, ok := w.rows[i]; return s, ok }}
}

// run carries the run to its end, and returns how it ended.
func (w *world) run() Action {
	for range 5000 {
		if w.reload {
			data, err := json.Marshal(w.st)
			if err != nil {
				w.t.Fatal(err)
			}
			w.st = State{}
			if err := json.Unmarshal(data, &w.st); err != nil {
				w.t.Fatal(err)
			}
		}
		a := w.p.Next(&w.st, w.env())
		switch a.Kind {
		case ActionDone, ActionFail:
			if a.Kind == ActionFail {
				w.trace = append(w.trace, "FAIL "+a.Text)
			}
			return a
		case ActionAgent:
			w.passes[a.StepID]++
			w.trace = append(w.trace, a.StepID+": "+a.Text)
			if why := w.failing(a.StepID, w.passes[a.StepID]); why != "" {
				if stop, unhandled := w.p.Fail(&w.st, a.StepID, why); unhandled {
					w.trace = append(w.trace, "FAIL "+stop.Text)
					return stop
				}
				continue
			}
			w.rows[a.Position] = w.answer(a.StepID, a.Text, w.passes[a.StepID])
			w.p.Settle(&w.st, a.StepID, a.Position)
		case ActionTool:
			w.passes[a.StepID]++
			w.trace = append(w.trace, a.StepID+" "+a.Tool+" "+a.Text)
			if why := w.failing(a.StepID, w.passes[a.StepID]); why != "" {
				if stop, unhandled := w.p.Fail(&w.st, a.StepID, why); unhandled {
					w.trace = append(w.trace, "FAIL "+stop.Text)
					return stop
				}
				continue
			}
			w.rows[a.Position] = "result " + a.Text
			w.p.Settle(&w.st, a.StepID, a.Position)
		case ActionApproval:
			w.trace = append(w.trace, a.StepID+"? "+a.Text)
			w.p.Settle(&w.st, a.StepID, a.Position)
		case ActionSleep:
			w.trace = append(w.trace, fmt.Sprintf("%s sleeps %s", a.StepID, a.Until.Sub(w.now)))
			w.now = a.Until
			w.p.Settle(&w.st, a.StepID, a.Position)
		}
	}
	w.t.Fatal("the run never ended")
	return Action{}
}

func (w *world) got() string { return strings.Join(w.trace, "\n") }

func agentStep(id, input string) Step {
	return Step{ID: id, Type: StepAgent, Agent: "echo", Input: input}
}

func set(id, name, value string) Step {
	return Step{ID: id, Type: StepSetVariable, Name: name, Value: value}
}

func when(op, left, right string) *Condition {
	return &Condition{All: []Comparison{{Left: left, Op: op, Right: right}}}
}

// check compares a run with what it should have done, both uninterrupted and
// when stopped and restarted from saved state at every wait.
func check(t *testing.T, steps []Step, input, want string, setup ...func(*world)) {
	t.Helper()
	for _, reload := range []bool{false, true} {
		w := newWorld(t, steps, input)
		w.reload = reload
		for _, f := range setup {
			f(w)
		}
		w.run()
		if w.got() != want {
			t.Fatalf("with restarts %v, the run did this:\n%s\nwant:\n%s", reload, w.got(), want)
		}
	}
}

func TestIfElse(t *testing.T) {
	flow := []Step{
		set("s", "mood", "{{input}}"),
		{ID: "pick", Type: StepIfElse, Condition: when("contains", "{{vars.mood}}", "good"),
			Then: []Step{agentStep("cheer", "yay {{vars.mood}}")},
			Else: []Step{agentStep("console", "oh {{vars.mood}}")}},
		agentStep("after", "done"),
	}
	check(t, flow, "good day", "cheer: yay good day\nafter: done")
	check(t, flow, "bad day", "console: oh bad day\nafter: done")

	// A branch left empty does nothing.
	only := []Step{{ID: "pick", Type: StepIfElse, Condition: when("equals", "{{input}}", "go"), Then: []Step{agentStep("a", "x")}}, agentStep("b", "y")}
	check(t, only, "stay", "b: y")
}

func TestConditions(t *testing.T) {
	all := &Condition{All: []Comparison{{Left: "{{input}}", Op: "starts_with", Right: "a"}, {Left: "{{input}}", Op: "ends_with", Right: "z"}}}
	either := &Condition{Any: []Comparison{{Left: "{{input}}", Op: "equals", Right: "q"}, {Left: "{{input}}", Op: "equals", Right: "r"}}}
	for _, c := range []struct {
		cond  *Condition
		input string
		holds bool
	}{
		{all, "a.z", true}, {all, "a.y", false}, {either, "r", true}, {either, "s", false},
		{when("greater_than", "{{input}}", "9"), "10", true}, {when("less_than", "{{input}}", "9"), "10", false},
		{when("equals", "{{input}}", "yes"), "YES", false},
		{&Condition{All: []Comparison{{Left: "{{input}}", Op: "equals", Right: "yes", IgnoreCase: true}}}, "YES", true},
		{when("not_contains", "{{input}}", "x"), "abc", true},
		{when("is_empty", "{{input}}", ""), "  ", true}, {when("is_not_empty", "{{input}}", ""), "a", true},
	} {
		held, err := c.cond.Eval(Scope{Input: c.input})
		if err != nil || held != c.holds {
			t.Errorf("%+v on %q = %v, %v; want %v", c.cond, c.input, held, err, c.holds)
		}
	}
	if _, err := when("greater_than", "{{input}}", "1").Eval(Scope{Input: "many"}); err == nil {
		t.Error("compared text as a number")
	}
}

func TestForEach(t *testing.T) {
	lines := []Step{
		{ID: "each", Type: StepForEach, Items: "{{input}}", Format: "lines", Body: []Step{
			agentStep("one", "{{vars.item_index}}: {{vars.item}}")}},
		agentStep("end", "bye"),
	}
	check(t, lines, "red\n\n green \nblue", "one: 0: red\none: 1: green\none: 2: blue\nend: bye")

	objects := []Step{
		{ID: "list", Type: StepSetVariable, Name: "people", Value: `[{"name":"Ann","age":31},{"name":"Bo","age":7}]`, ValueType: "json"},
		{ID: "each", Type: StepForEach, As: "person", Items: "{{vars.people}}", Body: []Step{
			agentStep("hi", "{{vars.person.name}} is {{vars.person.age}}")}},
	}
	check(t, objects, "x", "hi: Ann is 31\nhi: Bo is 7")

	// Nested loops, and an empty list that runs nothing.
	nested := []Step{
		{ID: "outer", Type: StepForEach, Items: `["a","b"]`, Body: []Step{
			{ID: "inner", Type: StepForEach, As: "n", Items: `[1,2]`, Body: []Step{agentStep("pair", "{{vars.item}}{{vars.n}}")}}}},
		{ID: "none", Type: StepForEach, Items: `[]`, Body: []Step{agentStep("never", "x")}},
	}
	check(t, nested, "x", "pair: a1\npair: a2\npair: b1\npair: b2")
}

func TestWhile(t *testing.T) {
	retry := []Step{
		set("status", "status", "again"),
		{ID: "loop", Type: StepWhile, MaxIterations: 5, Condition: when("not_equals", "{{vars.status}}", "ok"), Body: []Step{
			agentStep("try", "attempt"), set("copy", "status", "{{steps.try.output}}")}},
		agentStep("end", "finished {{vars.status}}"),
	}
	check(t, retry, "x", "try: attempt\ntry: attempt\ntry: attempt\nend: finished ok", func(w *world) {
		w.answer = func(_, _ string, pass int) string {
			if pass < 3 {
				return "again"
			}
			return "ok"
		}
	})

	// It never goes past its limit.
	forever := []Step{{ID: "loop", Type: StepWhile, MaxIterations: 3, Condition: when("equals", "a", "a"), Body: []Step{agentStep("try", "x")}}}
	w := newWorld(t, forever, "x")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, "still going after 3 passes") || w.passes["try"] != 3 {
		t.Fatalf("ended %+v after %d passes", a, w.passes["try"])
	}
}

func TestErrorHandlers(t *testing.T) {
	// A failure is caught by the step's own handler, and the run goes on.
	own := []Step{
		{ID: "risky", Type: StepAgent, Agent: "echo", Input: "go", OnError: []Step{agentStep("sorry", "{{vars.error_step}} said {{vars.error}}")}},
		agentStep("after", "next"),
	}
	check(t, own, "x", "risky: go\nsorry: risky said ended FAILED: boom\nafter: next",
		failsAlways(map[string]string{"risky": "ended FAILED: boom"}))

	// Inside a loop, the loop's handler catches it, and the loop ends.
	loop := []Step{
		{ID: "each", Type: StepForEach, Items: `[1,2,3]`, Body: []Step{agentStep("work", "{{vars.item}}")},
			OnError: []Step{agentStep("abort", "stopped at {{vars.item}}")}},
		agentStep("after", "next"),
	}
	check(t, loop, "x", "work: 1\nwork: 2\nabort: stopped at 2\nafter: next", func(w *world) {
		w.failing = func(id string, pass int) string {
			if id == "work" && pass == 2 {
				return "boom"
			}
			return ""
		}
	})
}

func TestUnhandledFailuresFailTheRun(t *testing.T) {
	w := newWorld(t, []Step{agentStep("a", "x"), agentStep("b", "y")}, "x")
	failsAlways(map[string]string{"a": "boom"})(w)
	if a := w.run(); a.Kind != ActionFail || a.Text != "step a: boom" || w.passes["b"] != 0 {
		t.Fatalf("ended %+v", a)
	}

	// A handler that itself fails catches nothing more, so it cannot go round.
	again := []Step{{ID: "a", Type: StepAgent, Agent: "echo", Input: "x", OnError: []Step{agentStep("handler", "y")}}}
	w = newWorld(t, again, "x")
	failsAlways(map[string]string{"a": "one", "handler": "two"})(w)
	if a := w.run(); a.Kind != ActionFail || a.Text != "step handler: two" {
		t.Fatalf("ended %+v\n%s", a, w.got())
	}

	// Failures pass out of a handler to the one around it.
	outer := []Step{{ID: "outer", Type: StepIfElse, Condition: when("equals", "a", "a"),
		Then:    []Step{{ID: "a", Type: StepAgent, Agent: "echo", Input: "x", OnError: []Step{agentStep("handler", "y")}}},
		OnError: []Step{agentStep("last", "z {{vars.error}}")}}}
	w = newWorld(t, outer, "x")
	failsAlways(map[string]string{"a": "one", "handler": "two"})(w)
	w.run()
	if want := "a: x\nhandler: y\nlast: z two"; w.got() != want {
		t.Fatalf("did:\n%s\nwant:\n%s", w.got(), want)
	}
}

func TestFailAndStop(t *testing.T) {
	fail := []Step{{ID: "gate", Type: StepIfElse, Condition: when("is_empty", "{{input}}", ""),
		Then: []Step{{ID: "bad", Type: StepFail, Message: "nothing to do with {{input}}!"}}}, agentStep("a", "x")}
	w := newWorld(t, fail, "")
	if a := w.run(); a.Kind != ActionFail || a.Text != "step bad: nothing to do with !" {
		t.Fatalf("ended %+v", a)
	}

	caught := []Step{{ID: "try", Type: StepIfElse, Condition: when("equals", "a", "a"),
		Then:    []Step{{ID: "bad", Type: StepFail, Message: "no"}},
		OnError: []Step{agentStep("handle", "caught {{vars.error}} at {{vars.error_step}}")}}, agentStep("end", "x")}
	check(t, caught, "x", "handle: caught no at bad\nend: x")

	stop := []Step{agentStep("a", "x"), {ID: "halt", Type: StepStop}, agentStep("b", "y")}
	check(t, stop, "x", "a: x")
}

func TestSleeping(t *testing.T) {
	flow := []Step{
		{ID: "nap", Type: StepSleepFor, Duration: "90m"},
		{ID: "until", Type: StepSleepUntil, Until: "2026-12-12T12:00:00Z"},
		{ID: "past", Type: StepSleepUntil, Until: "2026-12-01T00:00:00Z"},
		agentStep("a", "x"),
	}
	check(t, flow, "x", "nap sleeps 1h30m0s\nuntil sleeps 1h30m0s\npast sleeps -276h0m0s\na: x")

	far := []Step{{ID: "far", Type: StepSleepUntil, Until: "{{input}}"}}
	w := newWorld(t, far, "2027-12-12T09:00:00Z")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, "at most") {
		t.Fatalf("slept for a year: %+v", a)
	}
	w = newWorld(t, far, "tomorrow")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, "not a time") {
		t.Fatalf("slept until %q: %+v", "tomorrow", a)
	}
}

func TestApprovalsAreAskedWherever(t *testing.T) {
	flow := []Step{{ID: "each", Type: StepForEach, Items: `["a","b"]`, Body: []Step{
		{ID: "ok", Type: StepApproval, Message: "send {{vars.item}}?"}}}}
	check(t, flow, "x", "ok? send a?\nok? send b?")
}

// A model's text must not become part of the workflow.
func TestSubstitutedTextIsNeverExpanded(t *testing.T) {
	flow := []Step{
		set("v", "mood", "{{input}}"),
		agentStep("a", "{{vars.mood}}"),
		{ID: "gate", Type: StepIfElse, Condition: when("contains", "{{steps.a.output}}", "{{vars.mood}}"), Then: []Step{agentStep("b", "{{steps.a.output}}")}},
	}
	check(t, flow, "{{vars.nothing}} {{steps.a.output}}",
		"a: {{vars.nothing}} {{steps.a.output}}\nb: echo: {{vars.nothing}} {{steps.a.output}}")
}

func TestVariableTypesAndErrors(t *testing.T) {
	ok := []Step{
		{ID: "n", Type: StepSetVariable, Name: "n", Value: " 7 ", ValueType: "number"},
		{ID: "b", Type: StepSetVariable, Name: "b", Value: "Yes", ValueType: "boolean"},
		{ID: "j", Type: StepSetVariable, Name: "j", Value: `{ "k": [1, "two"] }`, ValueType: "json"},
		agentStep("a", "{{vars.n}} {{vars.b}} {{vars.j}} {{vars.j.k.1}}"),
	}
	check(t, ok, "x", `a: 7 true {"k":[1,"two"]} two`)

	for name, c := range map[string]struct{ value, kind, input string }{
		"not a number": {"many", "number", "x"},
		"not boolean":  {"maybe", "boolean", "x"},
		"not json":     {"{", "json", "x"},
		"too large":    {"{{input}}", "text", strings.Repeat("x", maxVariableBytes+1)},
	} {
		w := newWorld(t, []Step{{ID: "v", Type: StepSetVariable, Name: "v", Value: c.value, ValueType: c.kind}}, c.input)
		if a := w.run(); a.Kind != ActionFail {
			t.Errorf("%s: ended %+v", name, a)
		}
	}

	// Reading what is not there fails, and says what.
	w := newWorld(t, []Step{
		{ID: "gate", Type: StepIfElse, Condition: when("equals", "a", "b"), Then: []Step{set("s", "later", "1")}},
		agentStep("a", "{{vars.later}}")}, "x")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, `variable "later" is not set`) {
		t.Fatalf("ended %+v", a)
	}
}

func TestLoopsAreBounded(t *testing.T) {
	hundred := strings.Repeat("x\n", 100)
	loop := func(id string, body ...Step) Step {
		return Step{ID: id, Type: StepForEach, MaxItems: 100, Items: hundred, Format: "lines", Body: body}
	}

	// Each loop is allowed its share, but together they are not.
	w := newWorld(t, []Step{loop("outer", loop("inner", agentStep("a", "x")))}, "x")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, "limit of 500 steps") || w.passes["a"] != maxPasses {
		t.Fatalf("ended %+v after %d passes", a, w.passes["a"])
	}

	// Loops that do nothing visible are stopped too.
	w = newWorld(t, []Step{loop("a", loop("b", loop("c", set("s", "x", "1"))))}, "x")
	if a := w.run(); a.Kind != ActionFail || !strings.Contains(a.Text, "too many steps") {
		t.Fatalf("a million passes went on: %+v", a)
	}

	// A list that is too big, or not a list.
	for name, step := range map[string]Step{
		"too many":   {ID: "each", Type: StepForEach, Items: strings.Repeat("x\n", 51), Format: "lines", Body: []Step{agentStep("a", "x")}},
		"not a list": {ID: "each", Type: StepForEach, Items: "{}", Body: []Step{agentStep("a", "x")}},
	} {
		w = newWorld(t, []Step{step}, "x")
		if a := w.run(); a.Kind != ActionFail {
			t.Errorf("%s: ended %+v", name, a)
		}
	}
}

func TestPlacesAreLabelled(t *testing.T) {
	flow := []Step{{ID: "each", Type: StepForEach, Items: `["a","b"]`, Body: []Step{
		{ID: "pick", Type: StepIfElse, Condition: when("equals", "{{vars.item}}", "b"), Then: []Step{agentStep("x", "x")}, Else: []Step{agentStep("y", "y")}}}}}
	w := newWorld(t, flow, "x")
	var labels []string
	for {
		a := w.p.Next(&w.st, w.env())
		if a.Kind != ActionAgent {
			break
		}
		labels = append(labels, a.Label)
		w.rows[a.Position] = ""
		w.p.Settle(&w.st, a.StepID, a.Position)
	}
	if got := strings.Join(labels, "|"); got != "each[1] › pick else|each[2] › pick then" {
		t.Fatalf("labels = %q", got)
	}
}

// A run begun before runs kept a state is picked up from its step records.
func TestResumeFromStepRecords(t *testing.T) {
	d, err := New("flow", []Step{agentStep("a", "1"), {ID: "ask", Type: StepApproval, Message: "ok?"}, agentStep("c", "3 {{steps.a.output}}")})
	if err != nil {
		t.Fatal(err)
	}
	p := Compile(d)
	rows := []RunStep{
		{Position: 0, ID: "a", Type: StepAgent, AgentID: "agent_x", State: StepDone, Output: "one"},
		{Position: 1, ID: "ask", Type: StepApproval, State: StepWaiting},
		{Position: 2, ID: "c", Type: StepAgent, AgentID: "agent_x", State: StepPending},
	}
	st := p.Resume(Run{}, rows)
	if st.Open == nil || *st.Open != 1 || st.Next != 2 {
		t.Fatalf("waiting run resumed as %+v", st)
	}
	p.Settle(&st, "ask", 1)
	env := Env{Input: "x", Output: func(i int) (string, bool) { return rows[i].Output, rows[i].State == StepDone }}
	a := p.Next(&st, env)
	if a.Kind != ActionAgent || a.StepID != "c" || a.Position != 2 || a.Text != "3 one" || a.AgentID != "agent_x" {
		t.Fatalf("next = %+v", a)
	}

	rows[1].State = StepDone
	st = p.Resume(Run{}, rows)
	if st.Open != nil || st.Next != 2 || st.Stack[0].At != 2 {
		t.Fatalf("run between steps resumed as %+v", st)
	}
}

func toolStep(id, tool string, args map[string]any) Step {
	return Step{ID: id, Type: StepTool, Agent: "echo", Tool: tool, Arguments: args}
}

func TestToolArguments(t *testing.T) {
	flow := []Step{
		set("v", "name", "{{input}}"),
		toolStep("read", "read_file", map[string]any{
			"path": "docs/{{vars.name}}.txt", "offset": 0.0, "deep": map[string]any{"list": []any{"{{input}}", true}},
		}),
		agentStep("after", "{{steps.read.output}}"),
	}
	// Text with quotes and braces stays text: it cannot add an argument.
	input := `x","evil":"1"},{"y":"{{vars.name}}`
	w := newWorld(t, flow, input)
	w.run()
	var sent map[string]any
	_, body, _ := strings.Cut(w.trace[0], "read_file ")
	if err := json.Unmarshal([]byte(body), &sent); err != nil {
		t.Fatalf("arguments %q: %v", body, err)
	}
	if len(sent) != 3 || sent["path"] != "docs/"+input+".txt" || sent["offset"] != 0.0 {
		t.Fatalf("arguments = %v", sent)
	}
	if list := sent["deep"].(map[string]any)["list"].([]any); list[0] != input || list[1] != true {
		t.Fatalf("nested = %v", sent["deep"])
	}
	if !strings.HasPrefix(w.trace[1], "after: result ") {
		t.Fatalf("the answer did not reach the next step: %q", w.trace[1])
	}

	// No arguments means an empty object.
	bare := []Step{toolStep("t", "list_files", nil)}
	check(t, bare, "x", "t list_files {}")

	// A failing tool goes to the error handler.
	handled := toolStep("t", "read_file", map[string]any{"path": "a"})
	handled.OnError = []Step{agentStep("sorry", "{{vars.error}}")}
	check(t, []Step{handled}, "x", `t read_file {"path":"a"}`+"\nsorry: no file", failsAlways(map[string]string{"t": "no file"}))
}
