// Package api serves the local HTTP API. It is the only package that knows
// about HTTP.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/mcp"
	"aether/internal/memory"
	"aether/internal/ui"
	"aether/internal/workflow"
)

const (
	maxBodyBytes  = 1 << 20
	maxEventsPage = 500
	maxQueued     = 100
	recentLimit   = 50
)

type Store interface {
	CreateAgent(ctx context.Context, a agent.Agent) error
	PutAgent(ctx context.Context, a agent.Agent) (agent.Agent, error)
	IsCurrentAgent(ctx context.Context, id string) (bool, error)
	RemoveAgent(ctx context.Context, id string) error
	RemoveWorkflow(ctx context.Context, id string) error
	IsCurrentWorkflow(ctx context.Context, id string) (bool, error)
	ListAllAgents(ctx context.Context) ([]agent.Agent, error)
	ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error)
	ListRecentExecutions(ctx context.Context, limit int) ([]execution.Execution, error)
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
	ListAgents(ctx context.Context) ([]agent.Agent, error)
	ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]execution.Event, error)
	ListInvocations(ctx context.Context, executionID string) ([]execution.ToolInvocation, error)
	Memories(ctx context.Context, agentName, query string, limit int) ([]memory.Memory, error)
	DeleteMemory(ctx context.Context, id string) error
	PutMCPServer(ctx context.Context, server mcp.Server) error
	MCPServer(ctx context.Context, name string) (mcp.Server, error)
	MCPServers(ctx context.Context) ([]mcp.Server, error)
	DeleteMCPServer(ctx context.Context, name string) error
	workflow.Store
	PutWorkflow(ctx context.Context, d workflow.Definition) (workflow.Definition, error)
	ListWorkflows(ctx context.Context) ([]workflow.Definition, error)
	CreateRun(ctx context.Context, run workflow.Run, steps []workflow.RunStep) error
	ListRuns(ctx context.Context, limit int) ([]workflow.Run, error)
	ListApprovals(ctx context.Context, executionID string) ([]execution.Approval, error)
}

// ToolRuntime validates agent permissions and describes unknown outcomes.
type ToolRuntime interface {
	Prepare(a *agent.Agent) error
	Observe(a agent.Agent, name, arguments string) string
	CheckServer(server mcp.Server) error
	PrepareMCP(ctx context.Context, a *agent.Agent, refs []string) error
	ServerTools(ctx context.Context, server mcp.Server) ([]mcp.Tool, error)
}

type Engine interface {
	Create(ctx context.Context, agentID, input string) (execution.Execution, error)
	Decide(ctx context.Context, approvalID string, approve bool) (execution.Approval, error)
	Reconcile(ctx context.Context, invocationID string, succeeded bool) (execution.ToolInvocation, error)
}

type Scheduler interface {
	Wake()
	Cancel(ctx context.Context, executionID string) (execution.Execution, error)
}

type Server struct {
	Store     Store
	Engine    Engine
	Scheduler Scheduler
	Providers execution.Providers
	Tools     ToolRuntime
	Token     string
	Log       *slog.Logger
	// Stop, when closed, ends open event streams.
	Stop <-chan struct{}
	// Workflows is woken when a run can advance.
	Workflows interface{ Wake() }
	// Address is where the dashboard is served.
	Address string
	// Sessions enables the dashboard when set.
	Sessions *ui.Sessions

	streams atomic.Int32
	// agents serializes registration, whose checks span several agents.
	agents sync.Mutex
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
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, inference.ErrUnknownProvider),
		errors.Is(err, workflow.ErrInvalid):
		s.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, agent.ErrNotFound), errors.Is(err, execution.ErrNotFound),
		errors.Is(err, execution.ErrApprovalNotFound), errors.Is(err, execution.ErrToolNotFound),
		errors.Is(err, memory.ErrNotFound), errors.Is(err, workflow.ErrNotFound),
		errors.Is(err, mcp.ErrServerNotFound):
		s.fail(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, agent.ErrExists), errors.Is(err, execution.ErrConflict),
		errors.Is(err, workflow.ErrConflict):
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
