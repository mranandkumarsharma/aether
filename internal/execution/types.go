package execution

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"aether/internal/agent"
)

var (
	ErrNotFound         = errors.New("execution not found")
	ErrApprovalNotFound = errors.New("approval not found")
	ErrToolNotFound     = errors.New("tool invocation not found")
	// ErrConflict means the execution was not in the expected state.
	ErrConflict          = errors.New("execution state conflict")
	ErrInvalidTransition = errors.New("invalid execution state transition")
)

// Source is what a run was part of: a chat (ID is the chat's, Name its title)
// or a workflow run (ID is the run's, Name the workflow's). A run with no
// source was started on its own, through the API or the command line.
type Source struct {
	Kind string
	ID   string
	Name string
}

const (
	SourceChat     = "chat"
	SourceWorkflow = "workflow"
)

// ChatHit is a chat as History lists it: how many turns it has, and the text
// of its latest turn that matched a search (or its latest turn, with none).
type ChatHit struct {
	Session
	Turns int
	Match string
}

type Session struct {
	ID        string
	AgentID   string
	CreatedAt time.Time
	// Chat says the session is a conversation: each turn is an execution,
	// and the model sees the turns before it. The rest applies to chats.
	Chat  bool
	Title string
	// Model, when set, is used in place of the agent's, as provider:model.
	Model string
	// Notes are added to the agent's instructions.
	Notes     string
	UpdatedAt time.Time
	// Archived chats are left out of the chat list until asked for.
	Archived bool
}

// Script is a single tool call made with no model, which a workflow step uses
// to run one tool of an agent. Everything else about the execution is as usual:
// the agent's permissions, approvals, limits, and recovery all apply.
type Script struct {
	Tool      string
	Arguments string
}

type Execution struct {
	ID           string
	AgentID      string
	AgentVersion int
	SessionID    string
	State        State
	Input        string
	Output       string
	Error        string
	// Script is set when the execution calls one tool and no model.
	Script Script
	// Held is set when the execution starts holding text from outside, such
	// as a workflow step given what an earlier step read; see Engine.Holds.
	Held      bool
	CreatedAt time.Time
	UpdatedAt time.Time
	// StartedAt is when the execution first ran. It is zero before then and is
	// not reset by recovery, so the duration limit survives restarts.
	StartedAt time.Time
	// Paused is time spent waiting for a person, which the limit excludes.
	Paused time.Duration
}

type EventType string

const (
	EventCreated          EventType = "execution.created"
	EventQueued           EventType = "execution.queued"
	EventStarted          EventType = "execution.started"
	EventModelRequested   EventType = "model.requested"
	EventModelResponded   EventType = "model.responded"
	EventCompleted        EventType = "execution.completed"
	EventFailed           EventType = "execution.failed"
	EventCancelled        EventType = "execution.cancelled"
	EventRecovered        EventType = "execution.recovered"
	EventRecoveryRequired EventType = "execution.recovery_required"
	EventWaitingForTool   EventType = "execution.waiting_for_tool"
	EventToolsCompleted   EventType = "execution.tools_completed"
	EventToolRequested    EventType = "tool.requested"
	EventToolReconciled   EventType = "tool.reconciled"
	EventApprovalWanted   EventType = "approval.requested"
	EventApprovalGranted  EventType = "approval.approved"
	EventApprovalDenied   EventType = "approval.denied"
)

// EventSchemaVersion is the payload version written with new events.
const EventSchemaVersion = 1

type Event struct {
	ExecutionID   string
	Sequence      int64
	Type          EventType
	SchemaVersion int
	Payload       json.RawMessage
	CreatedAt     time.Time
}

// Transition is one atomic state change and the event that records it.
type Transition struct {
	ExecutionID string
	From        State
	To          State
	Event       EventType
	// Payload is the event's JSON payload. Nil means an empty object.
	Payload json.RawMessage
	Output  string
	Error   string
	// Invocations are recorded atomically with the transition.
	Invocations []ToolInvocation
	// Approval is recorded atomically with the transition.
	Approval *Approval
}

// Store persists executions and their events.
type Store interface {
	// CreateExecution atomically stores a session, a QUEUED execution, and its
	// created and queued events.
	CreateExecution(ctx context.Context, s Session, e Execution) error
	GetExecution(ctx context.Context, id string) (Execution, error)
	// ListExecutions returns executions in any of the states, oldest first.
	ListExecutions(ctx context.Context, states ...State) ([]Execution, error)
	// Transition applies t only if the execution is still in t.From, and
	// returns ErrConflict otherwise.
	Transition(ctx context.Context, t Transition) (Execution, error)
	// UpdateInvocation changes a tool invocation of an execution that is
	// WAITING_FOR_TOOL, and records the event. It returns ErrConflict if
	// either record is not in the expected state.
	UpdateInvocation(ctx context.Context, u InvocationUpdate) error
	GetApproval(ctx context.Context, id string) (Approval, error)
	// ApprovalFor returns the approval of an invocation, if there is one.
	ApprovalFor(ctx context.Context, invocationID string) (Approval, bool, error)
	// Decide atomically settles a pending approval, authorizes or denies its
	// invocation, and queues the execution.
	Decide(ctx context.Context, approvalID string, approve bool) (Approval, error)
	// ApproveByRule records an approval a rule gave, and authorizes its
	// call, without the execution stopping.
	ApproveByRule(ctx context.Context, a Approval, ruleID string) error
	// ExpireApprovals denies, with why, the approvals still pending that were
	// asked for before a time.
	ExpireApprovals(ctx context.Context, before time.Time, why string) ([]Approval, error)
	// Reconcile atomically settles an UNKNOWN invocation, and queues the
	// execution if it was waiting only for that.
	Reconcile(ctx context.Context, invocationID string, succeeded bool) (ToolInvocation, error)
	// CalledTools is ListInvocations with name, arguments and state only.
	CalledTools(ctx context.Context, executionID string) ([]ToolInvocation, error)
	// ListInvocations returns invocations in the order they were requested.
	ListInvocations(ctx context.Context, executionID string) ([]ToolInvocation, error)
	// ListEvents returns events with a sequence greater than after, in order.
	ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]Event, error)
	// ListEventsByType returns every event of one type, in order.
	ListEventsByType(ctx context.Context, executionID string, t EventType) ([]Event, error)
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
	GetSession(ctx context.Context, id string) (Session, error)
	// ListSessionExecutions returns a session's executions, oldest first.
	ListSessionExecutions(ctx context.Context, sessionID string) ([]Execution, error)
	// AddTurn stores a QUEUED execution in an existing chat, and returns
	// ErrConflict while an earlier turn of the chat is unfinished.
	AddTurn(ctx context.Context, x Execution) error
}
