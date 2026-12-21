package execution

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"aether/internal/agent"
	"aether/internal/inference"
)

// ErrInvalidChat refuses chat settings Aether cannot use.
var ErrInvalidChat = errors.New("invalid chat settings")

// ChatSettings are a chat's own: a model in place of the agent's, and notes
// added to its instructions. The agent itself does not change.
type ChatSettings struct {
	Model string
	Notes string
}

const (
	maxChatNotes = 4000
	// The turns before the current one that the model sees, newest kept.
	maxEarlierTurns = 20
	maxEarlierBytes = 48 << 10
)

// CheckChatSettings refuses a model Aether cannot use, or notes too long.
func (e *Engine) CheckChatSettings(s ChatSettings) error {
	if len(s.Notes) > maxChatNotes {
		return fmt.Errorf("%w: notes may be at most %d characters", ErrInvalidChat, maxChatNotes)
	}
	if s.Model == "" {
		return nil
	}
	provider, _, err := agent.Agent{Model: s.Model}.ModelRef()
	if err != nil {
		return fmt.Errorf("%w: model must have the form provider:model", ErrInvalidChat)
	}
	if _, err := e.providers.Get(provider); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidChat, err)
	}
	return nil
}

// StartChat begins a chat with an agent: a session of its own, and its first
// turn, queued.
func (e *Engine) StartChat(ctx context.Context, agentID, message string, settings ChatSettings) (Session, Execution, error) {
	if err := e.CheckChatSettings(settings); err != nil {
		return Session{}, Execution{}, err
	}
	s, x, err := e.Prepare(ctx, agentID, message)
	if err != nil {
		return Session{}, Execution{}, err
	}
	// The model is fixed when the chat starts: the one asked for, or the
	// agent's own now, so that a later change to the agent leaves it as it is.
	if settings.Model == "" {
		a, err := e.store.GetAgent(ctx, agentID)
		if err != nil {
			return Session{}, Execution{}, err
		}
		settings.Model = a.Model
	}
	s.Chat, s.Title, s.Model, s.Notes, s.UpdatedAt = true, titleOf(message), settings.Model, settings.Notes, s.CreatedAt
	if err := e.store.CreateExecution(ctx, s, x); err != nil {
		return Session{}, Execution{}, fmt.Errorf("start chat: %w", err)
	}
	return s, x, nil
}

// Reply adds a turn to a chat, with the agent's current version. It returns
// ErrConflict while the last answer is unfinished.
func (e *Engine) Reply(ctx context.Context, sessionID, message string) (Execution, error) {
	s, err := e.store.GetSession(ctx, sessionID)
	if err != nil {
		return Execution{}, err
	}
	if !s.Chat {
		return Execution{}, ErrNotFound
	}
	_, x, err := e.Prepare(ctx, s.AgentID, message)
	if err != nil {
		return Execution{}, err
	}
	x.SessionID = s.ID
	if err := e.store.AddTurn(ctx, x); err != nil {
		return Execution{}, err
	}
	return x, nil
}

// titleOf names a chat after the first line of its first message.
func titleOf(message string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(message), "\n")
	if r := []rune(strings.TrimSpace(line)); len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return strings.TrimSpace(line)
}

// chatContext is what a turn of a chat adds to a model request: its model and
// notes, and the turns answered before it.
func (e *Engine) chatContext(ctx context.Context, x Execution, a *agent.Agent) ([]inference.Message, error) {
	s, err := e.store.GetSession(ctx, x.SessionID)
	if err != nil || !s.Chat {
		return nil, err
	}
	if s.Model != "" {
		a.Model = s.Model
	}
	if s.Notes != "" {
		a.Instructions = strings.TrimSpace(a.Instructions + "\n\nFor this conversation:\n" + s.Notes)
	}
	turns, err := e.store.ListSessionExecutions(ctx, x.SessionID)
	if err != nil {
		return nil, err
	}
	var pairs [][2]string
	for _, t := range turns {
		// Turns are added only once the one before has finished, so every
		// turn before this one is earlier.
		if t.ID == x.ID {
			break
		}
		if t.State == StateCompleted && t.Output != "" {
			pairs = append(pairs, [2]string{t.Input, t.Output})
		}
	}
	// The newest turns are kept, within a count and a size.
	if len(pairs) > maxEarlierTurns {
		pairs = pairs[len(pairs)-maxEarlierTurns:]
	}
	size := 0
	first := len(pairs)
	for first > 0 && size+len(pairs[first-1][0])+len(pairs[first-1][1]) <= maxEarlierBytes {
		first--
		size += len(pairs[first][0]) + len(pairs[first][1])
	}
	var out []inference.Message
	for _, p := range pairs[first:] {
		out = append(out, inference.Message{Role: inference.RoleUser, Text: p[0]},
			inference.Message{Role: inference.RoleAssistant, Text: p[1]})
	}
	return out, nil
}
