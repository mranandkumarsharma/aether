package execution

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"aether/internal/agent"
)

var (
	ErrNotFound = errors.New("execution not found")
	// ErrConflict means the execution was not in the expected state.
	ErrConflict          = errors.New("execution state conflict")
	ErrInvalidTransition = errors.New("invalid execution state transition")
)

type Session struct {
	ID        string
	AgentID   string
	CreatedAt time.Time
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
	CreatedAt    time.Time
	UpdatedAt    time.Time
	// StartedAt is when the execution first ran. It is zero before then and is
	// not reset by recovery, so the duration limit survives restarts.
	StartedAt time.Time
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
	// ListInvocations returns invocations in the order they were requested.
	ListInvocations(ctx context.Context, executionID string) ([]ToolInvocation, error)
	// ListEvents returns events with a sequence greater than after, in order.
	ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]Event, error)
	// ListEventsByType returns every event of one type, in order.
	ListEventsByType(ctx context.Context, executionID string, t EventType) ([]Event, error)
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
}
