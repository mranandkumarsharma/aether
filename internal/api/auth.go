package api

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"

	"aether/internal/accounts"
	"aether/internal/audit"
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
		if !valid || !s.fromPage(r) {
			s.reply().fail(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
			return
		}
		r = withCaller(r, who)
		if s.across(w, r, who) {
			return
		}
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
// The page is the daemon's own on this Mac (a loopback IP, over HTTP), or at
// its public address (over HTTPS, through a proxy on this Mac or served by
// Aether itself); and a page's Origin must be that same address.
func (s *Server) fromPage(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if security.CheckLoopback(r.Host) == nil {
		// A proxy on this Mac may pass the request on under the loopback name;
		// the browser's Origin, which no other site can set, is then the
		// public address.
		return origin == "" || origin == "http://"+r.Host || (s.TLS && origin == "https://"+r.Host) ||
			(s.PublicURL != "" && origin == s.PublicURL)
	}
	return s.atPublicHost(r.Host) && (origin == "" || origin == s.PublicURL)
}

// atPublicHost says whether a request named the public address.
func (s *Server) atPublicHost(host string) bool {
	if s.PublicURL == "" {
		return false
	}
	u, err := url.Parse(s.PublicURL)
	return err == nil && strings.EqualFold(host, u.Host)
}

// reachable says whether a webhook call named an address of this daemon.
func (s *Server) reachable(host string) bool {
	return security.CheckLoopback(host) == nil || s.atPublicHost(host)
}

// clientAddress is who sent a request, for slowing down guesses. Behind a
// proxy on this Mac every request comes from a loopback address, so the
// client is what the proxy says: Tailscale Serve's Tailscale-User-Login,
// which it removes from what visitors send, or else the last address the
// proxy added to X-Forwarded-For. Without either, all such callers count as
// one, and the limit per name still holds.
func (s *Server) clientAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.PublicURL == "" || s.TLS || security.CheckLoopback(r.RemoteAddr) != nil {
		return host
	}
	if login := r.Header.Get("Tailscale-User-Login"); login != "" {
		return "tailscale:" + login
	}
	hops := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	if last := strings.TrimSpace(hops[len(hops)-1]); last != "" {
		return last
	}
	return host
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
	scheme := "http://"
	if s.TLS {
		scheme = "https://"
	}
	s.reply().respond(w, http.StatusCreated, UICode{Code: code, URL: scheme + s.Address + "/ui/#code=" + code})
}

// newSession needs no token: the code is the credential, and works once.
func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	var req UICode
	if !s.fromPage(r) {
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
	s.note(r, audit.Event{Account: who.User, Actor: who.User, Action: audit.SignedIn, Detail: "with a code from aether ui"})
	s.reply().respond(w, http.StatusCreated, UISession{Session: session, Admin: who.Admin, User: who.User})
}
