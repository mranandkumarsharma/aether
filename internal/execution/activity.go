package execution

import "time"

// RunSummary is what counting runs needs of one run: whose it was, where it
// got to, and when.
type RunSummary struct {
	AgentID   string
	State     State
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TokenUse is the tokens of one model answer.
type TokenUse struct {
	At     time.Time
	Input  int
	Output int
}
