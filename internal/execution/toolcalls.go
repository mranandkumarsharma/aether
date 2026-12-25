package execution

import (
	"context"
	"errors"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/id"
	"aether/internal/inference"
)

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
func (e *Engine) runTools(ctx, callCtx context.Context, x Execution, a agent.Agent, pending []ToolInvocation) (done bool, err error) {
	executionID := x.ID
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
		if done, err := e.runTool(ctx, callCtx, x, a, i); err != nil || done {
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
func (e *Engine) runTool(ctx, callCtx context.Context, x Execution, a agent.Agent, i ToolInvocation) (stop bool, err error) {
	state := i.State
	move := func(ctx context.Context, to InvocationState, output, message string) error {
		if len(message) > maxErrorBytes {
			message = strings.ToValidUTF8(message[:maxErrorBytes], "")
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
	// While the execution holds text from outside, only quiet calls run by
	// themselves. A workflow's tool step is exempt: a person wrote its call,
	// and no model chose it.
	held := false
	if _, quiet := e.tools.Guard(a, i.Name, i.Arguments); !ask && !quiet && x.Script.Tool == "" {
		if held, err = e.holds(ctx, x, a); err != nil {
			return false, err
		}
		ask = held
	}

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
			if held {
				summary = heldNote + summary
			}
			rule, err := e.ruleFor(ctx, x, a, i, held)
			if err != nil {
				return false, err
			}
			if rule == "" {
				return true, e.requestApproval(ctx, i, summary, precondition)
			}
			err = e.store.ApproveByRule(ctx, Approval{
				ID: id.New("appr"), ExecutionID: i.ExecutionID, InvocationID: i.ID, ToolName: i.Name,
				Arguments: i.Arguments, Summary: "Allowed by your rule " + rule + ".\n\n" + summary, Precondition: precondition,
			}, rule)
			if err != nil {
				return false, err
			}
			state = InvocationAuthorized
		} else if err := move(ctx, InvocationAuthorized, "", ""); err != nil {
			return false, err
		}
	}

	call := Call{InvocationID: i.ID, ExecutionID: i.ExecutionID, Name: i.Name, Arguments: i.Arguments}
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

// ruleFor gives the rule that lets a call run without asking, or "". No rule
// is used for an agent's call in a run that holds text from outside: what it
// read may be steering it. A workflow's tool step, which a person wrote, may
// use one.
func (e *Engine) ruleFor(ctx context.Context, x Execution, a agent.Agent, i ToolInvocation, held bool) (string, error) {
	if e.rules == nil || held {
		return "", nil
	}
	if x.Script.Tool == "" {
		holds, err := e.holds(ctx, x, a)
		if err != nil || holds {
			return "", err
		}
	}
	return e.rules.Allow(ctx, a.Name, i.Name, i.Arguments)
}
