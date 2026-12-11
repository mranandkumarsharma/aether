package execution

import (
	"context"
	"errors"
	"time"
)

type ApprovalState string

const (
	ApprovalPending   ApprovalState = "PENDING"
	ApprovalApproved  ApprovalState = "APPROVED"
	ApprovalDenied    ApprovalState = "DENIED"
	ApprovalCancelled ApprovalState = "CANCELLED"
)

// ErrOutcomeUnknown is returned by a tool when its side effect may or may not
// have happened.
var ErrOutcomeUnknown = errors.New("the outcome of this operation is unknown")

// Approval is a request for a person to allow one tool invocation. It is bound
// to that invocation, its arguments, and the state of what it would change.
type Approval struct {
	ID           string
	ExecutionID  string
	InvocationID string
	ToolName     string
	Arguments    string
	// Summary describes the change. It is written by the Tool Runtime, never
	// by the model.
	Summary string
	// Precondition must still hold when the approved tool runs.
	Precondition string
	State        ApprovalState
	CreatedAt    time.Time
	DecidedAt    time.Time
}

// Decide approves or denies a pending request and queues its execution.
func (e *Engine) Decide(ctx context.Context, approvalID string, approve bool) (Approval, error) {
	return e.store.Decide(ctx, approvalID, approve)
}

// Reconcile records what a person found out about an UNKNOWN invocation. It
// never runs the tool. The execution resumes once nothing is left unknown.
func (e *Engine) Reconcile(ctx context.Context, invocationID string, succeeded bool) (ToolInvocation, error) {
	return e.store.Reconcile(ctx, invocationID, succeeded)
}
