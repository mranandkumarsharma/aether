// Package replay turns a finished agent run into a test case, and runs a case
// again, step by step, with the model answers and tool results it recorded.
// Model output changes from call to call, so a run cannot simply be repeated.
// A case can: it pins what the model said and what each tool returned, and
// checks that the agent loop, given those, does exactly what it did.
//
// A replay is hermetic. It uses a database of its own, in a folder that is
// removed afterwards, and its tools return recorded results, never running
// anything: no file is read or changed, no site is reached, nothing on the Mac
// is touched. It can also try a run with another model ("what if"), with the
// recorded tool results; a call the run never made is refused, not run.
package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
)

// Version is the case format's version.
const Version = 1

// Case is one recorded run.
type Case struct {
	Version int       `json:"version"`
	Name    string    `json:"name,omitempty"`
	From    string    `json:"from,omitempty"` // the execution it was made from
	Made    time.Time `json:"made"`
	Agent   Agent     `json:"agent"`
	Input   string    `json:"input"`
	Tools   []Tool    `json:"tools,omitempty"`
	// Turns are the model's answers, in order, with the tool calls each made.
	Turns  []Turn `json:"turns"`
	Result Result `json:"result"`
}

// Agent is what the run's agent was, as far as the loop needs.
type Agent struct {
	Name         string   `json:"name"`
	Model        string   `json:"model"`
	Instructions string   `json:"instructions"`
	Tools        []string `json:"tools,omitempty"`
}

// Tool is a tool the agent had, as the loop sees it.
type Tool struct {
	Definition    inference.ToolDefinition `json:"definition"`
	Version       string                   `json:"version"`
	ReadOnly      bool                     `json:"read_only"`
	NeedsApproval bool                     `json:"needs_approval"`
}

// Turn is one model answer and what came of its tool calls.
type Turn struct {
	Response inference.GenerateResponse `json:"response"`
	Calls    []Call                     `json:"calls,omitempty"`
}

// Call is a tool call and how it ended.
type Call struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	// State is SUCCEEDED, FAILED, DENIED or UNKNOWN.
	State  string `json:"state"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Result is how a run ended.
type Result struct {
	State  string `json:"state"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Source is where a run is read from.
type Source interface {
	GetExecution(ctx context.Context, id string) (execution.Execution, error)
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
	ListEventsByType(ctx context.Context, executionID string, t execution.EventType) ([]execution.Event, error)
	ListInvocations(ctx context.Context, executionID string) ([]execution.ToolInvocation, error)
}

// Describer says what the agent's tools are, as the run's own runtime does.
type Describer interface {
	Definitions(a agent.Agent) []inference.ToolDefinition
	Info(a agent.Agent, name string) (version string, readOnly, needsApproval, ok bool)
}

// ErrNotFinished is returned for a run that has not ended.
var ErrNotFinished = errors.New("only a run that has ended can become a test case")

// Capture makes a case of a finished run.
func Capture(ctx context.Context, src Source, tools Describer, executionID string) (Case, error) {
	x, err := src.GetExecution(ctx, executionID)
	if err != nil {
		return Case{}, err
	}
	if !x.State.Terminal() {
		return Case{}, ErrNotFinished
	}
	a, err := src.GetAgent(ctx, x.AgentID)
	if err != nil {
		return Case{}, err
	}
	answers, err := src.ListEventsByType(ctx, x.ID, execution.EventModelResponded)
	if err != nil {
		return Case{}, err
	}
	invocations, err := src.ListInvocations(ctx, x.ID)
	if err != nil {
		return Case{}, err
	}
	c := Case{Version: Version, From: x.ID, Made: time.Now().UTC(), Input: x.Input,
		Agent:  Agent{Name: a.Name, Model: a.Model, Instructions: a.Instructions, Tools: a.Tools},
		Result: Result{State: string(x.State), Output: x.Output, Error: x.Error}}
	for _, d := range tools.Definitions(a) {
		version, readOnly, approval, ok := tools.Info(a, d.Name)
		if ok {
			c.Tools = append(c.Tools, Tool{Definition: d, Version: version, ReadOnly: readOnly, NeedsApproval: approval})
		}
	}
	for i, ev := range answers {
		var t Turn
		if err := json.Unmarshal(ev.Payload, &t.Response); err != nil {
			return Case{}, fmt.Errorf("answer %d could not be read: %w", i+1, err)
		}
		for _, inv := range invocations {
			if inv.Iteration == i+1 {
				t.Calls = append(t.Calls, Call{Name: inv.Name, Arguments: inv.Arguments,
					State: string(inv.State), Output: inv.Output, Error: inv.Error})
			}
		}
		c.Turns = append(c.Turns, t)
	}
	return c, nil
}

// Store is the database a replay runs in: a new, empty one of its own.
type Store interface {
	execution.Store
	CreateAgent(ctx context.Context, a agent.Agent) error
	Close() error
}

// Opener makes a new database at path. The daemon passes its own kind.
type Opener func(ctx context.Context, path string) (Store, error)

// Options change how a case is replayed.
type Options struct {
	// Open makes the replay's own database. It is required.
	Open Opener
	// Model, when set, tries the case with this model instead of its recorded
	// answers, from Providers. The tools still return recorded results.
	Model     string
	Providers Providers
	// Limits bound the replayed run; zero means generous defaults.
	Limits execution.Limits
}

// Providers gives model providers by name, as the daemon's registry does.
type Providers interface {
	Get(name string) (inference.ModelProvider, error)
}

// withRecorded is the providers of a replay: the recorded answers as
// "replay", and the others for a "what if".
type withRecorded struct {
	recorded *answers
	others   Providers
}

func (w withRecorded) Get(name string) (inference.ModelProvider, error) {
	if name == "replay" {
		return w.recorded, nil
	}
	if w.others == nil {
		return nil, fmt.Errorf("no model provider %q in a replay", name)
	}
	return w.others.Get(name)
}

// Outcome is what a replay did, and how it differs from the case.
type Outcome struct {
	// Same says the replay did exactly what the case recorded.
	Same        bool     `json:"same"`
	Differences []string `json:"differences,omitempty"`
	Result      Result   `json:"result"`
	Calls       []Call   `json:"calls,omitempty"`
	Answers     int      `json:"answers"`
	Took        string   `json:"took"`
}

// Run replays a case in a database of its own, which it removes.
func Run(ctx context.Context, c Case, opt Options) (Outcome, error) {
	if c.Version != Version {
		return Outcome{}, fmt.Errorf("this case has format %d; this Aether reads %d", c.Version, Version)
	}
	began := time.Now()
	dir, err := os.MkdirTemp("", "aether-replay-")
	if err != nil {
		return Outcome{}, err
	}
	defer os.RemoveAll(dir)
	if opt.Open == nil {
		return Outcome{}, errors.New("a replay needs a database to run in")
	}
	store, err := opt.Open(ctx, filepath.Join(dir, "replay.db"))
	if err != nil {
		return Outcome{}, err
	}
	defer store.Close()

	model, recorded := "replay:recorded", &answers{turns: c.Turns}
	// A run whose last model call failed fails the same way again.
	if c.Result.State == string(execution.StateFailed) && strings.HasPrefix(c.Result.Error, modelFailed) {
		recorded.failure = strings.TrimPrefix(c.Result.Error, modelFailed)
	}
	providers := withRecorded{recorded: recorded}
	if opt.Model != "" {
		model, providers.others = opt.Model, opt.Providers
	}
	a, err := agent.New(c.Agent.Name, c.Agent.Instructions, model)
	if err != nil {
		return Outcome{}, fmt.Errorf("the case's agent: %w", err)
	}
	a.Tools = append([]string{}, c.Agent.Tools...)
	if err := store.CreateAgent(ctx, a); err != nil {
		return Outcome{}, err
	}
	tools := newTools(c)
	limits := opt.Limits
	if limits.MaxModelCall == 0 {
		limits = execution.Limits{MaxDuration: 5 * time.Minute, MaxModelCall: 50, MaxToolCalls: 100}
	}
	engine := execution.NewEngine(store, providers, tools, limits)
	x, err := engine.Create(ctx, a.ID, c.Input)
	if err != nil {
		return Outcome{}, err
	}
	if err := drive(ctx, engine, store, tools, x.ID); err != nil {
		return Outcome{}, err
	}
	x, err = store.GetExecution(ctx, x.ID)
	if err != nil {
		return Outcome{}, err
	}
	invocations, err := store.ListInvocations(ctx, x.ID)
	if err != nil {
		return Outcome{}, err
	}
	out := Outcome{Result: Result{State: string(x.State), Output: x.Output, Error: x.Error}, Answers: recorded.used}
	for _, inv := range invocations {
		out.Calls = append(out.Calls, Call{Name: inv.Name, Arguments: inv.Arguments, State: string(inv.State), Output: inv.Output, Error: inv.Error})
	}
	if opt.Model != "" {
		answered, _ := store.ListEventsByType(ctx, x.ID, execution.EventModelResponded)
		out.Answers = len(answered)
	}
	out.Differences = compare(c, out, opt.Model != "")
	out.Same = len(out.Differences) == 0
	out.Took = time.Since(began).Round(time.Millisecond).String()
	return out, nil
}

// drive runs the replayed execution to its end, answering its approvals as
// the case did.
func drive(ctx context.Context, engine *execution.Engine, store Store, tools *recordedTools, id string) error {
	for range 500 {
		x, err := store.GetExecution(ctx, id)
		if err != nil {
			return err
		}
		switch {
		case x.State.Terminal(), x.State == execution.StateRecoveryRequired:
			return nil
		case x.State == execution.StateWaitingForApproval:
			invocations, err := store.ListInvocations(ctx, id)
			if err != nil {
				return err
			}
			for _, inv := range invocations {
				ap, found, err := store.ApprovalFor(ctx, inv.ID)
				if err != nil {
					return err
				}
				if !found || ap.State != execution.ApprovalPending {
					continue
				}
				if _, err := engine.Decide(ctx, ap.ID, tools.approved(inv.Name, inv.Arguments)); err != nil {
					return err
				}
			}
		}
		if err := engine.Run(ctx, id); err != nil && !errors.Is(err, execution.ErrConflict) {
			return err
		}
	}
	return errors.New("the replay did not end")
}

// compare says how a replay differs from its case. A "what if" replay is
// another model, so only that it ended is compared, not what it said.
func compare(c Case, out Outcome, whatIf bool) []string {
	if whatIf {
		return nil
	}
	var diffs []string
	if out.Result.State != c.Result.State {
		diffs = append(diffs, fmt.Sprintf("ended %s, the case ended %s", out.Result.State, c.Result.State))
	}
	if out.Result.Error != c.Result.Error {
		diffs = append(diffs, fmt.Sprintf("failed with %q, the case with %q", clip(out.Result.Error), clip(c.Result.Error)))
	}
	if out.Result.Output != c.Result.Output {
		diffs = append(diffs, fmt.Sprintf("answered %q, the case answered %q", clip(out.Result.Output), clip(c.Result.Output)))
	}
	if out.Answers != len(c.Turns) {
		diffs = append(diffs, fmt.Sprintf("asked the model %d times, the case %d", out.Answers, len(c.Turns)))
	}
	var want []Call
	for _, t := range c.Turns {
		want = append(want, t.Calls...)
	}
	for i := 0; i < max(len(want), len(out.Calls)); i++ {
		switch {
		case i >= len(out.Calls):
			diffs = append(diffs, fmt.Sprintf("call %d: the case called %s, the replay did not", i+1, want[i].Name))
		case i >= len(want):
			diffs = append(diffs, fmt.Sprintf("call %d: the replay called %s, the case did not", i+1, out.Calls[i].Name))
		case out.Calls[i].Name != want[i].Name || out.Calls[i].Arguments != want[i].Arguments:
			diffs = append(diffs, fmt.Sprintf("call %d: %s %s, the case %s %s", i+1, out.Calls[i].Name, clip(out.Calls[i].Arguments), want[i].Name, clip(want[i].Arguments)))
		case out.Calls[i].State != want[i].State:
			diffs = append(diffs, fmt.Sprintf("call %d (%s) ended %s, in the case %s", i+1, want[i].Name, out.Calls[i].State, want[i].State))
		}
	}
	return diffs
}

func clip(s string) string {
	if r := []rune(s); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return s
}

// modelFailed starts the error of a run whose model call failed.
const modelFailed = "model request failed: "

// answers gives the recorded answers in turn, then the recorded failure, if
// the run's last call failed.
type answers struct {
	turns   []Turn
	used    int
	failure string
}

func (r *answers) Generate(_ context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	if r.used >= len(r.turns) && r.failure != "" {
		failure := r.failure
		r.failure = ""
		return inference.GenerateResponse{}, errors.New(failure)
	}
	if r.used >= len(r.turns) {
		return inference.GenerateResponse{}, fmt.Errorf("the replay asked the model again after its %d recorded answers", len(r.turns))
	}
	resp := r.turns[r.used].Response
	r.used++
	if req.OnText != nil && resp.Text != "" {
		req.OnText(resp.Text)
	}
	return resp, nil
}

// recordedTools are the case's tools: what the loop asks of them is answered
// from the case, and nothing is ever run.
type recordedTools struct {
	tools map[string]Tool
	order []string
	// calls are the recorded calls not yet replayed.
	calls []Call
}

func newTools(c Case) *recordedTools {
	t := &recordedTools{tools: map[string]Tool{}}
	for _, tool := range c.Tools {
		t.tools[tool.Definition.Name] = tool
		t.order = append(t.order, tool.Definition.Name)
	}
	for _, turn := range c.Turns {
		t.calls = append(t.calls, turn.Calls...)
	}
	// A tool that runs by itself asks while a run holds text from outside. One
	// a person then refused must ask here too, to be refused again; its other
	// calls are approved, as they were made.
	for _, c := range t.calls {
		if tool, ok := t.tools[c.Name]; ok && c.State == string(execution.InvocationDenied) {
			tool.NeedsApproval = true
			t.tools[c.Name] = tool
		}
	}
	return t
}

func (t *recordedTools) Definitions(a agent.Agent) []inference.ToolDefinition {
	var out []inference.ToolDefinition
	for _, name := range t.order {
		if slices.Contains(a.Tools, name) {
			out = append(out, t.tools[name].Definition)
		}
	}
	return out
}

func (t *recordedTools) Info(_ agent.Agent, name string) (string, bool, bool, bool) {
	tool, ok := t.tools[name]
	return tool.Version, tool.ReadOnly, tool.NeedsApproval, ok
}

// Guard: a replay runs nothing and asks as the recorded run asked.
func (t *recordedTools) Guard(agent.Agent, string, string) (bool, bool) { return false, true }

func (t *recordedTools) Permitted(a agent.Agent, name string) bool {
	_, ok := t.tools[name]
	return ok && slices.Contains(a.Tools, name)
}

func (t *recordedTools) Validate(_ agent.Agent, name, arguments string) error {
	if _, ok := t.tools[name]; !ok {
		return fmt.Errorf("unknown tool %q", name)
	}
	if !json.Valid([]byte(arguments)) {
		return errors.New("arguments are not valid JSON")
	}
	return nil
}

func (t *recordedTools) Preview(_ context.Context, _ agent.Agent, name, arguments string) (string, string, error) {
	return "replay of " + name, "replay", nil
}

// find returns the first recorded call not yet replayed with this name and
// these arguments.
func (t *recordedTools) find(name, arguments string) (int, bool) {
	for i, c := range t.calls {
		if c.Name == name && c.Arguments == arguments {
			return i, true
		}
	}
	return 0, false
}

// approved says how the case answered this call's approval.
func (t *recordedTools) approved(name, arguments string) bool {
	i, ok := t.find(name, arguments)
	if ok && t.calls[i].State == string(execution.InvocationDenied) {
		// A refused call is used up here; it never runs.
		t.calls = slices.Delete(t.calls, i, i+1)
		return false
	}
	return ok
}

func (t *recordedTools) Invoke(_ context.Context, _ agent.Agent, c execution.Call) (string, error) {
	i, ok := t.find(c.Name, c.Arguments)
	if !ok {
		return "", errors.New("replay: the recorded run made no such call, so nothing was run")
	}
	call := t.calls[i]
	t.calls = slices.Delete(t.calls, i, i+1)
	switch call.State {
	case string(execution.InvocationSucceeded):
		return call.Output, nil
	case string(execution.InvocationUnknown):
		return "", execution.ErrOutcomeUnknown
	}
	return "", errors.New(call.Error)
}
