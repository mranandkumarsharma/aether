package api

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"aether/internal/accounts"
	"aether/internal/audit"
	"aether/internal/ui"
	"aether/internal/workflow"
)

// adminReach are what an admin may do in another account, under
// /v1/accounts/NAME/...: see, change and remove its workflows, see their
// runs, and answer what they ask that names no one. Starting runs, trying
// steps and changing agents stay with the account itself.
var adminReach = map[string]bool{
	"GET /v1/workflow-nodes": true, "GET /v1/agents": true,
	"PUT /v1/workflows": true, "GET /v1/workflows": true, "DELETE /v1/workflows/{id}": true,
	"GET /v1/workflows/{id}/timers": true, "GET /v1/workflows/{id}/versions": true,
	"GET /v1/workflow-runs": true, "GET /v1/workflow-runs/{id}": true,
	"POST /v1/workflow-runs/{id}/decision": true, "POST /v1/workflow-runs/{id}/answer": true,
}

// answerReach are what anyone may do in another account, under
// /v1/asked/NAME/...: answer what its runs ask them. The handlers decide
// whether this caller may answer this step.
var answerReach = map[string]bool{
	"POST /v1/workflow-runs/{id}/decision": true, "POST /v1/workflow-runs/{id}/answer": true,
}

// across serves what reaches across accounts, and says whether it did.
func (s *Server) across(w http.ResponseWriter, r *http.Request, who ui.Session) bool {
	path := r.URL.Path
	switch {
	case path == "/v1/asked" && r.Method == http.MethodGet:
		s.asked(w, r, who)
	case strings.HasPrefix(path, "/v1/accounts/"):
		if !who.Admin {
			s.reply().fail(w, http.StatusForbidden, "forbidden", "only admins see other accounts' workflows")
			return true
		}
		s.inAccount(w, r, who, strings.TrimPrefix(path, "/v1/accounts/"), adminReach)
	case strings.HasPrefix(path, "/v1/asked/"):
		s.inAccount(w, r, who, strings.TrimPrefix(path, "/v1/asked/"), answerReach)
	default:
		return false
	}
	return true
}

// inAccount serves rest, NAME/the route, on that account's server, if the
// route is one of reach.
func (s *Server) inAccount(w http.ResponseWriter, r *http.Request, who ui.Session, rest string, reach map[string]bool) {
	name, route, _ := strings.Cut(rest, "/")
	there, err := s.tenantOf(r.Context(), name)
	if err != nil || accounts.CheckName(name) != nil {
		s.reply().fail(w, http.StatusNotFound, "not_found", "no account of that name")
		return
	}
	inner := r.Clone(r.Context())
	inner.URL.Path, inner.URL.RawPath = "/v1/"+route, ""
	m := there.muxes()
	if _, pattern := m.admin.Handler(inner); !reach[pattern] {
		s.reply().fail(w, http.StatusForbidden, "forbidden", "that cannot be done in another account")
		return
	}
	seen := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	m.admin.ServeHTTP(seen, inner)
	// An admin's change to another account's workflows is recorded there.
	if seen.status < 300 && name != who.User {
		switch inner.Method {
		case http.MethodPut:
			s.note(r, audit.Event{Account: name, Actor: who.User, Action: audit.WorkflowChanged, Detail: "saved a workflow"})
		case http.MethodDelete:
			s.note(r, audit.Event{Account: name, Actor: who.User, Action: audit.WorkflowRemoved, Detail: "workflow " + strings.TrimPrefix(route, "workflows/")})
		}
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// AskedQuestion is a question another account's run asks the caller.
type AskedQuestion struct {
	Account string `json:"account"`
	workflow.Question
}

// AskedList is what other accounts' runs ask the caller.
type AskedList struct {
	Questions []AskedQuestion `json:"questions"`
}

// asked lists what other accounts' runs ask the caller: steps that name
// them, and, for an admin, steps that name no one. Only the question is
// shown, never the run.
func (s *Server) asked(w http.ResponseWriter, r *http.Request, who ui.Session) {
	out := AskedList{Questions: []AskedQuestion{}}
	for _, name := range s.accountNames(r.Context()) {
		if name == who.User {
			continue
		}
		there, err := s.tenantOf(r.Context(), name)
		if err != nil {
			continue
		}
		runs, err := there.Store.WaitingRuns(r.Context())
		if err != nil {
			s.reply().error(w, err)
			return
		}
		for _, run := range runs {
			_, rows, err := there.Store.GetRun(r.Context(), run.ID)
			if err != nil {
				continue
			}
			questions, err := workflow.Questions(r.Context(), there.Store, run, rows)
			if err != nil {
				continue
			}
			for _, q := range questions {
				if MayAnswer(who, name, q.Approver) {
					out.Questions = append(out.Questions, AskedQuestion{Account: name, Question: q})
				}
			}
		}
	}
	s.reply().respond(w, http.StatusOK, out)
}

// accountNames are every account that may hold runs: the owner, and each
// other one switched on.
func (s *Server) accountNames(ctx context.Context) []string {
	names := []string{accounts.Owner}
	if s.Accounts == nil || s.Tenants == nil {
		return names
	}
	all, err := s.Accounts.List(ctx)
	if err != nil {
		return names
	}
	for _, u := range all {
		if u.Name != accounts.Owner && !u.Disabled && !slices.Contains(names, u.Name) {
			names = append(names, u.Name)
		}
	}
	return names
}
