package api

import (
	"context"
	"net/http"
	"strings"

	"aether/internal/agent"
	"aether/internal/tools"
)

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) {
	var req CreateAgentRequest
	if !s.decode(w, r, &req) {
		return
	}
	// Python tools are code files; registering them stays with the SDK.
	if len(req.PythonTools) > 0 && strings.HasPrefix(r.Header.Get("Authorization"), "Aether-Session ") {
		s.fail(w, http.StatusForbidden, "forbidden", "register Python tools with the SDK")
		return
	}
	expandAgentPaths(&req)
	a, err := agent.New(req.Name, req.Instructions, req.Model)
	if err != nil {
		s.error(w, err)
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
	// PrepareMCP replaces any grants the client sent with its own.
	if err := s.Tools.PrepareMCP(r.Context(), &a, req.MCPTools); err != nil {
		s.error(w, err)
		return
	}
	if err := s.Tools.Prepare(&a); err != nil {
		s.error(w, err)
		return
	}
	s.agents.Lock()
	defer s.agents.Unlock()
	if err := s.checkCodeIsNotWritable(r.Context(), a); err != nil {
		s.error(w, err)
		return
	}
	provider, _, err := a.ModelRef()
	if err == nil {
		_, err = s.Providers.Get(provider)
	}
	status := http.StatusCreated
	switch {
	case err != nil:
	case r.Method == http.MethodPut:
		var stored agent.Agent
		if stored, err = s.Store.PutAgent(r.Context(), a); err == nil && stored.ID != a.ID {
			status = http.StatusOK
		}
		a = stored
	default:
		err = s.Store.CreateAgent(r.Context(), a)
	}
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, status, toAgent(a))
}

// checkCodeIsNotWritable keeps every agent's write folders apart from every
// agent's tool code.
func (s *Server) checkCodeIsNotWritable(ctx context.Context, a agent.Agent) error {
	others, err := s.Store.ListAllAgents(ctx)
	if err != nil {
		return err
	}
	var writes, code []string
	for _, o := range others {
		writes = append(writes, o.WritePaths...)
		code = append(code, tools.CodeDirs(o)...)
	}
	if err := tools.Overlaps(a.WritePaths, append(code, tools.CodeDirs(a)...)); err != nil {
		return err
	}
	return tools.Overlaps(writes, tools.CodeDirs(a))
}

func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	a, err := s.Store.GetAgent(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, err)
		return
	}
	memories, err := s.Store.Memories(r.Context(), a.Name, "", maxEventsPage)
	if err != nil {
		s.error(w, err)
		return
	}
	out := MemoryList{Memories: make([]Memory, 0, len(memories))}
	for _, m := range memories {
		out.Memories = append(out.Memories, Memory{ID: m.ID, Text: m.Text, CreatedAt: m.CreatedAt})
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.DeleteMemory(r.Context(), r.PathValue("id")); err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) removeAgent(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.RemoveAgent(r.Context(), r.PathValue("id")); err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := s.Store.ListAgents(r.Context())
	if err != nil {
		s.error(w, err)
		return
	}
	out := AgentList{Agents: make([]Agent, 0, len(agents))}
	for _, a := range agents {
		out.Agents = append(out.Agents, toAgent(a))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) getAgent(w http.ResponseWriter, r *http.Request) {
	a, err := s.Store.GetAgent(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, toAgent(a))
}
