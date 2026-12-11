package execution

import "testing"

func TestTransitions(t *testing.T) {
	cases := []struct {
		from, to State
		want     bool
	}{
		{StateQueued, StateRunning, true},
		{StateRunning, StateWaitingForModel, true},
		{StateWaitingForModel, StateRunning, true},
		{StateWaitingForModel, StateQueued, true},
		{StateRunning, StateCompleted, true},
		{StateRecoveryRequired, StateQueued, true},
		{StateQueued, StateCompleted, false},
		{StateWaitingForModel, StateCompleted, false},
		{StateWaitingForTool, StateQueued, true},
		{StateWaitingForTool, StateCompleted, false},
		{StateCompleted, StateRunning, false},
		{StateFailed, StateQueued, false},
		{StateCancelled, StateRunning, false},
	}
	for _, c := range cases {
		if got := CanTransition(c.from, c.to); got != c.want {
			t.Errorf("CanTransition(%s, %s) = %v, want %v", c.from, c.to, got, c.want)
		}
	}
	for from := range transitions {
		if from.Terminal() {
			t.Errorf("terminal state %s has transitions", from)
		}
	}
}
