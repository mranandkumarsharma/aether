package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"aether/internal/execution"
	"aether/internal/memory"
)

// chatStore is what chats need.
type chatStore interface {
	IsCurrentAgent(ctx context.Context, id string) (bool, error)
	ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error)
	GetSession(ctx context.Context, id string) (execution.Session, error)
	ListChats(ctx context.Context, limit int) ([]execution.Session, error)
	SearchChats(ctx context.Context, q string, archived bool, limit int) ([]execution.ChatHit, error)
	UpdateChat(ctx context.Context, s execution.Session) error
	DeleteChat(ctx context.Context, id string, forget bool) error
	ChatMemories(ctx context.Context, id string) ([]memory.Memory, error)
	ListSessionExecutions(ctx context.Context, sessionID string) ([]execution.Execution, error)
}

// Chat is a conversation with an agent, with settings of its own.
type Chat struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	Title   string `json:"title"`
	// Model, when set, is used in place of the agent's.
	Model string `json:"model,omitempty"`
	// Notes are added to the agent's instructions.
	Notes     string    `json:"notes,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Archived chats are listed only when asked for; a new message brings
	// one back.
	Archived bool `json:"archived,omitempty"`
	// Turns and Match are given when chats are listed: how many messages it
	// has, and a piece of the latest one that matched the search (or the
	// latest, with no search).
	Turns int    `json:"turns,omitempty"`
	Match string `json:"match,omitempty"`
}

// ChatList is the chats, the most recently used first.
type ChatList struct {
	Chats []Chat `json:"chats"`
}

// NewChat starts a chat with its first message.
type NewChat struct {
	AgentID string `json:"agent_id"`
	Message string `json:"message"`
	Model   string `json:"model"`
	Notes   string `json:"notes"`
}

// ChatTurn is a chat with one of its turns, as made.
type ChatTurn struct {
	Chat Chat      `json:"chat"`
	Turn Execution `json:"turn"`
}

// ChatDetail is a chat with every turn, oldest first.
type ChatDetail struct {
	Chat  Chat        `json:"chat"`
	Turns []Execution `json:"turns"`
}

// ChatMessage is the next message of a chat.
type ChatMessage struct {
	Message string `json:"message"`
}

// ChatChange changes a chat; what is absent stays.
type ChatChange struct {
	Title *string `json:"title,omitempty"`
	Model *string `json:"model,omitempty"`
	Notes *string `json:"notes,omitempty"`
	// Archived puts the chat away, or brings it back.
	Archived *bool `json:"archived,omitempty"`
}

const maxChats = 200

func toChat(s execution.Session) Chat {
	return Chat{ID: s.ID, AgentID: s.AgentID, Title: s.Title, Model: s.Model, Notes: s.Notes, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, Archived: s.Archived}
}

type chatAPI struct {
	replier
	store     chatStore
	engine    Engine
	scheduler Scheduler
}

func (h *chatAPI) routes() []route {
	return []route{
		{"GET /v1/chats", h.list, true},
		{"POST /v1/chats", h.start, true},
		{"GET /v1/chats/{id}", h.get, true},
		{"PATCH /v1/chats/{id}", h.change, true},
		{"DELETE /v1/chats/{id}", h.remove, true},
		{"GET /v1/chats/{id}/memories", h.memories, true},
		{"POST /v1/chats/{id}/messages", h.reply, true},
	}
}

// list returns chats, the most recently used first. With q, only those whose
// title or any message has the words. Archived chats are left out, unless
// archived=true, which lists only them.
func (h *chatAPI) list(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, ok := h.listLimit(w, r, maxChats)
	if !ok {
		return
	}
	all, err := h.store.SearchChats(r.Context(), q, r.URL.Query().Get("archived") == "true", limit)
	if err != nil {
		h.error(w, err)
		return
	}
	out := ChatList{Chats: make([]Chat, 0, len(all))}
	for _, hit := range all {
		c := toChat(hit.Session)
		c.Turns, c.Match = hit.Turns, snippet(hit.Match, q)
		out.Chats = append(out.Chats, c)
	}
	h.respond(w, http.StatusOK, out)
}

// snippet is a short, one-line piece of text around the first place it has
// the words, or its start. It counts characters, not bytes, so that a cut
// never splits one.
func snippet(text, q string) string {
	r := []rune(strings.Join(strings.Fields(text), " "))
	const before, size = 50, 160
	start := 0
	if q != "" {
		lower, want := []rune(strings.ToLower(string(r))), []rune(strings.ToLower(q))
		if len(lower) == len(r) {
			for i := 0; i+len(want) <= len(lower); i++ {
				if string(lower[i:i+len(want)]) == string(want) {
					start = max(0, i-before)
					break
				}
			}
		}
	}
	end := min(len(r), start+size)
	out := string(r[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

// roomInQueue refuses new work while too much waits to run.
func (h *chatAPI) roomInQueue(w http.ResponseWriter, r *http.Request) bool {
	queued, err := h.store.ListExecutions(r.Context(), execution.StateQueued)
	if err != nil {
		h.error(w, err)
		return false
	}
	if len(queued) >= maxQueued {
		h.fail(w, http.StatusTooManyRequests, "queue_full", "too many executions are waiting to run")
		return false
	}
	return true
}

func (h *chatAPI) start(w http.ResponseWriter, r *http.Request) {
	var req NewChat
	if !h.decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		h.fail(w, http.StatusBadRequest, "invalid_request", "message is required")
		return
	}
	if current, err := h.store.IsCurrentAgent(r.Context(), req.AgentID); err != nil {
		h.error(w, err)
		return
	} else if !current {
		h.fail(w, http.StatusConflict, "conflict", "that version of the agent has been replaced")
		return
	}
	if !h.roomInQueue(w, r) {
		return
	}
	s, x, err := h.engine.StartChat(r.Context(), req.AgentID, req.Message, execution.ChatSettings{Model: req.Model, Notes: req.Notes})
	if err != nil {
		h.error(w, err)
		return
	}
	h.scheduler.Wake()
	h.respond(w, http.StatusAccepted, ChatTurn{Chat: toChat(s), Turn: toExecution(x)})
}

// chat returns a chat, or answers 404 for anything else.
func (h *chatAPI) chat(w http.ResponseWriter, r *http.Request) (execution.Session, bool) {
	s, err := h.store.GetSession(r.Context(), r.PathValue("id"))
	if err == nil && !s.Chat {
		err = execution.ErrNotFound
	}
	if err != nil {
		if errors.Is(err, execution.ErrNotFound) {
			h.fail(w, http.StatusNotFound, "not_found", "no such chat")
		} else {
			h.error(w, err)
		}
		return execution.Session{}, false
	}
	return s, true
}

func (h *chatAPI) get(w http.ResponseWriter, r *http.Request) {
	s, ok := h.chat(w, r)
	if !ok {
		return
	}
	turns, err := h.store.ListSessionExecutions(r.Context(), s.ID)
	if err != nil {
		h.error(w, err)
		return
	}
	out := ChatDetail{Chat: toChat(s), Turns: make([]Execution, 0, len(turns))}
	for _, x := range turns {
		out.Turns = append(out.Turns, toExecution(x))
	}
	h.respond(w, http.StatusOK, out)
}

func (h *chatAPI) change(w http.ResponseWriter, r *http.Request) {
	var req ChatChange
	if !h.decode(w, r, &req) {
		return
	}
	s, ok := h.chat(w, r)
	if !ok {
		return
	}
	if req.Title != nil {
		if s.Title = strings.TrimSpace(*req.Title); s.Title == "" || len([]rune(s.Title)) > 80 {
			h.fail(w, http.StatusBadRequest, "invalid_request", "a title is 1 to 80 characters")
			return
		}
	}
	// A chat's model is fixed once it starts; another model is a new chat.
	if req.Model != nil && *req.Model != s.Model {
		h.fail(w, http.StatusConflict, "model_fixed", "a chat keeps the model it started with; start a new chat to use another")
		return
	}
	if req.Notes != nil {
		s.Notes = *req.Notes
	}
	if req.Archived != nil {
		s.Archived = *req.Archived
	}
	if err := h.engine.CheckChatSettings(execution.ChatSettings{Model: s.Model, Notes: s.Notes}); err != nil {
		h.error(w, err)
		return
	}
	if err := h.store.UpdateChat(r.Context(), s); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, toChat(s))
}

// remove deletes a chat and its turns, once none is still at work or
// waiting for a person. With ?forget=true, what its turns saved to the
// agent's memory goes too.
func (h *chatAPI) remove(w http.ResponseWriter, r *http.Request) {
	if err := h.store.DeleteChat(r.Context(), r.PathValue("id"), r.URL.Query().Get("forget") == "true"); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *chatAPI) reply(w http.ResponseWriter, r *http.Request) {
	var req ChatMessage
	if !h.decode(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		h.fail(w, http.StatusBadRequest, "invalid_request", "message is required")
		return
	}
	s, ok := h.chat(w, r)
	if !ok || !h.roomInQueue(w, r) {
		return
	}
	x, err := h.engine.Reply(r.Context(), s.ID, req.Message)
	if err != nil {
		h.error(w, err)
		return
	}
	h.scheduler.Wake()
	h.respond(w, http.StatusAccepted, ChatTurn{Chat: toChat(s), Turn: toExecution(x)})
}

// memories lists what the turns of a chat saved to the agent's memory, so
// that deleting the chat can offer to forget it.
func (h *chatAPI) memories(w http.ResponseWriter, r *http.Request) {
	s, ok := h.chat(w, r)
	if !ok {
		return
	}
	saved, err := h.store.ChatMemories(r.Context(), s.ID)
	if err != nil {
		h.error(w, err)
		return
	}
	out := MemoryList{Memories: make([]Memory, 0, len(saved))}
	for _, m := range saved {
		out.Memories = append(out.Memories, Memory{ID: m.ID, Text: m.Text, CreatedAt: m.CreatedAt})
	}
	h.respond(w, http.StatusOK, out)
}
