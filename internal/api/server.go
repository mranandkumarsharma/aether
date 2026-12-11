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
	"sync"
	"sync/atomic"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/mcp"
	"aether/internal/security"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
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
	Memories(ctx context.Context, agentName, query string, limit int) ([]sqlite.Memory, error)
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

// route is one authenticated endpoint. browser routes may also be used with a
// dashboard session; the rest need the installation token. Anything that
// grants access, such as creating an agent, is not a browser route.
type route struct {
	pattern string
	handler http.HandlerFunc
	browser bool
}

func (s *Server) routes() []route {
	return []route{
		{"POST /v1/agents", s.createAgent, false},
		{"PUT /v1/agents", s.createAgent, false},
		{"GET /v1/agents", s.listAgents, true},
		{"GET /v1/agents/{id}", s.getAgent, true},
		{"DELETE /v1/agents/{id}", s.removeAgent, false},
		{"DELETE /v1/workflows/{id}", s.removeWorkflow, false},
		{"GET /v1/agents/{id}/memories", s.listMemories, true},
		{"DELETE /v1/memories/{id}", s.deleteMemory, false},
		{"POST /v1/agents/{id}/executions", s.createExecution, true},
		{"GET /v1/executions", s.listExecutions, true},
		{"GET /v1/executions/{id}", s.getExecution, true},
		{"POST /v1/executions/{id}/cancel", s.cancelExecution, true},
		{"GET /v1/executions/{id}/events", s.listEvents, true},
		{"GET /v1/executions/{id}/tool-invocations", s.listInvocations, true},
		{"GET /v1/executions/{id}/approvals", s.listApprovals, true},
		{"POST /v1/approvals/{id}/decision", s.decide, true},
		{"POST /v1/tool-invocations/{id}/reconcile", s.reconcile, true},
		{"POST /v1/ui/codes", s.newCode, false},
		{"PUT /v1/mcp/servers", s.putServer, false},
		{"GET /v1/mcp/servers", s.listServers, false},
		{"DELETE /v1/mcp/servers/{name}", s.deleteServer, false},
		{"GET /v1/mcp/servers/{name}/tools", s.serverTools, false},
		{"PUT /v1/workflows", s.putWorkflow, false},
		{"GET /v1/workflows", s.listWorkflows, true},
		{"POST /v1/workflows/{id}/runs", s.startRun, true},
		{"GET /v1/workflow-runs", s.listRuns, true},
		{"GET /v1/workflow-runs/{id}", s.getRun, true},
		{"POST /v1/workflow-runs/{id}/cancel", s.cancelRun, true},
		{"POST /v1/workflow-runs/{id}/decision", s.decideRun, true},
	}
}

// NetworkHandler serves the TCP port, for the dashboard. The installation
// token is not accepted there; it belongs on the private socket.
func (s *Server) NetworkHandler() http.Handler {
	all := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			s.fail(w, http.StatusUnauthorized, "unauthorized", "use the daemon's local socket")
			return
		}
		all.ServeHTTP(w, r)
	})
}

// Handler serves every endpoint.
func (s *Server) Handler() http.Handler {
	token, browser, admin := http.NewServeMux(), http.NewServeMux(), http.NewServeMux()
	for _, r := range s.routes() {
		token.HandleFunc(r.pattern, r.handler)
		// An admin session cannot create more sessions.
		if r.pattern != "POST /v1/ui/codes" {
			admin.HandleFunc(r.pattern, r.handler)
		}
		if r.browser {
			browser.HandleFunc(r.pattern, r.handler)
		}
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		s.respond(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	if s.Sessions != nil {
		root.Handle("GET /ui/", ui.Handler())
		root.HandleFunc("POST /v1/ui/sessions", s.newSession)
	}
	root.Handle("/", s.authenticate(token, browser, admin))
	return root
}

func (s *Server) authenticate(token, browser, admin *http.ServeMux) http.Handler {
	want := []byte("Bearer " + s.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if s.Token != "" && subtle.ConstantTimeCompare([]byte(header), want) == 1 {
			token.ServeHTTP(w, r)
			return
		}
		session, ok := strings.CutPrefix(header, "Aether-Session ")
		var privileged, valid bool
		if ok && s.Sessions != nil {
			privileged, valid = s.Sessions.Check(session)
		}
		if !valid || !fromDashboard(r) {
			s.fail(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		allowed := browser
		if privileged {
			allowed = admin
		}
		if _, pattern := allowed.Handler(r); pattern == "" {
			s.fail(w, http.StatusForbidden, "forbidden", "this dashboard session may not do that; run: aether ui -admin")
			return
		}
		allowed.ServeHTTP(w, r)
	})
}

// fromDashboard refuses requests that reached the daemon under another name, as
// in DNS rebinding, or that a page from another origin sent.
func fromDashboard(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	return security.CheckLoopback(r.Host) == nil && (origin == "" || origin == "http://"+r.Host)
}

func (s *Server) newCode(w http.ResponseWriter, r *http.Request) {
	if s.Sessions == nil {
		s.fail(w, http.StatusNotFound, "not_found", "the dashboard is not available")
		return
	}
	var req UICodeRequest
	if r.ContentLength != 0 && !s.decode(w, r, &req) {
		return
	}
	code := s.Sessions.NewCode(req.Admin)
	s.respond(w, http.StatusCreated, UICode{Code: code, URL: "http://" + s.Address + "/ui/#code=" + code})
}

// newSession needs no token: the code is the credential, and works once.
func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	var req UICode
	if !fromDashboard(r) {
		s.fail(w, http.StatusForbidden, "forbidden", "not a dashboard request")
		return
	}
	if !s.decode(w, r, &req) {
		return
	}
	session, ok := s.Sessions.Redeem(req.Code)
	if !ok {
		s.fail(w, http.StatusUnauthorized, "unauthorized", "that code is no longer valid; run: aether ui")
		return
	}
	admin, _ := s.Sessions.Check(session)
	s.respond(w, http.StatusCreated, UISession{Session: session, Admin: admin})
}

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

func (s *Server) removeWorkflow(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.RemoveWorkflow(r.Context(), r.PathValue("id")); err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}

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

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.Store.GetExecution(r.Context(), id); err != nil {
		s.error(w, err)
		return
	}
	approvals, err := s.Store.ListApprovals(r.Context(), id)
	if err != nil {
		s.error(w, err)
		return
	}
	out := ApprovalList{Approvals: make([]Approval, 0, len(approvals))}
	for _, a := range approvals {
		out.Approvals = append(out.Approvals, toApproval(a))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var req DecisionRequest
	if !s.decode(w, r, &req) {
		return
	}
	// Only the exact words count; anything else decides nothing.
	if req.Decision != "approve" && req.Decision != "deny" {
		s.fail(w, http.StatusBadRequest, "invalid_request", `decision must be "approve" or "deny"`)
		return
	}
	a, err := s.Engine.Decide(r.Context(), r.PathValue("id"), req.Decision == "approve")
	if err != nil {
		s.error(w, err)
		return
	}
	s.Scheduler.Wake()
	s.respond(w, http.StatusOK, toApproval(a))
}

func (s *Server) reconcile(w http.ResponseWriter, r *http.Request) {
	var req ReconcileRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Outcome != "succeeded" && req.Outcome != "failed" {
		s.fail(w, http.StatusBadRequest, "invalid_request", `outcome must be "succeeded" or "failed"`)
		return
	}
	i, err := s.Engine.Reconcile(r.Context(), r.PathValue("id"), req.Outcome == "succeeded")
	if err != nil {
		s.error(w, err)
		return
	}
	s.Scheduler.Wake()
	s.respond(w, http.StatusOK, toInvocation(i))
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
		errors.Is(err, sqlite.ErrMemoryNotFound), errors.Is(err, workflow.ErrNotFound),
		errors.Is(err, sqlite.ErrServerNotFound):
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
