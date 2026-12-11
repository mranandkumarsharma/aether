package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// Sample is made-up values for what a step's text may refer to, so that a step
// can be tried alone: the run's input, the answers of earlier steps, and
// variables. A variable that is valid JSON, such as {"a": 1} or 42, is read as
// that; any other text is a string.
type Sample struct {
	Input   string            `json:"input"`
	Outputs map[string]string `json:"outputs,omitempty"`
	Vars    map[string]string `json:"vars,omitempty"`
}

// Trial is what trying one step starts: an agent given Text, or a tool of the
// agent called with Text as its arguments.
type Trial struct {
	AgentID string
	Tool    string
	Text    string
}

const (
	maxSampleValues = 64
	maxSampleValue  = 64 << 10
)

// TrialOf works out what trying a step alone would start. Only agent and tool
// steps can be tried, since nothing else reaches outside the engine. Its text is
// filled in from the sample exactly as a run would fill it in, and a problem,
// such as a value the sample lacks, is returned as ErrInvalid.
func TrialOf(ctx context.Context, agents Agents, s Step, sample Sample) (Trial, error) {
	bad := func(format string, args ...any) (Trial, error) {
		return Trial{}, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
	}
	if s.Type != StepAgent && s.Type != StepTool {
		return bad("only an agent or tool step can be tried alone")
	}
	if len(sample.Input) > maxRunsInput || len(sample.Outputs)+len(sample.Vars) > maxSampleValues {
		return bad("the sample is too large")
	}
	for _, m := range []map[string]string{sample.Outputs, sample.Vars} {
		for _, v := range m {
			if len(v) > maxSampleValue {
				return bad("a sample value is longer than %d KiB", maxSampleValue>>10)
			}
		}
	}
	byName, err := agentsByName(ctx, agents)
	if err != nil {
		return Trial{}, err
	}
	a, found := byName[s.Agent]
	if !found {
		return bad("no agent named %q", s.Agent)
	}
	vars := make(map[string]json.RawMessage, len(sample.Vars))
	for k, v := range sample.Vars {
		if !variable.MatchString(k) {
			return bad("%q is not a variable name", k)
		}
		if json.Valid([]byte(v)) {
			vars[k] = json.RawMessage(v)
		} else {
			vars[k] = mustJSON(v)
		}
	}
	sc := Scope{Input: sample.Input, Vars: vars, Output: func(id string) (string, bool) {
		v, ok := sample.Outputs[id]
		return v, ok
	}}
	t := Trial{AgentID: a.ID}
	switch s.Type {
	case StepAgent:
		if s.Input == "" {
			return bad("an agent step needs an input")
		}
		if t.Text, err = sc.Render(s.Input); err != nil {
			return bad("%v", err)
		}
		if len(t.Text) > maxPrompt {
			return bad("the input is too long")
		}
	case StepTool:
		if !toolName.MatchString(s.Tool) || !slices.Contains(a.Tools, s.Tool) {
			return bad("the agent %q has no tool %q", s.Agent, s.Tool)
		}
		t.Tool = s.Tool
		if t.Text, err = renderArguments(sc, s.Arguments); err != nil {
			return bad("%v", err)
		}
	}
	return t, nil
}
