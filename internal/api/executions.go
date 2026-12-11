package api

import (
	"net/http"
	"strconv"
	"strings"

	"aether/internal/execution"
)

func (s *Server) listExecutions(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.ListRecentExecutions(r.Context(), recentLimit)
	if err != nil {
		s.error(w, err)
		return
	}
	out := ExecutionList{Executions: make([]Execution, 0, len(all))}
	for _, x := range all {
		out.Executions = append(out.Executions, toExecution(x))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) createExecution(w http.ResponseWriter, r *http.Request) {
	var req CreateExecutionRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Input == "" {
		s.fail(w, http.StatusBadRequest, "invalid_request", "input is required")
		return
	}
	if current, err := s.Store.IsCurrentAgent(r.Context(), r.PathValue("id")); err != nil {
		s.error(w, err)
		return
	} else if !current {
		s.fail(w, http.StatusConflict, "conflict", "that version of the agent has been replaced")
		return
	}
	queued, err := s.Store.ListExecutions(r.Context(), execution.StateQueued)
	if err != nil {
		s.error(w, err)
		return
	}
	if len(queued) >= maxQueued {
		s.fail(w, http.StatusTooManyRequests, "queue_full", "too many executions are waiting to run")
		return
	}
	x, err := s.Engine.Create(r.Context(), r.PathValue("id"), req.Input)
	if err != nil {
		s.error(w, err)
		return
	}
	s.Scheduler.Wake()
	s.respond(w, http.StatusAccepted, toExecution(x))
}

func (s *Server) getExecution(w http.ResponseWriter, r *http.Request) {
	x, err := s.Store.GetExecution(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, toExecution(x))
}

func (s *Server) cancelExecution(w http.ResponseWriter, r *http.Request) {
	x, err := s.Scheduler.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, toExecution(x))
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			s.fail(w, http.StatusBadRequest, "invalid_request", "after must be a non-negative integer")
			return
		}
		after = n
	}
	id := r.PathValue("id")
	if _, err := s.Store.GetExecution(r.Context(), id); err != nil {
		s.error(w, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		s.streamEvents(w, r, id, after)
		return
	}
	events, err := s.Store.ListEvents(r.Context(), id, after, maxEventsPage)
	if err != nil {
		s.error(w, err)
		return
	}
	out := EventList{Events: make([]Event, 0, len(events))}
	for _, e := range events {
		out.Events = append(out.Events, toEvent(e))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) listInvocations(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	x, err := s.Store.GetExecution(r.Context(), id)
	if err != nil {
		s.error(w, err)
		return
	}
	a, err := s.Store.GetAgent(r.Context(), x.AgentID)
	if err != nil {
		s.error(w, err)
		return
	}
	invocations, err := s.Store.ListInvocations(r.Context(), id)
	if err != nil {
		s.error(w, err)
		return
	}
	out := ToolInvocationList{ToolInvocations: make([]ToolInvocation, 0, len(invocations))}
	for _, i := range invocations {
		item := toInvocation(i)
		if i.State == execution.InvocationUnknown {
			item.Observation = s.Tools.Observe(a, i.Name, i.Arguments)
		}
		out.ToolInvocations = append(out.ToolInvocations, item)
	}
	s.respond(w, http.StatusOK, out)
}
