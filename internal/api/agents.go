package api

import (
	"context"
	"net/http"
	"strings"

	"aether/internal/agent"
	"aether/internal/memory"
	"aether/internal/registry"
)

// agentStore is what the agent endpoints read and remove.
type agentStore interface {
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
	ListAgents(ctx context.Context) ([]agent.Agent, error)
	AgentVersions(ctx context.Context, name string) ([]agent.Agent, error)
	RemoveAgent(ctx context.Context, id string) error
	Memories(ctx context.Context, agentName, query string, limit int) ([]memory.Memory, error)
	DeleteMemory(ctx context.Context, id string) error
}

// agentAPI serves agents and their memories. Registering goes through the
// registry, which holds the rules.
type agentAPI struct {
	replier
	store    agentStore
	registry *registry.Registry
}

func (h *agentAPI) routes() []route {
	return []route{
		{"POST /v1/agents", h.create, false},
		{"PUT /v1/agents", h.create, false},
		{"GET /v1/agents", h.list, true},
		{"GET /v1/agents/{id}", h.get, true},
		{"GET /v1/agents/{id}/versions", h.versions, true},
		{"DELETE /v1/agents/{id}", h.remove, false},
		{"GET /v1/agents/{id}/memories", h.listMemories, true},
		{"DELETE /v1/memories/{id}", h.deleteMemory, false},
	}
}

func (h *agentAPI) create(w http.ResponseWriter, r *http.Request) {
	var req CreateAgentRequest
	if !h.decode(w, r, &req) {
		return
	}
	if err := memberMayHave(callerOf(r), req); err != nil {
		h.fail(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	// Python tools are code files; registering them stays with the SDK.
	if len(req.PythonTools) > 0 && strings.HasPrefix(r.Header.Get("Authorization"), "Aether-Session ") {
		h.fail(w, http.StatusForbidden, "forbidden", "register Python tools with the SDK")
		return
	}
	expandAgentPaths(&req)
	a, err := agent.New(req.Name, req.Instructions, req.Model)
	if err != nil {
		h.error(w, err)
		return
	}
	a.Tools = append(a.Tools, req.Tools...)
	a.AllowedPaths = append(a.AllowedPaths, req.AllowedPaths...)
	a.WritePaths = append(a.WritePaths, req.WritePaths...)
	a.Custom = append(a.Custom, req.PythonTools...)
	a.Options = req.Options
	if len(req.MCPTools) > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(slowDeadline())
	}
	stored, created, err := h.registry.Register(r.Context(), a, req.MCPTools, r.Method == http.MethodPut)
	if err != nil {
		h.error(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	h.respond(w, status, toAgent(stored))
}

func (h *agentAPI) listMemories(w http.ResponseWriter, r *http.Request) {
	a, err := h.store.GetAgent(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	memories, err := h.store.Memories(r.Context(), a.Name, "", maxEventsPage)
	if err != nil {
		h.error(w, err)
		return
	}
	out := MemoryList{Memories: make([]Memory, 0, len(memories))}
	for _, m := range memories {
		out.Memories = append(out.Memories, Memory{ID: m.ID, Text: m.Text, CreatedAt: m.CreatedAt})
	}
	h.respond(w, http.StatusOK, out)
}

func (h *agentAPI) deleteMemory(w http.ResponseWriter, r *http.Request) {
	if err := h.store.DeleteMemory(r.Context(), r.PathValue("id")); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *agentAPI) remove(w http.ResponseWriter, r *http.Request) {
	if err := h.store.RemoveAgent(r.Context(), r.PathValue("id")); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (h *agentAPI) list(w http.ResponseWriter, r *http.Request) {
	agents, err := h.store.ListAgents(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	out := AgentList{Agents: make([]Agent, 0, len(agents))}
	for _, a := range agents {
		out.Agents = append(out.Agents, toAgent(a))
	}
	h.respond(w, http.StatusOK, out)
}

// versions lists every version of an agent, the newest first, from the ID of
// any one of them.
func (h *agentAPI) versions(w http.ResponseWriter, r *http.Request) {
	a, err := h.store.GetAgent(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	name, _, _ := strings.Cut(a.Name, "~")
	all, err := h.store.AgentVersions(r.Context(), name)
	if err != nil {
		h.error(w, err)
		return
	}
	out := AgentList{Agents: make([]Agent, 0, len(all))}
	for _, v := range all {
		item := toAgent(v)
		item.Name, _, _ = strings.Cut(item.Name, "~")
		out.Agents = append(out.Agents, item)
	}
	h.respond(w, http.StatusOK, out)
}

func (h *agentAPI) get(w http.ResponseWriter, r *http.Request) {
	a, err := h.store.GetAgent(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, toAgent(a))
}
