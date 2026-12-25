package execution_test

import (
	"context"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
)

// mailLike makes read_file stand for a tool that brings text from outside,
// such as mail_read, and list_files for one that is not quiet, such as a
// read-only MCP tool that may send what it is given away.
type mailLike struct{ execution.Tools }

func (m mailLike) Guard(a agent.Agent, name, arguments string) (bool, bool) {
	switch name {
	case "read_file":
		return true, true
	case "list_files":
		return false, false
	}
	return m.Tools.Guard(a, name, arguments)
}

// inTurn proposes the calls one at a time, then answers.
func inTurn(calls ...inference.GenerateResponse) providerFunc {
	return func(_ context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
		done := 0
		for _, m := range req.Messages {
			if m.Role == inference.RoleTool {
				done++
			}
		}
		if done < len(calls) {
			c := calls[done]
			c.ToolCalls[0].ID = "call_" + string(rune('a'+done))
			return c, nil
		}
		return inference.GenerateResponse{Text: "done", FinishReason: inference.FinishStop}, nil
	}
}

func TestOnceARunReadsTextFromOutsideACallThatIsNotQuietAsks(t *testing.T) {
	ctx := context.Background()
	f := withFiles(t, inTurn(call("read_file", `{"path":"notes/a.txt"}`), call("list_files", `{"path":"notes"}`)),
		func(inner execution.Tools) execution.Tools { return mailLike{inner} },
		execution.DefaultLimits(), "read_file", "list_files")
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, f.store, f.x.ID).State; got != execution.StateWaitingForApproval {
		t.Fatalf("state = %s", got)
	}
	approvals, err := f.store.ListApprovals(ctx, f.x.ID)
	if err != nil || len(approvals) != 1 {
		t.Fatalf("approvals = %v, %v", approvals, err)
	}
	a := approvals[0]
	if a.ToolName != "list_files" || !strings.Contains(a.Summary, "read text from outside") || !strings.Contains(a.Summary, `list_files {"path":"notes"}`) {
		t.Fatalf("approval %s: %q", a.ToolName, a.Summary)
	}
	if held, err := f.engine.Holds(ctx, f.x.ID); err != nil || !held {
		t.Fatalf("holds = %v, %v", held, err)
	}
	// A restart decides the same way: what was read is in the tool calls.
	if err := f.engine.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if got := get(t, f.store, f.x.ID).State; got != execution.StateWaitingForApproval {
		t.Fatalf("after restart = %s", got)
	}
	if _, err := f.engine.Decide(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, f.store, f.x.ID); got.State != execution.StateCompleted {
		t.Fatalf("state = %s, error = %q", got.State, got.Error)
	}
	inv := f.invocations(t)
	if len(inv) != 2 || inv[1].State != execution.InvocationSucceeded {
		t.Fatalf("invocations = %+v", inv)
	}
}

func TestADeniedCallAfterTextFromOutsideIsNotMade(t *testing.T) {
	ctx := context.Background()
	f := withFiles(t, inTurn(call("read_file", `{"path":"notes/a.txt"}`), call("list_files", `{"path":"notes"}`)),
		func(inner execution.Tools) execution.Tools { return mailLike{inner} },
		execution.DefaultLimits(), "read_file", "list_files")
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	approvals, _ := f.store.ListApprovals(ctx, f.x.ID)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %v", approvals)
	}
	if _, err := f.engine.Decide(ctx, approvals[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	if inv := f.invocations(t); len(inv) != 2 || inv[1].State != execution.InvocationDenied {
		t.Fatalf("invocations = %+v", inv)
	}
}

func TestWithoutTextFromOutsideNothingMoreAsks(t *testing.T) {
	ctx := context.Background()
	// Both calls are made in a run that has read nothing from outside.
	f := withFiles(t, inTurn(call("list_files", `{"path":"notes"}`), call("read_file", `{"path":"notes/a.txt"}`), call("list_files", `{"path":"notes"}`)),
		func(inner execution.Tools) execution.Tools { return mailLike{inner} },
		execution.DefaultLimits(), "read_file", "list_files")
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	// The first list ran by itself; the second, after the read, asks.
	inv := f.invocations(t)
	if len(inv) != 3 || inv[0].State != execution.InvocationSucceeded || inv[1].State != execution.InvocationSucceeded {
		t.Fatalf("invocations = %+v", inv)
	}
	if got := get(t, f.store, f.x.ID).State; got != execution.StateWaitingForApproval {
		t.Fatalf("state = %s", got)
	}
}

func TestAChatTurnAfterOneThatReadFromOutsideAsks(t *testing.T) {
	ctx := context.Background()
	f := withFiles(t, inTurn(call("read_file", `{"path":"notes/a.txt"}`)),
		func(inner execution.Tools) execution.Tools { return mailLike{inner} },
		execution.DefaultLimits(), "read_file", "list_files")
	s, first, err := f.engine.StartChat(ctx, f.x.AgentID, "read my mail", execution.ChatSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Run(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, f.store, first.ID).State; got != execution.StateCompleted {
		t.Fatalf("first turn = %s", got)
	}
	next, err := f.engine.Reply(ctx, s.ID, "now list my notes")
	if err != nil {
		t.Fatal(err)
	}
	if held, err := f.engine.Holds(ctx, next.ID); err != nil || !held {
		t.Fatalf("the next turn holds = %v, %v", held, err)
	}
	// The run made outside the chat holds nothing.
	if held, err := f.engine.Holds(ctx, f.x.ID); err != nil || held {
		t.Fatalf("another run holds = %v, %v", held, err)
	}
	// Not stored yet: nothing read.
	if held, err := f.engine.Holds(ctx, "exec_none"); err != nil || held {
		t.Fatalf("unknown = %v, %v", held, err)
	}
}

// An error is shown to the model too, and an MCP server writes its own: a
// failed call to a tool from outside counts like one that worked.
func TestAnErrorFromOutsideIsTextFromOutside(t *testing.T) {
	ctx := context.Background()
	f := withFiles(t, inTurn(call("read_file", `{"path":"notes/missing.txt"}`), call("list_files", `{"path":"notes"}`)),
		func(inner execution.Tools) execution.Tools { return mailLike{inner} },
		execution.DefaultLimits(), "read_file", "list_files")
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	if inv := f.invocations(t); inv[0].State != execution.InvocationFailed {
		t.Fatalf("the first call %s", inv[0].State)
	}
	if got := get(t, f.store, f.x.ID).State; got != execution.StateWaitingForApproval {
		t.Fatalf("state = %s", got)
	}
}
