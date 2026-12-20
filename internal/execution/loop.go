package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"aether/internal/agent"
	"aether/internal/inference"
)

// history is what has been persisted about an execution so far.
type history struct {
	responses   []inference.GenerateResponse
	invocations []ToolInvocation
}

// tokens is what the model has reported using, input and output, so far.
func (h history) tokens() int {
	total := 0
	for _, r := range h.responses {
		total += r.Usage.InputTokens + r.Usage.OutputTokens
	}
	return total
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

// dropped picks the older results to leave out so that arguments and results
// fit in budget bytes. The newest result is always kept, and so is any result
// shorter than the note that would replace it.
func (h history) dropped(budget int) map[string]bool {
	out := make(map[string]bool)
	used := 0
	for n := len(h.invocations) - 1; n >= 0; n-- {
		i := h.invocations[n]
		// Arguments are always sent, since the call itself stays in the history.
		size := len(result(i))
		if used > 0 && used+len(i.Arguments)+size > budget && size > len(droppedResult) {
			out[i.ID] = true
			size = len(droppedResult)
		}
		used += len(i.Arguments) + size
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
		} else if x.Script.Tool != "" {
			done, err = e.scripted(ctx, x, a, h)
		} else if len(h.responses) >= e.limits.MaxModelCall {
			return e.fail(ctx, x.ID, StateRunning, "execution reached its model call limit")
		} else if e.limits.MaxTokens > 0 && h.tokens() >= e.limits.MaxTokens {
			return e.fail(ctx, x.ID, StateRunning, fmt.Sprintf("execution reached its limit of %d tokens", e.limits.MaxTokens))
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
	// A chat may use another model, adds notes, and shows the turns before.
	earlier, err := e.chatContext(ctx, x, &a)
	if err != nil {
		return false, err
	}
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

	// Dropped once the answer is saved, or the request has failed.
	defer e.partial.Delete(x.ID)
	resp, err := provider.Generate(callCtx, inference.GenerateRequest{
		OnText: func(soFar string) {
			if len(soFar) <= maxOutputBytes {
				e.partial.Store(x.ID, soFar)
			}
		},
		Model:        model,
		Instructions: a.Instructions,
		Messages:     append(earlier, h.messages(x.Input, e.limits.toolContext(providerName))...),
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

// scripted makes the one call of a scripted execution, and ends the execution
// with its result. The call is saved as a model response would be, so that it
// is recovered and approved in the same way.
func (e *Engine) scripted(ctx context.Context, x Execution, a agent.Agent, h history) (done bool, err error) {
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
	defer cancel()
	if len(h.responses) > 0 {
		// The call has been made.
		i := h.invocations[0]
		if i.State == InvocationSucceeded {
			_, err = e.store.Transition(persistCtx, Transition{
				ExecutionID: x.ID, From: StateRunning, To: StateCompleted, Event: EventCompleted, Output: i.Output,
			})
			return true, err
		}
		return true, e.fail(persistCtx, x.ID, StateRunning, "the tool "+i.Name+": "+i.Error)
	}

	_, err = e.store.Transition(ctx, Transition{
		ExecutionID: x.ID, From: StateRunning, To: StateWaitingForModel, Event: EventModelRequested,
		Payload: payload(map[string]any{"provider": "scripted", "model": x.Script.Tool}),
	})
	if err != nil {
		return false, err
	}
	call := inference.ToolCall{ID: "call_1", Name: x.Script.Tool, Arguments: x.Script.Arguments}
	invocations, err := e.newInvocations(a, x.ID, 1, []inference.ToolCall{call})
	if err != nil {
		return true, e.fail(persistCtx, x.ID, StateWaitingForModel, err.Error())
	}
	data, err := json.Marshal(inference.GenerateResponse{ToolCalls: []inference.ToolCall{call}, FinishReason: inference.FinishToolCalls})
	if err != nil {
		return true, e.fail(persistCtx, x.ID, StateWaitingForModel, "the call could not be encoded")
	}
	_, err = e.store.Transition(persistCtx, Transition{
		ExecutionID: x.ID, From: StateWaitingForModel, To: StateRunning,
		Event: EventModelResponded, Payload: data, Invocations: invocations,
	})
	return false, err
}
