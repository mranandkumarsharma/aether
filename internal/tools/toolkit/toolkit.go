// Package toolkit defines what a tool is. Each kind of tool lives in its own
// package and returns Tool values; the runtime in package tools applies
// permission, validation, approval, and limits to all of them alike.
package toolkit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
	"unicode"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
)

// Need is the grant a built-in tool cannot work without.
type Need int

const (
	NeedsNothing Need = iota
	NeedsRead
	NeedsWrite
	NeedsHosts
	NeedsCommands
	NeedsSkills
)

// MaxOutput bounds what a tool returns to the model.
const MaxOutput = 8 << 10

// Param is one argument of a tool.
type Param struct {
	Name        string
	Kind        string // "string", "integer", "number", or "boolean"
	Description string
	Required    bool
}

// Args holds validated values: string, int64, float64, or bool.
type Args map[string]any

// Tool describes one tool and how to run it.
type Tool struct {
	Name        string
	Version     string
	Description string
	Params      []Param
	// ReadOnly tools may be repeated after a crash. Any other tool needs
	// approval for each call, and is never repeated automatically.
	ReadOnly  bool
	Timeout   time.Duration
	MaxOutput int
	Run       func(ctx context.Context, a agent.Agent, args Args, c execution.Call) (string, error)
	Needs     Need
	// Ask requires approval for a read-only tool in some configurations.
	Ask func(a agent.Agent) bool
	// Context adds what this agent may use to the description.
	Context func(a agent.Agent) string
	// Schema and Validate replace Params for tools with their own JSON Schema.
	Schema   json.RawMessage
	Validate func(raw string) (Args, error)
	// Preview is required for tools that need approval.
	Preview func(a agent.Agent, args Args) (summary, precondition string, err error)
	// Outside tools give text that came from outside: a mail, a web page,
	// another program's reply. Once an execution holds such text, each of
	// its calls that is not Quiet asks first, since the text may carry
	// instructions aimed at the agent.
	Outside bool
	// Quiet tools change nothing and send nothing off this Mac, so they run
	// without asking even while an execution holds text from outside.
	Quiet bool
	// Loud, for a quiet tool, says a call sends something off the Mac after
	// all, such as a notification also sent to the phone: that call is not
	// quiet.
	Loud func(args Args) bool
}

// NeedsApproval reports whether each call must be approved by a person.
func (t Tool) NeedsApproval(a agent.Agent) bool {
	return !t.ReadOnly || (t.Ask != nil && t.Ask(a))
}

// Hash identifies content, for preconditions and pinning.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Hidden reports characters that would make a change look different from what
// it is when shown for approval.
func Hidden(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

// Truncate shortens s to at most limit bytes on a character boundary.
func Truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// Summarize shows a call exactly. The runtime reveals disguising characters.
func Summarize(heading string, args Args) (string, error) {
	data, err := json.MarshalIndent(map[string]any(args), "", "  ")
	if err != nil {
		return "", errors.New("arguments cannot be shown")
	}
	return heading + "\n" + string(data), nil
}
