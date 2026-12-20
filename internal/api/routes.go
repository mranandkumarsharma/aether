package api

import (
	"net/http"
	"slices"
	"strings"

	"aether/internal/registry"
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

// routes gathers every feature's endpoints.
func (s *Server) routes() []route {
	s.build.Do(func() {
		reply := s.reply()
		agents := &agentAPI{replier: reply, store: s.Store, registry: registry.New(s.Store, s.Tools, s.Providers)}
		runs := &runAPI{replier: reply, store: s.Store, engine: s.Engine, scheduler: s.Scheduler, tools: s.Tools, stop: s.Stop}
		workflows := &workflowAPI{replier: reply, store: s.Store, scheduler: s.Scheduler, runner: s.Workflows, engine: s.Engine,
			address: s.Address}
		s.hook = workflows.hook
		connections := &connectionAPI{replier: reply, store: s.Store, tools: s.Tools}
		maintenance := &maintenanceAPI{replier: reply, store: s.Store}
		stats := &statsAPI{replier: reply, store: s.Store}
		changes := &changeAPI{replier: reply, store: s.Store, stop: s.Stop}
		var users []route
		if s.Accounts != nil && s.Sessions != nil {
			people := &userAPI{replier: reply, accounts: s.Accounts, sessions: s.Sessions, limits: newLoginLimits()}
			users, s.login = people.routes(), people.login
		}
		s.table = slices.Concat(agents.routes(), runs.routes(), workflows.routes(), connections.routes(),
			maintenance.routes(), stats.routes(), changes.routes(), users,
			[]route{{"POST /v1/ui/codes", s.newCode, false}})
	})
	return s.table
}

// NetworkHandler serves the TCP port, for the dashboard. The installation
// token is not accepted there; it belongs on the private socket.
func (s *Server) NetworkHandler() http.Handler {
	all := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			s.reply().fail(w, http.StatusUnauthorized, "unauthorized", "use the daemon's local socket")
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
		s.reply().respond(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	if s.Sessions != nil {
		root.Handle("GET /ui/", ui.Handler())
		root.HandleFunc("POST /v1/ui/sessions", s.newSession)
		if s.login != nil {
			// A password is the credential, so signing in needs no session.
			root.HandleFunc("POST /v1/login", s.login)
		}
	}
	// A webhook's secret is its only key, so it needs no session or token.
	root.HandleFunc("POST /v1/hooks/{workflow}/{trigger}", s.hook)
	root.Handle("/", s.authenticate(token, browser, admin))
	return root
}
