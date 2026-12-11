package execution

import (
	"context"
	"fmt"
)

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
