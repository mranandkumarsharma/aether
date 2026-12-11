package api

import (
	"net/http"
	"strings"

	"aether/internal/ui"
)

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
