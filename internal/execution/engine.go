// Package execution owns the agent loop and execution state. All progress is
// derived from persisted state, so a restarted daemon can continue it.
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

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
	// MaxTokens is how many tokens, input and output, the model may report
	// across one execution's answers. It is checked before each model call, so
	// the last call may go over it. Zero means no limit.
	MaxTokens int
	// MaxToolContext is how many bytes of tool arguments and results are sent
	// back to the model. Older results are left out; the stored history is
	// unaffected.
	MaxToolContext int
	// ProviderToolContext replaces MaxToolContext for the named providers,
	// since they accept different amounts.
	ProviderToolContext map[string]int
}

// toolContext is the history budget for a provider.
func (l Limits) toolContext(provider string) int {
	if n, ok := l.ProviderToolContext[provider]; ok {
		return n
	}
	return l.MaxToolContext
}

// DefaultLimits are conservative starting values.
func DefaultLimits() Limits {
	return Limits{
		MaxDuration: 10 * time.Minute, MaxModelCall: 15, MaxToolCalls: 30, MaxTokens: 200_000,
		// Groq's free plan allows few tokens a minute; Gemini's allows more.
		MaxToolContext:      12 << 10,
		ProviderToolContext: map[string]int{"gemini": 32 << 10},
	}
}

type Engine struct {
	store     Store
	providers Providers
	tools     Tools
	limits    Limits
	rules     Rules
	// partial holds the text of answers still arriving, by execution ID. It is
	// only for showing progress, and is lost on restart.
	partial sync.Map
}

// Rules finds a person's rule that covers a call, so it runs without asking.
type Rules interface {
	// Allow gives the ID of a live rule covering the agent's call, or "".
	Allow(ctx context.Context, agent, tool, arguments string) (string, error)
}

// UseRules lets calls a rule covers run without asking. Set it before use.
func (e *Engine) UseRules(r Rules) { e.rules = r }

// Partial is the text received so far of the answer an execution is waiting
// for, or "".
func (e *Engine) Partial(executionID string) string {
	text, _ := e.partial.Load(executionID)
	s, _ := text.(string)
	return s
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

// PrepareTool builds the records of a queued execution that makes one call of
// one of the agent's tools and no model request. The agent's permissions,
// approvals, and limits apply as to a call a model proposed.
func (e *Engine) PrepareTool(ctx context.Context, agentID, tool, arguments string) (Session, Execution, error) {
	s, x, err := e.Prepare(ctx, agentID, "Run the tool "+tool)
	x.Script = Script{Tool: tool, Arguments: arguments}
	return s, x, err
}

// CreateTool persists a new queued execution that makes one call of a tool of
// the agent, with no model request.
func (e *Engine) CreateTool(ctx context.Context, agentID, tool, arguments string) (Execution, error) {
	s, x, err := e.PrepareTool(ctx, agentID, tool, arguments)
	if err != nil {
		return Execution{}, err
	}
	if err := e.store.CreateExecution(ctx, s, x); err != nil {
		return Execution{}, fmt.Errorf("create execution: %w", err)
	}
	return x, nil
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

// payload encodes event data built from strings and numbers, which cannot fail.
func payload(v map[string]any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("encode event payload: %v", err))
	}
	return data
}
