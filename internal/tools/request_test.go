package tools

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
)

// site is a local server standing in for api.example.com.
type site struct {
	mu       sync.Mutex
	requests []string
	other    int
}

func (s *site) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+string(body))
		s.mu.Unlock()
		switch r.URL.Path {
		case "/created":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":7}`)
		case "/empty":
			w.WriteHeader(http.StatusNoContent)
		case "/away":
			http.Redirect(w, r, "https://elsewhere.test/other", http.StatusTemporaryRedirect)
		case "/elsewhere":
			s.mu.Lock()
			s.other++
			s.mu.Unlock()
		case "/rejected":
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusUnprocessableEntity)
			io.WriteString(w, "name is taken")
		case "/gateway":
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, "upstream timed out")
		case "/dropped":
			// The request arrived, and then the connection died.
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
		}
	})
}

func (s *site) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func TestHTTPRequest(t *testing.T) {
	e := newEnv(t)
	api := &site{}
	server := httptest.NewTLSServer(api.handler())
	defer server.Close()
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.InsecureSkipVerify = true
	reach := true
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		if !reach {
			return nil, errors.New("no route")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	e.r.Web.HTTP = &http.Client{Transport: transport}
	a := e.agent(t, agent.Agent{Tools: []string{"http_request"}, Options: agent.Options{Hosts: []string{"api.example.com"}}})
	call := func(args string) (string, error) { return e.call(t, a, "http_request", args) }

	if _, readOnly, ask, _ := e.r.Info(a, "http_request"); readOnly || !ask {
		t.Fatalf("read only = %v, needs approval = %v", readOnly, ask)
	}
	out, err := call(`{"method":"POST","url":"https://api.example.com/created","body":"{\"name\":\"x\"}"}`)
	if err != nil || out != "status 201\n{\"id\":7}" {
		t.Fatalf("post = %q, %v", out, err)
	}
	if out, err = call(`{"method":"DELETE","url":"https://api.example.com/empty"}`); err != nil || out != "status 204\n" {
		t.Fatalf("delete = %q, %v", out, err)
	}
	if out, err = call(`{"method":"PUT","url":"https://api.example.com/created","body":"plain","content_type":"text"}`); err != nil {
		t.Fatalf("put = %q, %v", out, err)
	}
	want := []string{
		`POST /created application/json {"name":"x"}`,
		"DELETE /empty  ",
		"PUT /created text/plain; charset=utf-8 plain",
	}
	if got := api.seen(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("the site received %q, want %q", got, want)
	}

	// The person sees exactly what would be sent.
	summary, _, err := e.r.Preview(context.Background(), a, "http_request",
		`{"method":"POST","url":"https://api.example.com/created","body":"{\"a\":\"b\"}"}`)
	if err != nil || !strings.Contains(summary, "POST https://api.example.com/created") ||
		!strings.Contains(summary, "Body:\n{\"a\":\"b\"}") {
		t.Fatalf("preview = %q, %v", summary, err)
	}
	// An approval covers that request and no other.
	_, pre, _ := e.r.Preview(context.Background(), a, "http_request", `{"method":"POST","url":"https://api.example.com/created","body":"{}"}`)
	_, err = e.r.Invoke(context.Background(), a, execution.Call{Name: "http_request", Precondition: pre,
		Arguments: `{"method":"POST","url":"https://api.example.com/created","body":"{\"other\":1}"}`})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a different body used the approval: %v", err)
	}
	if _, err := e.r.Invoke(context.Background(), a, execution.Call{Name: "http_request",
		Arguments: `{"method":"POST","url":"https://api.example.com/created"}`}); err == nil {
		t.Fatal("ran without approval")
	}
	if n := len(api.seen()); n != 3 {
		t.Fatalf("the site received %d requests, want 3", n)
	}

	for name, args := range map[string]string{
		"a read":              `{"method":"GET","url":"https://api.example.com/created"}`,
		"no method":           `{"url":"https://api.example.com/created"}`,
		"another host":        `{"method":"POST","url":"https://evil.example.org/x"}`,
		"a look-alike host":   `{"method":"POST","url":"https://api.example.com.evil.test/x"}`,
		"plain http":          `{"method":"POST","url":"http://api.example.com/x"}`,
		"another port":        `{"method":"POST","url":"https://api.example.com:8443/x"}`,
		"a user in the url":   `{"method":"POST","url":"https://user@api.example.com/x"}`,
		"a body not json":     `{"method":"POST","url":"https://api.example.com/x","body":"{oops"}`,
		"a hidden character":  `{"method":"POST","url":"https://api.example.com/x","body":"{\"a\":\"\u0007\"}"}`,
		"a text direction":    `{"method":"POST","url":"https://api.example.com/x","content_type":"text","body":"a‮b"}`,
		"an unknown type":     `{"method":"POST","url":"https://api.example.com/x","content_type":"xml"}`,
		"a body too large":    `{"method":"POST","url":"https://api.example.com/x","content_type":"text","body":"` + strings.Repeat("a", 32<<10+1) + `"}`,
		"an unknown argument": `{"method":"POST","url":"https://api.example.com/x","header":"x"}`,
	} {
		if out, err := call(args); err == nil {
			t.Errorf("%s: sent it: %q", name, out)
		}
	}

	// A redirect is not followed, and the site may have acted.
	if _, err = call(`{"method":"POST","url":"https://api.example.com/away"}`); !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Errorf("redirect: %v", err)
	}
	if api.other != 0 {
		t.Error("followed a redirect")
	}
	// The site said no: it did not act.
	if _, err = call(`{"method":"POST","url":"https://api.example.com/rejected"}`); err == nil ||
		errors.Is(err, execution.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "422: name is taken") {
		t.Errorf("rejected: %v", err)
	}
	// The site broke while handling it, and may have acted before it did.
	if _, err = call(`{"method":"POST","url":"https://api.example.com/gateway"}`); !errors.Is(err, execution.ErrOutcomeUnknown) ||
		!strings.Contains(err.Error(), "502") {
		t.Errorf("gateway: %v", err)
	}
	// The request arrived and the answer did not: it is not retried or guessed.
	if _, err = call(`{"method":"POST","url":"https://api.example.com/dropped"}`); !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Errorf("dropped: %v", err)
	}
	// Never sent: it certainly did not happen.
	reach = false
	if _, err = call(`{"method":"POST","url":"https://api.example.com/created"}`); err == nil || errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Errorf("unreachable: %v", err)
	}
}

func TestHTTPRequestNeedsHostsLikeWebFetch(t *testing.T) {
	e := newEnv(t)
	for name, a := range map[string]agent.Agent{
		"no hosts":          {Tools: []string{"http_request"}},
		"hosts but no tool": {Options: agent.Options{Hosts: []string{"api.example.com"}}},
	} {
		if err := e.r.Prepare(&a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
