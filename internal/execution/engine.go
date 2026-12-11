// Package execution owns the agent loop and execution state. All progress is
// derived from persisted state, so a restarted daemon can continue it.
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"aether/internal/agent"
	"aether/internal/id"
	"aether/internal/inference"
)

const (
	maxOutputBytes   = 1 << 20
	maxArgumentBytes = 32 << 10
	maxErrorBytes    = 2 << 10
	persistTimeout   = 10 * time.Second
	cancelAttempts   = 10

	deadlineMessage = "execution deadline exceeded"
	droppedResult   = "[earlier result removed to save space; call the tool again if you still need it]"
)

// Providers resolves a provider name to a model provider.
type Providers interface {
	Get(name string) (inference.ModelProvider, error)
}

// Limits bounds one execution.
type Limits struct {
	// MaxDuration is measured from when the execution first starts.
	MaxDuration  time.Duration
	MaxModelCall int
	MaxToolCalls int
	// MaxToolContext is how many bytes of tool results are sent back to the
	// model. Older results are left out; the stored history is unaffected.
	MaxToolContext int
}

// DefaultLimits are conservative starting values.
func DefaultLimits() Limits {
	return Limits{
		MaxDuration: 10 * time.Minute, MaxModelCall: 15, MaxToolCalls: 30,
		MaxToolContext: 12 << 10,
	}
}

type Engine struct {
	store     Store
	providers Providers
	tools     Tools
	limits    Limits
}

func NewEngine(store Store, providers Providers, tools Tools, limits Limits) *Engine {
	return &Engine{store: store, providers: providers, tools: tools, limits: limits}
}

// Prepare builds the records of a new queued execution without storing them.
func (e *Engine) Prepare(ctx context.Context, agentID, input string) (Session, Execution, error) {
	a, err := e.store.GetAgent(ctx, agentID)
	if err != nil {
		return Session{}, Execution{}, fmt.Errorf("load agent: %w", err)
	}
	now := time.Now().UTC()
	s := Session{ID: id.New("sess"), AgentID: a.ID, CreatedAt: now}
	return s, Execution{
		ID:           id.New("exec"),
		AgentID:      a.ID,
		AgentVersion: a.Version,
		SessionID:    s.ID,
		State:        StateQueued,
		Input:        input,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

// Create persists a new queued execution of an agent.
func (e *Engine) Create(ctx context.Context, agentID, input string) (Execution, error) {
	s, x, err := e.Prepare(ctx, agentID, input)
	if err != nil {
		return Execution{}, err
	}
	if err := e.store.CreateExecution(ctx, s, x); err != nil {
		return Execution{}, fmt.Errorf("create execution: %w", err)
	}
	return x, nil
}

// Run drives one queued execution until it finishes or ctx ends. If ctx ends,
// the execution keeps its persisted state for Recover or an earlier Cancel.
func (e *Engine) Run(ctx context.Context, executionID string) error {
	x, err := e.store.Transition(ctx, Transition{
		ExecutionID: executionID, From: StateQueued, To: StateRunning, Event: EventStarted,
	})
	if errors.Is(err, ErrConflict) {
		return nil
	}
	if err == nil {
		err = e.drive(ctx, x)
	}
	switch {
	case err == nil, errors.Is(err, ErrConflict), ctx.Err() != nil:
		// A conflict means the execution was cancelled while running.
		return nil
	default:
		return fmt.Errorf("run execution %s: %w", executionID, err)
	}
}

// history is what has been persisted about an execution so far.
type history struct {
	responses   []inference.GenerateResponse
	invocations []ToolInvocation
}

func (e *Engine) history(ctx context.Context, executionID string) (history, error) {
	var h history
	events, err := e.store.ListEventsByType(ctx, executionID, EventModelResponded)
	if err != nil {
		return h, err
	}
	for _, ev := range events {
		if ev.SchemaVersion != EventSchemaVersion {
			return h, fmt.Errorf("unsupported event schema version %d", ev.SchemaVersion)
		}
		var resp inference.GenerateResponse
		if err := json.Unmarshal(ev.Payload, &resp); err != nil {
			return h, fmt.Errorf("decode persisted model response: %w", err)
		}
		h.responses = append(h.responses, resp)
	}
	h.invocations, err = e.store.ListInvocations(ctx, executionID)
	return h, err
}

// pending returns the unfinished invocations of the latest response.
func (h history) pending() []ToolInvocation {
	var out []ToolInvocation
	for _, i := range h.invocations {
		if i.Iteration == len(h.responses) && i.State.Pending() {
			out = append(out, i)
		}
	}
	return out
}

// result is what the model is told about a finished invocation.
func result(i ToolInvocation) string {
	if i.State != InvocationSucceeded {
		return "error: " + i.Error
	}
	return i.Output
}

// dropped picks the older results that do not fit in budget bytes. The newest
// result is always kept.
func (h history) dropped(budget int) map[string]bool {
	out := make(map[string]bool)
	used := 0
	for n := len(h.invocations) - 1; n >= 0; n-- {
		size := len(result(h.invocations[n]))
		if used > 0 && used+size > budget {
			out[h.invocations[n].ID] = true
			continue
		}
		used += size
	}
	return out
}

// messages rebuilds the conversation sent to the model.
func (h history) messages(input string, budget int) []inference.Message {
	dropped := h.dropped(budget)
	out := []inference.Message{{Role: inference.RoleUser, Text: input}}
	for n, resp := range h.responses {
		out = append(out, inference.Message{
			Role: inference.RoleAssistant, Text: resp.Text, ToolCalls: resp.ToolCalls,
			ProviderData: resp.ProviderData,
		})
		for _, i := range h.invocations {
			if i.Iteration != n+1 {
				continue
			}
			text := result(i)
			if dropped[i.ID] {
				text = droppedResult
			}
			out = append(out, inference.Message{Role: inference.RoleTool, Text: text, ToolCallID: i.CallID})
		}
	}
	return out
}

// drive advances a RUNNING execution one persisted step at a time.
func (e *Engine) drive(ctx context.Context, x Execution) error {
	a, err := e.store.GetAgent(ctx, x.AgentID)
	if err != nil {
		return fmt.Errorf("load agent: %w", err)
	}
	callCtx, cancel := context.WithDeadline(ctx, x.StartedAt.Add(e.limits.MaxDuration+x.Paused))
	defer cancel()

	for {
		h, err := e.history(ctx, x.ID)
		if err != nil {
			return err
		}
		if n := len(h.responses); n > 0 && len(h.responses[n-1].ToolCalls) == 0 {
			return e.complete(ctx, x.ID, h.responses[n-1])
		}
		if callCtx.Err() != nil && ctx.Err() == nil {
			return e.fail(ctx, x.ID, StateRunning, deadlineMessage)
		}

		var done bool
		if pending := h.pending(); len(pending) > 0 {
			done, err = e.runTools(ctx, callCtx, x.ID, a, pending)
		} else if len(h.responses) >= e.limits.MaxModelCall {
			return e.fail(ctx, x.ID, StateRunning, "execution reached its model call limit")
		} else {
			done, err = e.generate(ctx, callCtx, x, a, h)
		}
		if err != nil || done {
			return err
		}
	}
}

func (e *Engine) complete(ctx context.Context, executionID string, resp inference.GenerateResponse) error {
	// A response already received is applied even if shutdown has begun.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	if resp.Text == "" && resp.FinishReason == inference.FinishLength {
		return e.fail(ctx, executionID, StateRunning, "model reached its output limit without answering")
	}
	_, err := e.store.Transition(ctx, Transition{
		ExecutionID: executionID, From: StateRunning, To: StateCompleted,
		Event: EventCompleted, Output: resp.Text,
	})
	return err
}

// generate calls the model and persists the response with any tool calls it
// proposes. done reports that the execution reached a terminal state.
func (e *Engine) generate(ctx, callCtx context.Context, x Execution, a agent.Agent, h history) (done bool, err error) {
	providerName, model, err := a.ModelRef()
	if err != nil {
		return true, e.fail(ctx, x.ID, StateRunning, err.Error())
	}
	provider, err := e.providers.Get(providerName)
	if err != nil {
		return true, e.fail(ctx, x.ID, StateRunning, err.Error())
	}

	_, err = e.store.Transition(ctx, Transition{
		ExecutionID: x.ID, From: StateRunning, To: StateWaitingForModel,
		Event:   EventModelRequested,
		Payload: payload(map[string]any{"provider": providerName, "model": model}),
	})
	if err != nil {
		return false, err
	}

	resp, err := provider.Generate(callCtx, inference.GenerateRequest{
		Model:        model,
		Instructions: a.Instructions,
		Messages:     h.messages(x.Input, e.limits.MaxToolContext),
		Tools:        e.tools.Definitions(a),
	})
	// Shutdown or cancellation: leave the persisted state untouched.
	if err != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}

	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	failed := func(message string) (bool, error) {
		return true, e.fail(persistCtx, x.ID, StateWaitingForModel, message)
	}

	switch {
	case err != nil && errors.Is(callCtx.Err(), context.DeadlineExceeded):
		return failed(deadlineMessage)
	case err != nil:
		return failed("model request failed: " + err.Error())
	case len(resp.Text)+len(resp.ProviderData) > maxOutputBytes:
		return failed("model response exceeds the size limit")
	case len(h.invocations)+len(resp.ToolCalls) > e.limits.MaxToolCalls:
		return failed("execution reached its tool call limit")
	}

	invocations, err := e.newInvocations(a, x.ID, len(h.responses)+1, resp.ToolCalls)
	if err != nil {
		return failed(err.Error())
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return failed("model response could not be encoded")
	}
	_, err = e.store.Transition(persistCtx, Transition{
		ExecutionID: x.ID, From: StateWaitingForModel, To: StateRunning,
		Event: EventModelResponded, Payload: data, Invocations: invocations,
	})
	return false, err
}

// newInvocations turns untrusted tool calls into records with stable IDs.
func (e *Engine) newInvocations(a agent.Agent, executionID string, iteration int, calls []inference.ToolCall) ([]ToolInvocation, error) {
	now := time.Now().UTC()
	seen := make(map[string]bool)
	var out []ToolInvocation
	for n, call := range calls {
		if call.ID == "" || seen[call.ID] {
			return nil, errors.New("model returned a missing or repeated tool call ID")
		}
		seen[call.ID] = true
		if len(call.ID) > 256 || len(call.Name) > 128 || len(call.Arguments) > maxArgumentBytes {
			return nil, errors.New("model returned an oversized tool call")
		}
		// An unregistered tool is never treated as safe to repeat.
		version, readOnly, _, _ := e.tools.Info(a, call.Name)
		out = append(out, ToolInvocation{
			ID: id.New("tool"), ExecutionID: executionID, CallID: call.ID,
			Iteration: iteration, Ordinal: n, Name: call.Name, Version: version,
			Arguments: call.Arguments, ReadOnly: readOnly, State: InvocationRequested,
			CreatedAt: now, UpdatedAt: now,
		})
	}
	return out, nil
}

// runTools runs pending invocations one at a time, persisting each step. done
// reports that the execution is now waiting or finished.
func (e *Engine) runTools(ctx, callCtx context.Context, executionID string, a agent.Agent, pending []ToolInvocation) (done bool, err error) {
	_, err = e.store.Transition(ctx, Transition{
		ExecutionID: executionID, From: StateRunning, To: StateWaitingForTool, Event: EventWaitingForTool,
	})
	if err != nil {
		return false, err
	}
	for _, i := range pending {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if callCtx.Err() != nil {
			return true, e.fail(ctx, executionID, StateWaitingForTool, deadlineMessage)
		}
		if done, err := e.runTool(ctx, callCtx, a, i); err != nil || done {
			return done, err
		}
	}
	_, err = e.store.Transition(ctx, Transition{
		ExecutionID: executionID, From: StateWaitingForTool, To: StateRunning, Event: EventToolsCompleted,
	})
	return false, err
}

// runTool advances one invocation. It stops the execution to wait for approval,
// or for reconciliation if the outcome cannot be known.
func (e *Engine) runTool(ctx, callCtx context.Context, a agent.Agent, i ToolInvocation) (stop bool, err error) {
	state := i.State
	move := func(ctx context.Context, to InvocationState, output, message string) error {
		if len(message) > maxErrorBytes {
			message = message[:maxErrorBytes]
		}
		err := e.store.UpdateInvocation(ctx, InvocationUpdate{
			ExecutionID: i.ExecutionID, InvocationID: i.ID,
			From: state, To: to, Output: output, Error: message,
		})
		state = to
		return err
	}

	// A call needs approval if it changed something, or the runtime says so.
	_, _, ask, _ := e.tools.Info(a, i.Name)
	ask = ask || !i.ReadOnly

	if state == InvocationRequested {
		if !e.tools.Permitted(a, i.Name) {
			return false, move(ctx, InvocationDenied, "", "this agent is not allowed to use that tool")
		}
		if err := e.tools.Validate(a, i.Name, i.Arguments); err != nil {
			return false, move(ctx, InvocationFailed, "", err.Error())
		}
		if ask {
			summary, precondition, err := e.tools.Preview(callCtx, a, i.Name, i.Arguments)
			if err != nil && ctx.Err() != nil {
				return false, ctx.Err()
			}
			if err != nil {
				return false, move(ctx, InvocationFailed, "", err.Error())
			}
			return true, e.requestApproval(ctx, i, summary, precondition)
		}
		if err := move(ctx, InvocationAuthorized, "", ""); err != nil {
			return false, err
		}
	}

	call := Call{InvocationID: i.ID, Name: i.Name, Arguments: i.Arguments}
	if ask {
		// Checked here as well as at decision time, so nothing else can
		// authorize a change.
		approval, found, err := e.store.ApprovalFor(ctx, i.ID)
		if err != nil {
			return false, err
		}
		if !found || approval.State != ApprovalApproved || approval.Arguments != i.Arguments {
			return false, move(ctx, InvocationFailed, "", "this call was not approved")
		}
		call.Precondition = approval.Precondition
	}
	// RUNNING is durable before the tool starts, so a crash cannot hide that
	// it may have run.
	if err := move(ctx, InvocationRunning, "", ""); err != nil {
		return false, err
	}

	output, err := e.tools.Invoke(callCtx, a, call)
	// Interrupted by shutdown: Recover decides what happens next.
	if err != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}

	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	switch {
	case errors.Is(err, ErrOutcomeUnknown):
		if err := move(persistCtx, InvocationUnknown, "", err.Error()); err != nil {
			return false, err
		}
		_, err := e.store.Transition(persistCtx, Transition{
			ExecutionID: i.ExecutionID, From: StateWaitingForTool, To: StateRecoveryRequired,
			Event: EventRecoveryRequired,
		})
		return true, err
	case err != nil:
		return false, move(persistCtx, InvocationFailed, "", err.Error())
	default:
		return false, move(persistCtx, InvocationSucceeded, output, "")
	}
}

func (e *Engine) requestApproval(ctx context.Context, i ToolInvocation, summary, precondition string) error {
	approval := Approval{
		ID: id.New("appr"), ExecutionID: i.ExecutionID, InvocationID: i.ID, ToolName: i.Name,
		Arguments: i.Arguments, Summary: summary, Precondition: precondition,
		State: ApprovalPending, CreatedAt: time.Now().UTC(),
	}
	_, err := e.store.Transition(ctx, Transition{
		ExecutionID: i.ExecutionID, From: StateWaitingForTool, To: StateWaitingForApproval,
		Event:    EventApprovalWanted,
		Payload:  payload(map[string]any{"approval_id": approval.ID, "invocation_id": i.ID, "name": i.Name}),
		Approval: &approval,
	})
	return err
}

func (e *Engine) fail(ctx context.Context, executionID string, from State, message string) error {
	if len(message) > maxErrorBytes {
		message = message[:maxErrorBytes]
	}
	_, err := e.store.Transition(ctx, Transition{
		ExecutionID: executionID, From: from, To: StateFailed, Event: EventFailed,
		Payload: payload(map[string]any{"error": message}), Error: message,
	})
	return err
}

// Cancel moves an unfinished execution to CANCELLED. Cancelling a cancelled
// execution succeeds; cancelling a finished one returns ErrConflict. The caller
// is responsible for stopping any running work.
func (e *Engine) Cancel(ctx context.Context, executionID string) (Execution, error) {
	for range cancelAttempts {
		x, err := e.store.GetExecution(ctx, executionID)
		if err != nil {
			return Execution{}, err
		}
		if x.State == StateCancelled {
			return x, nil
		}
		if x.State.Terminal() {
			return x, fmt.Errorf("%w: execution is %s", ErrConflict, x.State)
		}
		x, err = e.store.Transition(ctx, Transition{
			ExecutionID: executionID, From: x.State, To: StateCancelled, Event: EventCancelled,
		})
		if !errors.Is(err, ErrConflict) {
			return x, err
		}
	}
	return Execution{}, fmt.Errorf("%w: execution kept changing", ErrConflict)
}

// Recover handles executions that were active when the daemon stopped. It must
// run before any execution is started.
//
// A model request has no external side effects, so it is safe to send again,
// although the provider may bill it twice. An interrupted read-only tool call
// is repeated. Any other interrupted call becomes UNKNOWN and the execution
// needs recovery by the user. Approval waits are durable and are kept.
func (e *Engine) Recover(ctx context.Context) error {
	active, err := e.store.ListExecutions(ctx, StateRunning, StateWaitingForModel, StateWaitingForTool)
	if err != nil {
		return fmt.Errorf("list interrupted executions: %w", err)
	}
	for _, x := range active {
		if err := e.recover(ctx, x); err != nil {
			return fmt.Errorf("recover execution %s: %w", x.ID, err)
		}
	}
	return nil
}

func (e *Engine) recover(ctx context.Context, x Execution) error {
	t := Transition{
		ExecutionID: x.ID, From: x.State, To: StateQueued, Event: EventRecovered,
		Payload: payload(map[string]any{"interrupted_state": x.State}),
	}
	if x.State == StateWaitingForTool {
		invocations, err := e.store.ListInvocations(ctx, x.ID)
		if err != nil {
			return err
		}
		for _, i := range invocations {
			u := InvocationUpdate{ExecutionID: x.ID, InvocationID: i.ID, From: i.State}
			switch {
			case i.State == InvocationRunning && i.ReadOnly:
				u.To = InvocationAuthorized
			case i.State == InvocationRunning:
				u.To, u.Error = InvocationUnknown, "the daemon stopped while this tool was running"
				t.To, t.Event = StateRecoveryRequired, EventRecoveryRequired
			case i.State == InvocationUnknown:
				t.To, t.Event = StateRecoveryRequired, EventRecoveryRequired
				continue
			default:
				continue
			}
			if err := e.store.UpdateInvocation(ctx, u); err != nil {
				return err
			}
		}
	}
	_, err := e.store.Transition(ctx, t)
	return err
}

// payload encodes event data built from strings and numbers, which cannot fail.
func payload(v map[string]any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("encode event payload: %v", err))
	}
	return data
}
