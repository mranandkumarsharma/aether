package api

import (
	"aether/internal/replay"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"aether/internal/accounts"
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
		runs := &runAPI{replier: reply, store: s.Store, engine: s.Engine, scheduler: s.Scheduler, tools: s.Tools, stop: s.Stop,
			note: s.note, account: s.accountName()}
		workflows := &workflowAPI{replier: reply, store: s.Store, scheduler: s.Scheduler, runner: s.Workflows, engine: s.Engine,
			address: s.Address, account: s.Account, grantsOf: s.grantsOf, publicURL: s.PublicURL, reachable: s.reachable,
			note: s.note, holder: s.holder, known: s.knownAccount}
		s.hook = workflows.hook
		connections := &connectionAPI{replier: reply, store: s.Store, tools: s.Tools}
		maintenance := &maintenanceAPI{replier: reply, store: s.Store}
		stats := &statsAPI{replier: reply, store: s.Store}
		changes := &changeAPI{replier: reply, store: s.Store, stop: s.Stop}
		var users []route
		if s.Accounts != nil && s.Sessions != nil {
			people := &userAPI{replier: reply, accounts: s.Accounts, sessions: s.Sessions, limits: newLoginLimits(), changed: s.AccountChanged,
				fromPage: s.fromPage, client: s.clientAddress, note: s.note}
			users, s.login = people.routes(), people.login
		}
		trail := &auditAPI{replier: reply, log: s.Audit}
		chats := &chatAPI{replier: reply, store: s.Store, engine: s.Engine, scheduler: s.Scheduler}
		models := &modelAPI{replier: reply, models: s.Models}
		var finding []route
		if index, ok := s.Store.(searchStore); ok {
			finding = (&searchAPI{replier: reply, store: index, indexer: s.Indexer, server: s}).routes()
		}
		var ruling []route
		if keep, ok := s.Store.(ruleStore); ok {
			ruling = (&ruleAPI{replier: reply, store: keep, builtin: builtinOf(s.Tools), note: s.note, account: s.accountName()}).routes()
		}
		var cases []route
		if source, ok := s.Store.(replay.Source); ok {
			cases = (&replayAPI{replier: reply, store: source, tools: s.Tools, providers: s.Providers, open: s.CaseStore}).routes()
		}
		s.table = slices.Concat(agents.routes(), runs.routes(), workflows.routes(), connections.routes(),
			maintenance.routes(), stats.routes(), changes.routes(), users, trail.routes(), chats.routes(), models.routes(), cases, finding,
			(&phoneAPI{replier: reply, phone: s.Phone}).routes(), ruling,
			[]route{{"POST /v1/ui/codes", s.newCode, false}, {"GET /v1/version", s.version, true}})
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
// muxes are a server's routes for each kind of caller, built once.
type muxes struct {
	token, admin, member, browser *http.ServeMux
}

// memberDenied are routes for the whole Mac rather than one account's data:
// accounts, MCP servers (programs that run here), and backups (files written
// here), with making sign-in codes.
var memberDenied = map[string]bool{
	"POST /v1/ui/codes": true, "POST /v1/backups": true,
	"GET /v1/users": true, "POST /v1/users": true, "PATCH /v1/users/{name}": true, "DELETE /v1/users/{name}": true,
	"PUT /v1/users/{name}/grants": true, "GET /v1/audit": true, "GET /v1/audit/verify": true,
	"PUT /v1/mcp/servers": true, "GET /v1/mcp/servers": true, "DELETE /v1/mcp/servers/{name}": true,
	"GET /v1/mcp/servers/{name}/tools": true,
	"GET /v1/telegram":                 true, "POST /v1/telegram/pair": true, "DELETE /v1/telegram": true,
}

func (s *Server) muxes() *muxes {
	s.muxOnce.Do(func() {
		m := &muxes{http.NewServeMux(), http.NewServeMux(), http.NewServeMux(), http.NewServeMux()}
		for _, r := range s.routes() {
			m.token.HandleFunc(r.pattern, r.handler)
			// An admin session cannot create more sessions.
			if r.pattern != "POST /v1/ui/codes" {
				m.admin.HandleFunc(r.pattern, r.handler)
			}
			if !memberDenied[r.pattern] {
				m.member.HandleFunc(r.pattern, r.handler)
			}
			if r.browser {
				m.browser.HandleFunc(r.pattern, r.handler)
			}
		}
		s.mux = m
	})
	return s.mux
}

func (s *Server) Handler() http.Handler {
	s.muxes()
	root := http.NewServeMux()
	root.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		s.reply().respond(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	if s.Sessions != nil {
		page := ui.Handler()
		root.Handle("GET /ui/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Reached from other computers, the page is only ever HTTPS.
			// Browsers ignore this over plain HTTP, as on this Mac.
			if s.PublicURL != "" {
				w.Header().Set("Strict-Transport-Security", "max-age=31536000")
			}
			page.ServeHTTP(w, r)
		}))
		root.HandleFunc("POST /v1/ui/sessions", s.newSession)
		if s.login != nil {
			// A password is the credential, so signing in needs no session.
			root.HandleFunc("POST /v1/login", s.login)
		}
	}
	// A webhook's secret is its only key, so it needs no session or token.
	// The owner's webhooks have the short address; another account's carry
	// its name.
	root.HandleFunc("POST /v1/hooks/{workflow}/{trigger}", s.hook)
	root.HandleFunc("POST /v1/hooks/{account}/{workflow}/{trigger}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.tenantOf(r.Context(), r.PathValue("account"))
		if err != nil {
			s.reply().fail(w, http.StatusNotFound, "not_found", "no saved workflow has a webhook of that name")
			return
		}
		t.hook(w, r)
	})
	root.Handle("/", s.authenticate())
	return root
}

// tenantOf returns the server that holds an account's data: this one for the
// owner, else the account's own.
func (s *Server) tenantOf(ctx context.Context, account string) (*Server, error) {
	if account == accounts.Owner || s.Tenants == nil {
		if account != accounts.Owner {
			return nil, errors.New("no other accounts here")
		}
		return s, nil
	}
	t, err := s.Tenants(ctx, account)
	if err != nil {
		return nil, err
	}
	t.muxes()
	return t, nil
}

// version names the daemon's build, so that a client can tell an old daemon
// is still running.
func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	s.reply().respond(w, http.StatusOK, map[string]string{"version": s.Version})
}
