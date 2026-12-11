package execution

import "slices"

type State string

const (
	StateCreated            State = "CREATED"
	StateQueued             State = "QUEUED"
	StateRunning            State = "RUNNING"
	StateWaitingForModel    State = "WAITING_FOR_MODEL"
	StateWaitingForTool     State = "WAITING_FOR_TOOL"
	StateWaitingForApproval State = "WAITING_FOR_APPROVAL"
	StateCompleted          State = "COMPLETED"
	StateFailed             State = "FAILED"
	StateCancelled          State = "CANCELLED"
	StateRecoveryRequired   State = "RECOVERY_REQUIRED"
)

// transitions is the single definition of allowed state changes. Terminal
// states have no entry.
var transitions = map[State][]State{
	StateCreated: {StateQueued, StateFailed, StateCancelled},
	StateQueued:  {StateRunning, StateFailed, StateCancelled},
	StateRunning: {
		StateWaitingForModel, StateWaitingForTool, StateWaitingForApproval,
		StateCompleted, StateFailed, StateCancelled,
		StateQueued, StateRecoveryRequired,
	},
	StateWaitingForModel:    {StateRunning, StateQueued, StateFailed, StateCancelled, StateRecoveryRequired},
	StateWaitingForTool:     {StateRunning, StateQueued, StateFailed, StateCancelled, StateRecoveryRequired},
	StateWaitingForApproval: {StateRunning, StateWaitingForTool, StateFailed, StateCancelled, StateRecoveryRequired},
	StateRecoveryRequired:   {StateQueued, StateFailed, StateCancelled},
}

// CanTransition reports whether an execution may move from one state to another.
func CanTransition(from, to State) bool {
	return slices.Contains(transitions[from], to)
}

// Terminal reports whether no further transitions are possible.
func (s State) Terminal() bool {
	return s == StateCompleted || s == StateFailed || s == StateCancelled
}
