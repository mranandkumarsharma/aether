package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"aether/internal/accounts"
	"aether/internal/security"
	"aether/internal/ui"
)

// callerKey finds, in a request's context, who is calling.
type callerKey struct{}

// callerOf returns who made a request: the token is the owner, an admin; a
// browser is whoever its session is for.
func callerOf(r *http.Request) ui.Session {
	who, _ := r.Context().Value(callerKey{}).(ui.Session)
	return who
}

func withCaller(r *http.Request, who ui.Session) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), callerKey{}, who))
}

// authenticate finds who is calling, and sends the request to the routes that
// caller may use, on the server that holds their data.
func (s *Server) authenticate() http.Handler {
	want := []byte("Bearer " + s.Token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if s.Token != "" && subtle.ConstantTimeCompare([]byte(header), want) == 1 {
			s.muxes().token.ServeHTTP(w, withCaller(r, ui.Session{User: accounts.Owner, Admin: true}))
			return
		}
		session, ok := strings.CutPrefix(header, "Aether-Session ")
		var who ui.Session
		var valid bool
		if ok && s.Sessions != nil {
			who, valid = s.Sessions.Check(session)
		}
		if !valid || !fromDashboard(r) {
			s.reply().fail(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		r = withCaller(r, who)
		home, err := s.tenantOf(r.Context(), who.User)
		if err != nil {
			s.reply().fail(w, http.StatusUnauthorized, "unauthorized", "this account cannot be reached; sign in again")
			return
		}
		m := home.muxes()
		allowed := m.browser
		switch {
		case who.Admin:
			allowed = m.admin
		case who.User != accounts.Owner:
			allowed = m.member
		}
		if _, pattern := allowed.Handler(r); pattern == "" {
			s.reply().fail(w, http.StatusForbidden, "forbidden", "this account may not do that")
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
		s.reply().fail(w, http.StatusNotFound, "not_found", "the dashboard is not available")
		return
	}
	var req UICodeRequest
	if r.ContentLength != 0 && !s.reply().decode(w, r, &req) {
		return
	}
	code := s.Sessions.NewCode(accounts.Owner, req.Admin)
	s.reply().respond(w, http.StatusCreated, UICode{Code: code, URL: "http://" + s.Address + "/ui/#code=" + code})
}

// newSession needs no token: the code is the credential, and works once.
func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	var req UICode
	if !fromDashboard(r) {
		s.reply().fail(w, http.StatusForbidden, "forbidden", "not a dashboard request")
		return
	}
	if !s.reply().decode(w, r, &req) {
		return
	}
	session, ok := s.Sessions.Redeem(req.Code)
	if !ok {
		s.reply().fail(w, http.StatusUnauthorized, "unauthorized", "that code is no longer valid; run: aether ui")
		return
	}
	who, _ := s.Sessions.Check(session)
	s.reply().respond(w, http.StatusCreated, UISession{Session: session, Admin: who.Admin, User: who.User})
}
