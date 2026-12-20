package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aether/internal/accounts"
)

// atPublic sends a request as a browser would at the public address, through
// a proxy on this Mac.
func atPublic(h http.Handler, method, path, session, body, from string, edit func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host, req.RemoteAddr = "my-mac.example.ts.net", "127.0.0.1:50000"
	req.Header.Set("Origin", "https://my-mac.example.ts.net")
	req.Header.Set("X-Forwarded-For", from)
	if session != "" {
		req.Header.Set("Authorization", "Aether-Session "+session)
	}
	if edit != nil {
		edit(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestThePageAtItsPublicAddress(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts = p
	ownData(t, s)
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleAdmin)
	login := `{"name":"ana","password":"ana's long password"}`

	// Without a public address, the page answers only on this Mac.
	h := s.Handler()
	if rec := atPublic(h, "POST", "/v1/login", "", login, "100.64.0.7", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("signed in at an address it does not have: %d", rec.Code)
	}

	s = newServer(t)
	s.Accounts, s.PublicURL = p, "https://my-mac.example.ts.net"
	ownData(t, s)
	h = s.Handler()
	signed := decodeAs[UISession](t, atPublic(h, "POST", "/v1/login", "", login, "100.64.0.7", nil), http.StatusCreated)
	if rec := atPublic(h, "GET", "/v1/me", signed.Session, "", "100.64.0.7", nil); rec.Code != http.StatusOK {
		t.Fatalf("me at the public address: %d", rec.Code)
	}
	// Another name, or a page of another site, is refused.
	for why, edit := range map[string]func(*http.Request){
		"another name":      func(r *http.Request) { r.Host = "evil.example" },
		"another site":      func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"http, not https":   func(r *http.Request) { r.Header.Set("Origin", "http://my-mac.example.ts.net") },
		"a rebinding trick": func(r *http.Request) { r.Host, r.Header["Origin"] = "evil.example", []string{"https://evil.example"} },
	} {
		if rec := atPublic(h, "GET", "/v1/me", signed.Session, "", "100.64.0.7", edit); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", why, rec.Code)
		}
	}
	// A proxy that passes requests on under the loopback name is fine too:
	// the browser's Origin still names the public address.
	rewritten := func(r *http.Request) { r.Host = "127.0.0.1:7878" }
	if rec := atPublic(h, "GET", "/v1/me", signed.Session, "", "100.64.0.7", rewritten); rec.Code != http.StatusOK {
		t.Errorf("through a proxy that rewrites the host: %d", rec.Code)
	}
	// The page is only ever HTTPS there.
	if rec := atPublic(h, "GET", "/ui/", "", "", "100.64.0.7", nil); rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("no HSTS at the public address")
	}
}

func TestGuessesBehindAProxyCountPerClient(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts, s.PublicURL = p, "https://my-mac.example.ts.net"
	ownData(t, s)
	h := s.Handler()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleAdmin)
	p.Add(context.Background(), "bo", "bo's long password", accounts.RoleAdmin)
	// One client guesses at many names...
	for _, name := range []string{"cy", "dee", "eve", "fay", "gus", "hal"} {
		atPublic(h, "POST", "/v1/login", "", `{"name":"`+name+`","password":"guess"}`, "100.64.0.66", nil)
	}
	if rec := atPublic(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`, "100.64.0.66", nil); rec.Code != http.StatusTooManyRequests {
		t.Errorf("the guessing client was not slowed: %d", rec.Code)
	}
	// ...which does not lock out another client, although both arrive from
	// the proxy's loopback address.
	if rec := atPublic(h, "POST", "/v1/login", "", `{"name":"bo","password":"bo's long password"}`, "100.64.0.8", nil); rec.Code != http.StatusCreated {
		t.Errorf("another client was locked out: %d %s", rec.Code, rec.Body)
	}
	// Tailscale Serve names the user, and removes any name a visitor sends:
	// each Tailscale user counts on their own.
	viaTailscale := func(login string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Del("X-Forwarded-For"); r.Header.Set("Tailscale-User-Login", login) }
	}
	for range 6 {
		atPublic(h, "POST", "/v1/login", "", `{"name":"zed","password":"guess"}`, "", viaTailscale("mallory@example.com"))
	}
	if rec := atPublic(h, "POST", "/v1/login", "", `{"name":"bo","password":"bo's long password"}`, "", viaTailscale("bo@example.com")); rec.Code != http.StatusCreated {
		t.Errorf("one Tailscale user's guesses locked out another: %d", rec.Code)
	}
	// A client cannot choose its address: only the last hop, the proxy's, counts.
	spoofed := atPublic(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`, "100.64.0.9, 100.64.0.66", nil)
	if spoofed.Code != http.StatusTooManyRequests {
		t.Errorf("a forwarded address chosen by the client was believed: %d", spoofed.Code)
	}
}

func TestWebhooksAtThePublicAddress(t *testing.T) {
	s := newServer(t)
	s.PublicURL = "https://my-mac.example.ts.net"
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"inbox","steps":[{"id":"a","type":"agent","agent":"e","input":"{{input}}"}],"triggers":[{"id":"hook1","type":"webhook","enabled":true}]}`), http.StatusOK)
	made := decodeAs[HookSecret](t, call(h, "POST", "/v1/workflows/"+flow.ID+"/hooks/hook1/secret", "secret", ""), http.StatusCreated)
	if made.URL != "https://my-mac.example.ts.net/v1/hooks/inbox/hook1" {
		t.Fatalf("url = %s", made.URL)
	}
	rec := callHook(h, "/v1/hooks/inbox/hook1", made.Secret, "hi", func(r *http.Request) { r.Host = "my-mac.example.ts.net" })
	if rec.Code != http.StatusAccepted {
		t.Errorf("a call at the public address: %d %s", rec.Code, rec.Body)
	}
	if rec := callHook(h, "/v1/hooks/inbox/hook1", made.Secret, "hi", func(r *http.Request) { r.Host = "evil.example" }); rec.Code != http.StatusForbidden {
		t.Errorf("a call at another name: %d", rec.Code)
	}
}
