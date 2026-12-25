package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/id"
)

// Limits on what a step may ask for.
const (
	// maxLanes is the most lanes a together step has.
	maxLanes           = 8
	maxLoopItems       = 100
	defaultLoopItems   = 50
	maxLoopPasses      = 100
	maxSleep           = 7 * 24 * time.Hour
	maxVariables       = 64
	maxVariableBytes   = 64 << 10
	maxAllVariableSize = 256 << 10
	// maxToolArguments is the most the engine passes to a tool; the tool runtime
	// has the same limit.
	maxToolArguments = 32 << 10
	// maxMatch is the longest text a switch case compares with.
	maxMatch = 200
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
	// loops is how many loop bodies the step being read is inside.
	loops int
	// lane says the step being read is inside a lane of a together step.
	lane bool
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
	StepAgent:       {"agent", "input", "retry", "undo"},
	StepTool:        {"agent", "tool", "arguments", "retry", "undo"},
	StepClassify:    {"agent", "input", "options", "name", "retry"},
	StepExtract:     {"agent", "input", "fields", "retry"},
	StepParallel:    {"branches"},
	StepWorkflow:    {"workflow", "input", "with", "returns", "undo"},
	StepApproval:    {"message", "else", "duration", "approver"},
	StepAsk:         {"message", "options", "name", "duration", "value", "approver"},
	StepSetVariable: {"name", "value", "value_type"},
	StepPick:        {"name", "value", "path"},
	StepSplit:       {"name", "value", "separator"},
	StepJoin:        {"name", "value", "separator"},
	StepAppend:      {"name", "value"},
	StepIfElse:      {"condition", "then", "else"},
	StepSwitch:      {"value", "cases", "else", "ignore_case"},
	StepForEach:     {"items", "format", "as", "max_items", "body"},
	StepWhile:       {"condition", "max_iterations", "body"},
	StepTogether:    {"body"},
	StepLane:        {"body"},
	StepFail:        {"message"},
	StepStop:        {},
	StepBreak:       {},
	StepContinue:    {},
	StepSleepFor:    {"duration"},
	StepSleepUntil:  {"until"},
	StepWaitFile:    {"path", "duration"},
	StepWaitURL:     {"agent", "input", "every", "duration", "value"},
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
	add("workflow", s.Workflow != "")
	add("with", len(s.With) > 0)
	add("returns", len(s.Returns) > 0)
	add("input", s.Input != "")
	add("tool", s.Tool != "")
	add("arguments", len(s.Arguments) > 0)
	add("message", s.Message != "")
	add("options", len(s.Options) > 0)
	add("fields", len(s.Fields) > 0)
	add("branches", len(s.Branches) > 0)
	add("name", s.Name != "")
	add("value", s.Value != "")
	add("value_type", s.ValueType != "")
	add("path", s.Path != "")
	add("every", s.Every != "")
	add("approver", s.Approver != "")
	add("separator", s.Separator != "")
	add("condition", s.Condition != nil)
	add("then", len(s.Then) > 0)
	add("cases", len(s.Cases) > 0)
	add("ignore_case", s.IgnoreCase)
	add("else", len(s.Else) > 0)
	add("items", s.Items != "")
	add("format", s.Format != "")
	add("as", s.As != "")
	add("max_items", s.MaxItems != 0)
	add("body", len(s.Body) > 0)
	add("max_iterations", s.MaxIterations != 0)
	add("duration", s.Duration != "")
	add("until", s.Until != "")
	add("retry", s.Retry != nil)
	add("undo", len(s.Undo) > 0)
	return out
}

// New validates a definition.
func New(workflowName string, steps []Step, triggers ...Trigger) (Definition, error) {
	return NewWithParams(workflowName, nil, steps, triggers...)
}

// NewWithParams validates a definition that declares params: variables that
// are set when it starts, so that steps may use them.
func NewWithParams(workflowName string, params []string, steps []Step, triggers ...Trigger) (Definition, error) {
	if !name.MatchString(workflowName) {
		return Definition{}, fmt.Errorf("%w: name must be 1-64 letters, digits, '-' or '_'", ErrInvalid)
	}
	sc := &scope{outputs: map[string]bool{}, vars: map[string]bool{}, ids: map[string]bool{}}
	if len(params) > maxParams {
		return Definition{}, fmt.Errorf("%w: a workflow has at most %d params", ErrInvalid, maxParams)
	}
	for _, p := range params {
		if !variable.MatchString(p) || sc.vars[p] {
			return Definition{}, fmt.Errorf("%w: param %q must be lower case letters, digits and _, and not repeated", ErrInvalid, p)
		}
		sc.vars[p] = true
	}
	if len(steps) == 0 {
		return Definition{}, fmt.Errorf("%w: a workflow needs at least one step", ErrInvalid)
	}
	if err := sc.block(steps, 1); err != nil {
		return Definition{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	var selfCall string
	walk(steps, func(s *Step) {
		if s.Type == StepWorkflow && s.Workflow == workflowName {
			selfCall = s.ID
		}
	})
	if selfCall != "" {
		return Definition{}, fmt.Errorf("%w: step %q runs this workflow from inside itself", ErrInvalid, selfCall)
	}
	if err := checkTriggers(triggers); err != nil {
		return Definition{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return Definition{
		ID: id.New("wf"), Name: workflowName, Version: 1, Steps: steps, Triggers: triggers, Params: params, CreatedAt: time.Now().UTC(),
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

	if s.Retry != nil {
		if s.Retry.Max < 1 || s.Retry.Max > maxRetries {
			return fail("retry max must be from 1 to %d", maxRetries)
		}
		if w := s.Retry.Wait; w != "" {
			if d, err := time.ParseDuration(w); err != nil || d < minRetryWait || d > maxRetryWait {
				return fail("retry wait must be from %s to %s, such as 30s", minRetryWait, maxRetryWait)
			}
		}
	}

	// How long an approval or a question waits for a person, if not for ever.
	if (s.Type == StepApproval || s.Type == StepAsk) && s.Duration != "" {
		if d, err := time.ParseDuration(s.Duration); err != nil || d < time.Minute || d > maxSleep {
			return fail("duration, the longest it waits for a person, is from 1m to 168h, such as 2h")
		}
	}
	if s.Approver != "" && !accountName.MatchString(s.Approver) {
		return fail("approver is an account's name, such as ana")
	}
	if (s.Type == StepBreak || s.Type == StepContinue) && sc.loops == 0 {
		return fail("a %s step goes only inside the steps of a For each or While", s.Type)
	}
	// A lane moves by itself: nothing in it waits for a person, and nothing
	// in it ends the whole run or the lanes beside it.
	if sc.lane {
		switch s.Type {
		case StepApproval, StepAsk, StepWaitURL, StepTogether, StepStop:
			return fail("a %s step cannot go inside a lane", s.Type)
		}
	}
	if s.Type == StepLane {
		return fail("a lane goes only straight inside a Do at the same time step")
	}
	if s.Type == StepTogether {
		return sc.together(s, depth)
	}
	switch s.Type {
	case StepAgent:
		if s.Agent == "" || s.Input == "" {
			return fail("an agent step needs agent and input")
		}
		if err := templates(s.Input); err != nil {
			return err
		}
	case StepClassify:
		if s.Agent == "" || s.Input == "" || len(s.Options) < 2 || len(s.Options) > maxKinds {
			return fail("a classify step needs an agent, an input, and from 2 to %d kinds to choose from", maxKinds)
		}
		for i, o := range s.Options {
			if strings.TrimSpace(o) == "" || len(o) > maxKindLength || slices.ContainsFunc(s.Options[:i], func(x string) bool { return strings.EqualFold(x, o) }) {
				return fail("each kind must be written, at most %d characters, and differ from the others", maxKindLength)
			}
		}
		if s.Name != "" && !variable.MatchString(s.Name) {
			return fail("name must be lower case letters, digits and _")
		}
		if err := templates(s.Input); err != nil {
			return err
		}
	case StepParallel:
		if len(s.Branches) < 2 || len(s.Branches) > maxBranches {
			return fail("a parallel step runs from 2 to %d workflows", maxBranches)
		}
		for i, b := range s.Branches {
			if !name.MatchString(b.Workflow) || b.Input == "" {
				return fail("branch %d needs the name of a workflow and an input", i+1)
			}
			if err := templates(b.Input); err != nil {
				return err
			}
		}
	case StepExtract:
		if s.Agent == "" || s.Input == "" || len(s.Fields) == 0 || len(s.Fields) > maxFields {
			return fail("an extract step needs an agent, an input, and from 1 to %d fields", maxFields)
		}
		for i, f := range s.Fields {
			if !variable.MatchString(f) || slices.Contains(s.Fields[:i], f) {
				return fail("field %q must be a variable name: lower case letters, digits and _, not repeated", f)
			}
		}
		if err := templates(s.Input); err != nil {
			return err
		}
	case StepTool:
		if s.Agent == "" || !toolName.MatchString(s.Tool) {
			return fail("a tool step needs an agent and the name of one of its tools")
		}
		if err := sc.arguments(s.Arguments); err != nil {
			return fail("%v", err)
		}
	case StepWorkflow:
		if !name.MatchString(s.Workflow) || s.Input == "" {
			return fail("a workflow step needs the name of a workflow and an input")
		}
		if err := templates(s.Input); err != nil {
			return err
		}
		if len(s.With) > maxParams || len(s.Returns) > maxParams {
			return fail("with and returns have at most %d names each", maxParams)
		}
		for k, v := range s.With {
			if !variable.MatchString(k) {
				return fail("with: %q must be lower case letters, digits and _", k)
			}
			if err := templates(v); err != nil {
				return err
			}
		}
		for i, r := range s.Returns {
			if !variable.MatchString(r) || slices.Contains(s.Returns[:i], r) {
				return fail("returns: %q must be a variable name, not repeated", r)
			}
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
	case StepWaitURL:
		if s.Agent == "" || s.Input == "" {
			return fail("a wait for a web page step needs an agent and the page's https address")
		}
		if err := templates(s.Input); err != nil {
			return err
		}
		if s.Every != "" {
			if d, err := time.ParseDuration(s.Every); err != nil || d < time.Minute || d > 24*time.Hour {
				return fail("every, how often it looks, is from 1m to 24h, such as 15m")
			}
		}
		if s.Duration != "" {
			if d, err := time.ParseDuration(s.Duration); err != nil || d < time.Minute || d > maxSleep {
				return fail("duration, how long it watches at most, is from 1m to 168h")
			}
		}
		if len(s.Value) > 200 {
			return fail("the text to wait for is at most 200 characters")
		}
	case StepWaitFile:
		if s.Path == "" || len(s.Path) > 1024 {
			return fail("a wait for a file step needs the file's full path, such as /Users/you/Downloads/report.pdf")
		}
		if err := templates(s.Path); err != nil {
			return err
		}
		if s.Duration != "" {
			if d, err := time.ParseDuration(s.Duration); err != nil || d < time.Minute || d > 7*24*time.Hour {
				return fail("duration must be from 1m to 168h, such as 2h")
			}
		}
	case StepPick, StepSplit, StepJoin, StepAppend:
		if !variable.MatchString(s.Name) {
			return fail("a %s step needs the name of the variable it sets: lower case letters, digits and _", s.Type)
		}
		if s.Value == "" {
			return fail("a %s step needs a value", s.Type)
		}
		if err := templates(s.Value); err != nil {
			return err
		}
		if s.Type == StepPick {
			if s.Path == "" || len(s.Path) > 200 {
				return fail("a pick step needs a path, such as customer.email")
			}
			for _, seg := range strings.Split(s.Path, ".") {
				if !segment.MatchString(seg) {
					return fail("path %q: each part must be letters, digits, _ or -", s.Path)
				}
			}
		}
		if len(s.Separator) > 10 {
			return fail("separator is at most 10 characters")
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
	case StepAsk:
		// value is the answer taken when no one answers within duration.
		if s.Value != "" && (s.Duration == "" || (len(s.Options) > 0 && !slices.Contains(s.Options, s.Value))) {
			return fail("a default answer needs a duration, and must be one of the options if there are any")
		}
		if s.Value != "" && (strings.TrimSpace(s.Value) == "" || len(s.Value) > maxAnswer) {
			return fail("a default answer is 1 to %d characters", maxAnswer)
		}
		if strings.TrimSpace(s.Message) == "" || !variable.MatchString(s.Name) {
			return fail("an ask step needs a message and the name of the variable for its answer")
		}
		if len(s.Options) == 1 || len(s.Options) > maxOptions {
			return fail("an ask step offers no options, or from 2 to %d", maxOptions)
		}
		seen := map[string]bool{}
		for _, o := range s.Options {
			if strings.TrimSpace(o) != o || o == "" || len(o) > maxOption || seen[o] {
				return fail("each option must be different, 1 to %d characters, with no spaces at the ends", maxOption)
			}
			seen[o] = true
		}
		if err := templates(s.Message); err != nil {
			return err
		}
	case StepSwitch:
		if strings.TrimSpace(s.Value) == "" || len(s.Cases) == 0 {
			return fail("a switch step needs a value and at least one case")
		}
		if len(s.Cases) > maxCases {
			return fail("a switch step has at most %d cases", maxCases)
		}
		seen := map[string]bool{}
		for _, c := range s.Cases {
			match := strings.TrimSpace(c.Match)
			if s.IgnoreCase {
				match = strings.ToLower(match)
			}
			if len(c.Match) > maxMatch {
				return fail("a case matches at most %d characters", maxMatch)
			}
			if seen[match] {
				return fail("two cases match %q", c.Match)
			}
			seen[match] = true
		}
		if err := templates(s.Value); err != nil {
			return err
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
	type inner struct {
		steps  []Step
		locals []string
		// loops is how many loops the steps are inside.
		loops int
	}
	blocks := []inner{{s.Then, nil, sc.loops}}
	for _, c := range s.Cases {
		blocks = append(blocks, inner{c.Steps, nil, sc.loops})
	}
	// Undo steps run once the run has failed, outside every loop.
	blocks = append(blocks, inner{s.Else, nil, sc.loops}, inner{s.Body, s.loopNames(), sc.loops + 1}, inner{s.Undo, nil, 0})
	for _, b := range blocks {
		if len(b.steps) == 0 {
			continue
		}
		restore := local(b.locals...)
		loops := sc.loops
		sc.loops = b.loops
		err := sc.block(b.steps, depth+1)
		sc.loops = loops
		restore()
		if err != nil {
			return err
		}
	}
	// What the step produces is not there for its own templates.
	switch s.Type {
	case StepAgent, StepTool, StepWorkflow, StepClassify, StepExtract, StepParallel, StepWaitFile, StepApproval, StepWaitURL:
		sc.outputs[s.ID] = true
		if s.Type == StepClassify && s.Name != "" {
			sc.vars[s.Name] = true
		}
		for _, f := range s.Fields {
			sc.vars[f] = true
		}
		for _, r := range s.Returns {
			sc.vars[r] = true
		}
		if len(sc.vars) > maxVariables {
			return fail("a workflow has at most %d variables", maxVariables)
		}
	case StepSetVariable, StepAsk, StepPick, StepSplit, StepJoin, StepAppend:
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

// accountName is the form of an account's name.
var accountName = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// arguments checks the placeholders in the text values of a tool's arguments.
func (sc *scope) arguments(args map[string]any) error {
	var check func(v any, depth int) error
	check = func(v any, depth int) error {
		if depth > 5 {
			return fmt.Errorf("arguments are nested more than 5 deep")
		}
		switch v := v.(type) {
		case string:
			return sc.template(v)
		case map[string]any:
			for _, inner := range v {
				if err := check(inner, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, inner := range v {
				if err := check(inner, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := check(args, 0); err != nil {
		return err
	}
	if data, err := json.Marshal(args); err != nil || len(data) > maxToolArguments {
		return fmt.Errorf("arguments are larger than %d KiB", maxToolArguments>>10)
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

func agentsByName(ctx context.Context, agents Agents) (map[string]agent.Agent, error) {
	all, err := agents.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	byName := make(map[string]agent.Agent, len(all))
	for _, a := range all {
		byName[a.Name] = a
	}
	return byName, nil
}

// blocks are the lists of steps inside a step.
func (s *Step) blocks() [][]Step {
	out := [][]Step{s.Then, s.Else, s.Body, s.OnError, s.Undo}
	for _, c := range s.Cases {
		out = append(out, c.Steps)
	}
	return out
}

// walk visits every step, inside blocks too.
func walk(steps []Step, visit func(*Step)) {
	for i := range steps {
		s := &steps[i]
		visit(s)
		for _, inner := range s.blocks() {
			walk(inner, visit)
		}
	}
}

// CheckWorkflows reports a workflow step that names a workflow that does not
// exist, gives it a value for a param it does not declare, or takes back a
// variable it never sets. A workflow made or changed later is met when the step
// runs.
func CheckWorkflows(ctx context.Context, store interface {
	ListWorkflows(ctx context.Context) ([]Definition, error)
}, d Definition) error {
	all, err := store.ListWorkflows(ctx)
	if err != nil {
		return err
	}
	byName := map[string]Definition{}
	for _, w := range all {
		byName[w.Name] = w
	}
	var problem error
	walk(d.Steps, func(s *Step) {
		if s.Type != StepWorkflow || problem != nil {
			return
		}
		child, found := byName[s.Workflow]
		if !found {
			problem = fmt.Errorf("%w: step %q: no workflow named %q", ErrInvalid, s.ID, s.Workflow)
			return
		}
		for name := range s.With {
			if !slices.Contains(child.Params, name) {
				problem = fmt.Errorf("%w: step %q: the workflow %q has no param %q", ErrInvalid, s.ID, child.Name, name)
				return
			}
		}
		set := variablesSet(child)
		for _, name := range s.Returns {
			if !set[name] {
				problem = fmt.Errorf("%w: step %q: the workflow %q never sets a variable %q", ErrInvalid, s.ID, child.Name, name)
				return
			}
		}
	})
	return problem
}

// variablesSet names the variables a workflow may have set when it ends: its
// params, those its steps set, and those its workflow steps take back.
func variablesSet(d Definition) map[string]bool {
	set := map[string]bool{}
	for _, p := range d.Params {
		set[p] = true
	}
	walk(d.Steps, func(s *Step) {
		// Only steps that keep a variable have a name: see fields.
		if s.Name != "" {
			set[s.Name] = true
		}
		for _, f := range slices.Concat(s.Fields, s.Returns) {
			set[f] = true
		}
	})
	return set
}

// CheckAgents reports a step that names an agent that does not exist.
func CheckAgents(ctx context.Context, agents Agents, d Definition) error {
	_, err := resolveAgents(ctx, agents, d)
	return err
}

// resolveAgents finds the agent of every agent and tool step, and checks that
// a tool step's agent has the tool.
func resolveAgents(ctx context.Context, agents Agents, d Definition) (map[string]string, error) {
	byName, err := agentsByName(ctx, agents)
	if err != nil {
		return nil, err
	}
	pinned := make(map[string]string)
	var problem error
	walk(d.Steps, func(s *Step) {
		if (!usesAgent(s.Type) && s.Type != StepWaitURL) || problem != nil {
			return
		}
		a, found := byName[s.Agent]
		switch {
		case !found:
			problem = fmt.Errorf("%w: no agent named %q", ErrInvalid, s.Agent)
		case s.Type == StepTool && !slices.Contains(a.Tools, s.Tool):
			problem = fmt.Errorf("%w: step %q: the agent %q has no tool %q", ErrInvalid, s.ID, s.Agent, s.Tool)
		case s.Type == StepWaitURL && !slices.Contains(a.Tools, "web_fetch"):
			problem = fmt.Errorf("%w: step %q: the agent %q may not read web pages", ErrInvalid, s.ID, s.Agent)
		}
		pinned[s.ID] = a.ID
	})
	return pinned, problem
}

// usesAgent says whether a step of this type runs one of the agents.
func usesAgent(t StepType) bool {
	return t == StepAgent || t == StepTool || t == StepClassify || t == StepExtract
}

// Limits of classify and extract steps.
const (
	maxKinds      = 50
	maxKindLength = 200
	maxFields     = 20
	maxBranches   = 10
)

// together checks a together step's lanes. Each lane sees what came before
// the step, not what the lanes beside it make, which may not be there yet;
// the steps after see all of it. A lane is not inside any loop around it.
func (sc *scope) together(s *Step, depth int) error {
	if len(s.Body) < 2 || len(s.Body) > maxLanes {
		return fmt.Errorf("step %q: a Do at the same time step has from 2 to %d lanes", s.ID, maxLanes)
	}
	outputs, vars := maps.Clone(sc.outputs), maps.Clone(sc.vars)
	madeOutputs, madeVars := map[string]bool{}, map[string]bool{}
	loops, lane := sc.loops, sc.lane
	defer func() { sc.loops, sc.lane = loops, lane }()
	for i := range s.Body {
		l := &s.Body[i]
		if l.Type != StepLane {
			return fmt.Errorf("step %q: a Do at the same time step holds only lanes", s.ID)
		}
		if !name.MatchString(l.ID) || sc.ids[l.ID] {
			return fmt.Errorf("step id %q is invalid or repeated", l.ID)
		}
		sc.ids[l.ID] = true
		if len(l.Body) == 0 {
			return fmt.Errorf("step %q: a lane needs steps", l.ID)
		}
		for _, field := range present(l) {
			if field != "body" {
				return fmt.Errorf("step %q is a lane and does not use %s", l.ID, field)
			}
		}
		sc.outputs, sc.vars = maps.Clone(outputs), maps.Clone(vars)
		sc.loops, sc.lane = 0, true
		if err := sc.block(l.Body, depth+2); err != nil {
			return err
		}
		for k := range sc.outputs {
			madeOutputs[k] = true
		}
		for k := range sc.vars {
			madeVars[k] = true
		}
	}
	sc.outputs, sc.vars = madeOutputs, madeVars
	if len(sc.vars) > maxVariables {
		return fmt.Errorf("step %q: a workflow has at most %d variables", s.ID, maxVariables)
	}
	return nil
}

// Approvers are the accounts a definition's steps name to answer them.
func Approvers(d Definition) []string {
	var out []string
	walk(d.Steps, func(s *Step) {
		if s.Approver != "" && !slices.Contains(out, s.Approver) {
			out = append(out, s.Approver)
		}
	})
	return out
}
