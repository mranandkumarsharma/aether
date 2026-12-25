package execution

import (
	"context"
	"errors"

	"aether/internal/agent"
)

// Text from outside (a mail, a web page, another program's reply) may carry
// instructions aimed at the agent. While an execution holds such text, each
// of its calls that is not quiet asks a person first, even one that would
// otherwise run by itself. Nothing here needs saving apart from Held: what an
// execution read is in its tool calls, so a restart decides the same way.

// Holds reports whether an execution holds text from outside: it started
// holding it, a tool it called gave some, or, in a chat, an earlier turn
// held some. Once true it stays true. An execution not yet stored, such as a
// workflow step being started in the same move, has read nothing.
func (e *Engine) Holds(ctx context.Context, executionID string) (bool, error) {
	x, err := e.store.GetExecution(ctx, executionID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	a, err := e.store.GetAgent(ctx, x.AgentID)
	if err != nil {
		return false, err
	}
	return e.holds(ctx, x, a)
}

func (e *Engine) holds(ctx context.Context, x Execution, a agent.Agent) (bool, error) {
	if held, err := e.readOutside(ctx, x, a); held || err != nil {
		return held, err
	}
	s, err := e.store.GetSession(ctx, x.SessionID)
	if err != nil || !s.Chat {
		return false, err
	}
	turns, err := e.store.ListSessionExecutions(ctx, x.SessionID)
	if err != nil {
		return false, err
	}
	for _, t := range turns {
		if t.ID == x.ID {
			break
		}
		if held, err := e.readOutside(ctx, t, a); held || err != nil {
			return held, err
		}
	}
	return false, nil
}

// readOutside reports whether an execution started holding text from outside
// or got some from one of its own calls.
func (e *Engine) readOutside(ctx context.Context, x Execution, a agent.Agent) (bool, error) {
	if x.Held {
		return true, nil
	}
	calls, err := e.store.CalledTools(ctx, x.ID)
	if err != nil {
		return false, err
	}
	for _, c := range calls {
		// A call that may have run may have brought text in. So may one that
		// failed: the model is shown the error, which an MCP server writes.
		switch c.State {
		case InvocationSucceeded, InvocationRunning, InvocationUnknown, InvocationFailed:
		default:
			continue
		}
		if outside, _ := e.tools.Guard(a, c.Name, c.Arguments); outside {
			return true, nil
		}
	}
	return false, nil
}

// heldNote begins the summary of an approval asked for only because the
// execution holds text from outside.
const heldNote = "Asked because this run has read text from outside (a mail, a web page, or another program's reply), which may hold instructions that are not yours.\n\n"
