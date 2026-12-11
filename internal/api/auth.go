package api

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"aether/internal/security"
)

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
			s.reply().fail(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		allowed := browser
		if privileged {
			allowed = admin
		}
		if _, pattern := allowed.Handler(r); pattern == "" {
			s.reply().fail(w, http.StatusForbidden, "forbidden", "this dashboard session may not do that; run: aether ui -admin")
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
	code := s.Sessions.NewCode(req.Admin)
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
	admin, _ := s.Sessions.Check(session)
	s.reply().respond(w, http.StatusCreated, UISession{Session: session, Admin: admin})
}
