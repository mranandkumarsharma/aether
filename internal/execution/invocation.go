package execution

import (
	"context"
	"slices"
	"time"

	"aether/internal/agent"
	"aether/internal/inference"
)

type InvocationState string

const (
	InvocationRequested  InvocationState = "REQUESTED"
	InvocationAuthorized InvocationState = "AUTHORIZED"
	InvocationRunning    InvocationState = "RUNNING"
	InvocationSucceeded  InvocationState = "SUCCEEDED"
	InvocationFailed     InvocationState = "FAILED"
	InvocationUnknown    InvocationState = "UNKNOWN"
	InvocationDenied     InvocationState = "DENIED"
)

var invocationTransitions = map[InvocationState][]InvocationState{
	InvocationRequested:  {InvocationAuthorized, InvocationDenied, InvocationFailed},
	InvocationAuthorized: {InvocationRunning, InvocationFailed},
	// RUNNING returns to AUTHORIZED only when a read-only call is repeated.
	InvocationRunning: {InvocationSucceeded, InvocationFailed, InvocationUnknown, InvocationAuthorized},
	// Only a person's reconciliation moves an invocation out of UNKNOWN.
	InvocationUnknown: {InvocationSucceeded, InvocationFailed},
}

// CanTransitionInvocation reports whether an invocation may change state.
func CanTransitionInvocation(from, to InvocationState) bool {
	return slices.Contains(invocationTransitions[from], to)
}

// Pending reports whether the invocation still needs to be run.
func (s InvocationState) Pending() bool {
	return s == InvocationRequested || s == InvocationAuthorized || s == InvocationRunning
}

// ToolInvocation is the durable record of one tool call.
type ToolInvocation struct {
	ID          string
	ExecutionID string
	// CallID is the model provider's identifier for the call.
	CallID string
	// Iteration is the model response that proposed it, starting at 1.
	Iteration int
	Ordinal   int
	Name      string
	Version   string
	Arguments string
	ReadOnly  bool
	State     InvocationState
	Output    string
	Error     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type InvocationUpdate struct {
	ExecutionID  string
	InvocationID string
	From         InvocationState
	To           InvocationState
	Output       string
	Error        string
}

// Call is one authorized request to run a tool.
type Call struct {
	InvocationID string
	ExecutionID  string
	Name         string
	Arguments    string
	// Precondition comes from the approval of a tool that changes things.
	Precondition string
}

// Tools is the Tool Runtime as the engine uses it. Invoke must enforce
// permissions and validation itself, whatever was checked before.
type Tools interface {
	Definitions(a agent.Agent) []inference.ToolDefinition
	// Info describes a registered tool. readOnly calls may be repeated after a
	// crash. needsApproval calls wait for a person; it is true for every tool
	// that is not read-only.
	Info(a agent.Agent, name string) (version string, readOnly, needsApproval, ok bool)
	// Guard says whether a tool's output is text from outside, and whether
	// this call of it is quiet: it may run without asking while an execution
	// holds such text. An unknown tool, or a call that is not valid, is
	// neither quiet nor from outside.
	Guard(a agent.Agent, name, arguments string) (outside, quiet bool)
	Permitted(a agent.Agent, name string) bool
	Validate(a agent.Agent, name, arguments string) error
	// Preview describes the change a call would make, for approval.
	Preview(ctx context.Context, a agent.Agent, name, arguments string) (summary, precondition string, err error)
	// Invoke runs a tool. Its error text is shown to the model. It returns
	// ErrOutcomeUnknown if a side effect may have happened.
	Invoke(ctx context.Context, a agent.Agent, c Call) (string, error)
}
