// Package api serves the local HTTP API. It is the only package that knows
// about HTTP.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
)

const (
	maxBodyBytes  = 1 << 20
	maxEventsPage = 500
)

type Store interface {
	CreateAgent(ctx context.Context, a agent.Agent) error
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
	ListAgents(ctx context.Context) ([]agent.Agent, error)
	GetExecution(ctx context.Context, id string) (execution.Execution, error)
	ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]execution.Event, error)
	ListInvocations(ctx context.Context, executionID string) ([]execution.ToolInvocation, error)
}

// Permissions validates what an agent definition asks to access.
type Permissions interface {
	Prepare(a *agent.Agent) error
}

type Creator interface {
	Create(ctx context.Context, agentID, input string) (execution.Execution, error)
}

type Scheduler interface {
	Wake()
	Cancel(ctx context.Context, executionID string) (execution.Execution, error)
}

type Server struct {
	Store     Store
	Engine    Creator
	Scheduler Scheduler
	Providers execution.Providers
	Tools     Permissions
	Token     string
	Log       *slog.Logger
	// Stop, when closed, ends open event streams.
	Stop <-chan struct{}

	streams atomic.Int32
}

func (s *Server) Handler() http.Handler {
	private := http.NewServeMux()
	private.HandleFunc("POST /v1/agents", s.createAgent)
	private.HandleFunc("GET /v1/agents", s.listAgents)
	private.HandleFunc("GET /v1/agents/{id}", s.getAgent)
	private.HandleFunc("POST /v1/agents/{id}/executions", s.createExecution)
	private.HandleFunc("GET /v1/executions/{id}", s.getExecution)
	private.HandleFunc("POST /v1/executions/{id}/cancel", s.cancelExecution)
	private.HandleFunc("GET /v1/executions/{id}/events", s.listEvents)
	private.HandleFunc("GET /v1/executions/{id}/tool-invocations", s.listInvocations)

	root := http.NewServeMux()
	root.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		s.respond(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	root.Handle("/", s.authenticate(private))
	return root
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	want := []byte("Bearer " + s.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if s.Token == "" || subtle.ConstantTimeCompare(got, want) != 1 {
			s.fail(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) {
	var req CreateAgentRequest
	if !s.decode(w, r, &req) {
		return
	}
	a, err := agent.New(req.Name, req.Instructions, req.Model)
	if err != nil {
		s.error(w, err)
		return
	}
	a.Tools = append(a.Tools, req.Tools...)
	a.AllowedPaths = append(a.AllowedPaths, req.AllowedPaths...)
	if err := s.Tools.Prepare(&a); err != nil {
		s.error(w, err)
		return
	}
	provider, _, err := a.ModelRef()
	if err == nil {
		_, err = s.Providers.Get(provider)
	}
	if err == nil {
		err = s.Store.CreateAgent(r.Context(), a)
	}
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusCreated, toAgent(a))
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

func (s *Server) createExecution(w http.ResponseWriter, r *http.Request) {
	var req CreateExecutionRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Input == "" {
		s.fail(w, http.StatusBadRequest, "invalid_request", "input is required")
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
	if _, err := s.Store.GetExecution(r.Context(), id); err != nil {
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
		out.ToolInvocations = append(out.ToolInvocations, ToolInvocation{
			ID: i.ID, Name: i.Name, Version: i.Version, Arguments: i.Arguments,
			State: string(i.State), Output: i.Output, Error: i.Error,
			CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
		})
	}
	s.respond(w, http.StatusOK, out)
}

// decode reads exactly one JSON object with only known fields.
func (s *Server) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, extra := dec.Token(); extra != io.EOF {
			err = errors.Join(errors.New("unexpected data after JSON object"), extra)
		}
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		s.fail(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large")
	case err != nil:
		s.fail(w, http.StatusBadRequest, "invalid_request", "request body is not valid JSON for this endpoint")
	}
	return err == nil
}

func (s *Server) error(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, inference.ErrUnknownProvider):
		s.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, agent.ErrNotFound), errors.Is(err, execution.ErrNotFound):
		s.fail(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, agent.ErrExists), errors.Is(err, execution.ErrConflict):
		s.fail(w, http.StatusConflict, "conflict", err.Error())
	default:
		s.Log.Error("request failed", "error", err)
		s.fail(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func (s *Server) fail(w http.ResponseWriter, status int, code, message string) {
	s.respond(w, status, Error{Error: ErrorDetail{Code: code, Message: message}})
}

func (s *Server) respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		s.Log.Debug("write response", "error", err)
	}
}
