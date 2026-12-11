package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/id"
)

// Limits on what a step may ask for.
const (
	maxLoopItems       = 100
	defaultLoopItems   = 50
	maxLoopPasses      = 100
	maxSleep           = 7 * 24 * time.Hour
	maxVariables       = 64
	maxVariableBytes   = 64 << 10
	maxAllVariableSize = 256 << 10
)

// scope is what the templates of a step may refer to, found by reading the
// definition in order. Something set inside an earlier branch counts: whether
// it was set on this run is only known while running.
type scope struct {
	outputs map[string]bool
	vars    map[string]bool
	// locals are loop and error variables, which only their own block sees.
	locals []string
	ids    map[string]bool
	count  int
}

func (sc *scope) hasVariable(n string) bool { return sc.vars[n] || slices.Contains(sc.locals, n) }

// template checks that every placeholder in text names something available.
func (sc *scope) template(text string) error {
	if len(text) > maxTemplate {
		return fmt.Errorf("text is too long")
	}
	for _, p := range placeholder.FindAllString(text, -1) {
		ref, err := parseReference(p)
		if err != nil {
			return err
		}
		switch {
		case ref.kind == "step" && !sc.outputs[ref.name]:
			return fmt.Errorf("%s must be the answer of an agent step that comes earlier", p)
		case ref.kind == "var" && !sc.hasVariable(ref.name):
			return fmt.Errorf("%s: no step sets the variable %q before this", p, ref.name)
		}
	}
	return nil
}

// fields lists the optional fields each type may use, besides id and type and
// the on_error handler, which any step may have.
var fields = map[StepType][]string{
	StepAgent:       {"agent", "input"},
	StepApproval:    {"message"},
	StepSetVariable: {"name", "value", "value_type"},
	StepIfElse:      {"condition", "then", "else"},
	StepForEach:     {"items", "format", "as", "max_items", "body"},
	StepWhile:       {"condition", "max_iterations", "body"},
	StepFail:        {"message"},
	StepStop:        {},
	StepSleepFor:    {"duration"},
	StepSleepUntil:  {"until"},
}

// present lists the optional fields a step has filled in.
func present(s *Step) []string {
	var out []string
	add := func(field string, filled bool) {
		if filled {
			out = append(out, field)
		}
	}
	add("agent", s.Agent != "")
	add("input", s.Input != "")
	add("message", s.Message != "")
	add("name", s.Name != "")
	add("value", s.Value != "")
	add("value_type", s.ValueType != "")
	add("condition", s.Condition != nil)
	add("then", len(s.Then) > 0)
	add("else", len(s.Else) > 0)
	add("items", s.Items != "")
	add("format", s.Format != "")
	add("as", s.As != "")
	add("max_items", s.MaxItems != 0)
	add("body", len(s.Body) > 0)
	add("max_iterations", s.MaxIterations != 0)
	add("duration", s.Duration != "")
	add("until", s.Until != "")
	return out
}

// New validates a definition.
func New(workflowName string, steps []Step) (Definition, error) {
	if !name.MatchString(workflowName) {
		return Definition{}, fmt.Errorf("%w: name must be 1-64 letters, digits, '-' or '_'", ErrInvalid)
	}
	sc := &scope{outputs: map[string]bool{}, vars: map[string]bool{}, ids: map[string]bool{}}
	if len(steps) == 0 {
		return Definition{}, fmt.Errorf("%w: a workflow needs at least one step", ErrInvalid)
	}
	if err := sc.block(steps, 1); err != nil {
		return Definition{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return Definition{
		ID: id.New("wf"), Name: workflowName, Version: 1, Steps: steps, CreatedAt: time.Now().UTC(),
	}, nil
}

func (sc *scope) block(steps []Step, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("steps are nested more than %d deep", maxDepth)
	}
	for i := range steps {
		if err := sc.step(&steps[i], depth); err != nil {
			return err
		}
	}
	return nil
}

func (sc *scope) step(s *Step, depth int) error {
	if !name.MatchString(s.ID) || sc.ids[s.ID] {
		return fmt.Errorf("step id %q is invalid or repeated", s.ID)
	}
	sc.ids[s.ID] = true
	if sc.count++; sc.count > maxSteps {
		return fmt.Errorf("a workflow has at most %d steps, counting those inside others", maxSteps)
	}
	if !known(s.Type) {
		return fmt.Errorf("step %q: type must be one of the node types, such as agent or if_else", s.ID)
	}
	for _, field := range present(s) {
		if !slices.Contains(fields[s.Type], field) {
			return fmt.Errorf("step %q is a %s step and does not use %s", s.ID, s.Type, field)
		}
	}
	fail := func(format string, args ...any) error {
		return fmt.Errorf("step %q: "+format, append([]any{s.ID}, args...)...)
	}
	templates := func(texts ...string) error {
		for _, t := range texts {
			if err := sc.template(t); err != nil {
				return fail("%v", err)
			}
		}
		return nil
	}

	switch s.Type {
	case StepAgent:
		if s.Agent == "" || s.Input == "" {
			return fail("an agent step needs agent and input")
		}
		if err := templates(s.Input); err != nil {
			return err
		}
	case StepApproval:
		if s.Message == "" {
			return fail("an approval step needs a message")
		}
		if err := templates(s.Message); err != nil {
			return err
		}
	case StepFail:
		if s.Message == "" {
			return fail("a fail step needs a message")
		}
		if err := templates(s.Message); err != nil {
			return err
		}
	case StepSetVariable:
		if !variable.MatchString(s.Name) {
			return fail("a variable needs a name of lower case letters, digits and _")
		}
		if !slices.Contains([]string{"", "text", "number", "boolean", "json"}, s.ValueType) {
			return fail("value_type must be text, number, boolean, or json")
		}
		// Only text may be empty.
		if s.Value == "" && s.ValueType != "" && s.ValueType != "text" {
			return fail("a %s variable needs a value", s.ValueType)
		}
		if err := templates(s.Value); err != nil {
			return err
		}
	case StepIfElse:
		if len(s.Then)+len(s.Else) == 0 {
			return fail("an if_else step needs steps under then or else")
		}
		if err := s.Condition.check(sc); err != nil {
			return fail("%v", err)
		}
	case StepWhile:
		if len(s.Body) == 0 || s.MaxIterations < 1 || s.MaxIterations > maxLoopPasses {
			return fail("a while step needs a body and max_iterations from 1 to %d", maxLoopPasses)
		}
		if err := s.Condition.check(sc); err != nil {
			return fail("%v", err)
		}
	case StepForEach:
		if len(s.Body) == 0 || s.Items == "" {
			return fail("a for_each step needs items and a body")
		}
		if s.MaxItems < 0 || s.MaxItems > maxLoopItems {
			return fail("max_items is at most %d", maxLoopItems)
		}
		if !slices.Contains([]string{"", "json", "lines"}, s.Format) {
			return fail("format must be json or lines")
		}
		if s.As != "" && !variable.MatchString(s.As) || len(s.loopNames()[1]) > 32 {
			return fail("as must be a variable name of at most 26 characters")
		}
		if err := templates(s.Items); err != nil {
			return err
		}
	case StepSleepFor:
		d, err := time.ParseDuration(s.Duration)
		if err != nil || d < time.Second || d > maxSleep {
			return fail("duration must be from 1s to %s, such as 30m", maxSleep)
		}
	case StepSleepUntil:
		if s.Until == "" {
			return fail("a sleep_until step needs a time")
		}
		if err := templates(s.Until); err != nil {
			return err
		}
		if !strings.Contains(s.Until, "{{") {
			if _, err := time.Parse(time.RFC3339, s.Until); err != nil {
				return fail("until must be a time such as 2026-12-25T09:00:00Z")
			}
		}
	}

	// Blocks are read in the order they run.
	local := func(names ...string) func() {
		before := len(sc.locals)
		sc.locals = append(sc.locals, names...)
		return func() { sc.locals = sc.locals[:before] }
	}
	for _, b := range []struct {
		steps  []Step
		locals []string
	}{
		{s.Then, nil}, {s.Else, nil}, {s.Body, s.loopNames()},
	} {
		if len(b.steps) == 0 {
			continue
		}
		restore := local(b.locals...)
		err := sc.block(b.steps, depth+1)
		restore()
		if err != nil {
			return err
		}
	}
	// What the step produces is not there for its own templates.
	switch s.Type {
	case StepAgent:
		sc.outputs[s.ID] = true
	case StepSetVariable:
		sc.vars[s.Name] = true
		if len(sc.vars) > maxVariables {
			return fail("a workflow has at most %d variables", maxVariables)
		}
	}
	if len(s.OnError) > 0 {
		// A loop's handler may say which item it was at.
		restore := local(append([]string{"error", "error_step"}, s.loopNames()...)...)
		err := sc.block(s.OnError, depth+1)
		restore()
		return err
	}
	return nil
}

// loopNames are the variables a for_each gives its body: the item, and its
// position. Other steps give none.
func (s *Step) loopNames() []string {
	if s.Type != StepForEach {
		return nil
	}
	as := s.As
	if as == "" {
		as = "item"
	}
	return []string{as, as + "_index"}
}

// Agents looks up the current agents by name.
type Agents interface {
	ListAgents(ctx context.Context) ([]agent.Agent, error)
}

func agentIDs(ctx context.Context, agents Agents) (map[string]string, error) {
	all, err := agents.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	ids := make(map[string]string, len(all))
	for _, a := range all {
		ids[a.Name] = a.ID
	}
	return ids, nil
}

// walk visits every step, inside blocks too.
func walk(steps []Step, visit func(*Step)) {
	for i := range steps {
		s := &steps[i]
		visit(s)
		for _, inner := range [][]Step{s.Then, s.Else, s.Body, s.OnError} {
			walk(inner, visit)
		}
	}
}

// CheckAgents reports a step that names an agent that does not exist.
func CheckAgents(ctx context.Context, agents Agents, d Definition) error {
	_, err := resolveAgents(ctx, agents, d)
	return err
}

// resolveAgents finds the agent of every agent step.
func resolveAgents(ctx context.Context, agents Agents, d Definition) (map[string]string, error) {
	ids, err := agentIDs(ctx, agents)
	if err != nil {
		return nil, err
	}
	pinned := make(map[string]string)
	var missing string
	walk(d.Steps, func(s *Step) {
		if s.Type != StepAgent {
			return
		}
		if ids[s.Agent] == "" && missing == "" {
			missing = s.Agent
		}
		pinned[s.ID] = ids[s.Agent]
	})
	if missing != "" {
		return nil, fmt.Errorf("%w: no agent named %q", ErrInvalid, missing)
	}
	return pinned, nil
}
