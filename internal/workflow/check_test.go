package workflow

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestDefinitionsAreChecked(t *testing.T) {
	a := agentStep("first", "{{input}}")
	cond := when("equals", "a", "b")
	approval := Step{ID: "check", Type: StepApproval, Message: "ok? {{steps.first.output}}"}
	body := []Step{agentStep("b", "x")}

	deep := agentStep("deep", "x")
	for i := range maxDepth {
		deep = Step{ID: "level" + string(rune('a'+i)), Type: StepIfElse, Condition: cond, Then: []Step{deep}}
	}
	var many []Step
	for i := range maxSteps + 1 {
		many = append(many, set("s"+strings.Repeat("a", i/26)+string(rune('a'+i%26)), "v", "1"))
	}

	for name, steps := range map[string][]Step{
		"no steps":              {},
		"repeated id":           {a, a},
		"repeated id inside":    {a, {ID: "if", Type: StepIfElse, Condition: cond, Then: []Step{a}}},
		"later reference":       {agentStep("x", "{{steps.first.output}}"), a},
		"approval reference":    {a, approval, agentStep("z", "{{steps.check.output}}")},
		"unknown placeholder":   {agentStep("x", "{{env.HOME}}")},
		"unknown type":          {{ID: "x", Type: "shell", Input: "ls"}},
		"agent without name":    {{ID: "x", Type: StepAgent, Input: "a"}},
		"field of another":      {{ID: "x", Type: StepApproval, Message: "m", Agent: "echo"}},
		"variable never set":    {agentStep("x", "{{vars.nope}}")},
		"variable set later":    {agentStep("x", "{{vars.v}}"), set("s", "v", "1")},
		"bad variable name":     {set("s", "Bad Name", "1")},
		"bad variable type":     {{ID: "s", Type: StepSetVariable, Name: "v", Value: "1", ValueType: "date"}},
		"empty number":          {{ID: "s", Type: StepSetVariable, Name: "v", ValueType: "number"}},
		"if without branches":   {{ID: "i", Type: StepIfElse, Condition: cond}},
		"if without condition":  {{ID: "i", Type: StepIfElse, Then: body}},
		"both all and any":      {{ID: "i", Type: StepIfElse, Condition: &Condition{All: cond.All, Any: cond.All}, Then: body}},
		"unknown comparison":    {{ID: "i", Type: StepIfElse, Condition: when("like", "a", "b"), Then: body}},
		"unary with right":      {{ID: "i", Type: StepIfElse, Condition: when("is_empty", "a", "b"), Then: body}},
		"missing right":         {{ID: "i", Type: StepIfElse, Condition: when("contains", "a", ""), Then: body}},
		"missing left":          {{ID: "i", Type: StepIfElse, Condition: when("equals", "", "b"), Then: body}},
		"condition reference":   {{ID: "i", Type: StepIfElse, Condition: when("equals", "{{vars.no}}", "b"), Then: body}},
		"while without limit":   {{ID: "w", Type: StepWhile, Condition: cond, Body: body}},
		"while limit too high":  {{ID: "w", Type: StepWhile, Condition: cond, Body: body, MaxIterations: 101}},
		"while without body":    {{ID: "w", Type: StepWhile, Condition: cond, MaxIterations: 3}},
		"for_each no items":     {{ID: "f", Type: StepForEach, Body: body}},
		"for_each too many":     {{ID: "f", Type: StepForEach, Items: "[]", Body: body, MaxItems: 101}},
		"for_each bad format":   {{ID: "f", Type: StepForEach, Items: "[]", Body: body, Format: "csv"}},
		"for_each bad name":     {{ID: "f", Type: StepForEach, Items: "[]", Body: body, As: "A"}},
		"for_each long name":    {{ID: "f", Type: StepForEach, Items: "[]", Body: body, As: strings.Repeat("a", 27)}},
		"item outside loop":     {{ID: "f", Type: StepForEach, Items: "[]", Body: body}, agentStep("x", "{{vars.item}}")},
		"error outside handler": {agentStep("x", "{{vars.error}}")},
		"sleep too short":       {{ID: "s", Type: StepSleepFor, Duration: "10ms"}},
		"sleep too long":        {{ID: "s", Type: StepSleepFor, Duration: "200h"}},
		"sleep not a duration":  {{ID: "s", Type: StepSleepFor, Duration: "soon"}},
		"until not a time":      {{ID: "s", Type: StepSleepUntil, Until: "tomorrow"}},
		"until missing":         {{ID: "s", Type: StepSleepUntil}},
		"fail without message":  {{ID: "f", Type: StepFail}},
		"stop with a field":     {{ID: "s", Type: StepStop, Message: "x"}},
		"tool without agent":    {{ID: "t", Type: StepTool, Tool: "read_file"}},
		"tool without a tool":   {{ID: "t", Type: StepTool, Agent: "echo"}},
		"odd tool name":         {{ID: "t", Type: StepTool, Agent: "echo", Tool: "read file"}},
		"tool with input":       {{ID: "t", Type: StepTool, Agent: "echo", Tool: "x", Input: "hi"}},
		"argument reference":    {{ID: "t", Type: StepTool, Agent: "echo", Tool: "x", Arguments: map[string]any{"a": "{{vars.no}}"}}},
		"nested reference":      {{ID: "t", Type: StepTool, Agent: "echo", Tool: "x", Arguments: map[string]any{"a": []any{map[string]any{"b": "{{steps.later.output}}"}}}}},
		"arguments too large":   {{ID: "t", Type: StepTool, Agent: "echo", Tool: "x", Arguments: map[string]any{"a": strings.Repeat("a", maxToolArguments)}}},
		"too deep":              {deep},
		"too many steps":        many,
		"text too long":         {agentStep("x", strings.Repeat("a", maxTemplate+1))},
	} {
		if _, err := New("flow", steps); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := New("bad~name", []Step{a}); err == nil {
		t.Error("accepted a name reserved for old versions")
	}
}

func TestGoodDefinitionsAreAccepted(t *testing.T) {
	flow := []Step{
		set("v", "topic", "{{input}}"),
		{ID: "each", Type: StepForEach, As: "file", Items: "[1]", Body: []Step{
			agentStep("read", "{{vars.file}} {{vars.file_index}} {{vars.topic}}"),
			{ID: "ok", Type: StepIfElse, Condition: &Condition{Any: []Comparison{{Left: "{{steps.read.output}}", Op: "contains", Right: "x"}}},
				Then: []Step{{ID: "stop", Type: StepStop}}},
		}, OnError: []Step{agentStep("sorry", "{{vars.error}} at {{vars.file}}")}},
		{ID: "nap", Type: StepSleepFor, Duration: "5m"},
		{ID: "peek", Type: StepTool, Agent: "echo", Tool: "read_file", Arguments: map[string]any{"path": "docs/{{vars.topic}}.md"}},
		{ID: "ask", Type: StepApproval, Message: "{{steps.sorry.output}} {{steps.peek.output}}"},
	}
	if _, err := New("flow", flow); err != nil {
		t.Fatal(err)
	}
}

func TestEveryKindIsDescribed(t *testing.T) {
	seen := map[StepType]bool{}
	for _, k := range Kinds() {
		if k.Name == "" || k.Description == "" || k.Category == "" || seen[k.Type] {
			t.Errorf("kind %+v is incomplete or repeated", k)
		}
		seen[k.Type] = true
		if _, found := fields[k.Type]; !found && k.Category != CategoryTrigger {
			t.Errorf("%s has no list of fields", k.Type)
		}
	}
	if !seen[TriggerManual] || !seen[TriggerTimer] {
		t.Error("the triggers are not described")
	}
	for stepType := range fields {
		if !seen[stepType] {
			t.Errorf("%s is not described", stepType)
		}
	}
}

// The example in the design document must be a workflow that is accepted.
func TestDocumentedExampleIsValid(t *testing.T) {
	doc, err := os.ReadFile("../../docs/design-workflows.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(doc), "``` json\n")
	example, _, closed := strings.Cut(after, "\n```")
	if !found || !closed {
		t.Fatal("the design document has no example")
	}
	var d struct {
		Name     string    `json:"name"`
		Steps    []Step    `json:"steps"`
		Triggers []Trigger `json:"triggers"`
	}
	dec := json.NewDecoder(strings.NewReader(example))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		t.Fatalf("the example does not read: %v", err)
	}
	if _, err := New(d.Name, d.Steps, d.Triggers...); err != nil {
		t.Fatalf("the example is not valid: %v", err)
	}
}
