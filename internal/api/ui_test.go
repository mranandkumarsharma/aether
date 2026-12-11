package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func browse(h http.Handler, method, path, session, body string, change func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:7878"
	if session != "" {
		req.Header.Set("Authorization", "Aether-Session "+session)
	}
	if change != nil {
		change(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func signedIn(t *testing.T, h http.Handler) string {
	t.Helper()
	var code UICode
	rec := call(h, "POST", "/v1/ui/codes", "secret", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &code); err != nil || code.Code == "" {
		t.Fatalf("code = %d %s", rec.Code, rec.Body)
	}
	body, _ := json.Marshal(code)
	var session UISession
	rec = browse(h, "POST", "/v1/ui/sessions", "", string(body), nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || session.Session == "" {
		t.Fatalf("session = %d %s", rec.Code, rec.Body)
	}
	if again := browse(h, "POST", "/v1/ui/sessions", "", string(body), nil); again.Code != http.StatusUnauthorized {
		t.Fatalf("a code was used twice: %d", again.Code)
	}
	return session.Session
}

func TestDashboardSession(t *testing.T) {
	h := newHandler(t)
	session := signedIn(t, h)
	if rec := browse(h, "GET", "/v1/executions", session, "", nil); rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}

	// Nothing that grants access is open to a browser.
	for _, c := range [][3]string{
		{"POST", "/v1/agents", `{"name":"x","model":"fake:echo"}`},
		{"PUT", "/v1/agents", `{"name":"x","model":"fake:echo"}`},
		{"DELETE", "/v1/memories/x", ""},
		{"POST", "/v1/ui/codes", ""},
	} {
		if rec := browse(h, c[0], c[1], session, c[2], nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s = %d", c[0], c[1], rec.Code)
		}
	}

	for name, change := range map[string]func(*http.Request){
		"rebound name": func(r *http.Request) { r.Host = "attacker.example:7878" },
		"other origin": func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:3000") },
		"cookie only": func(r *http.Request) {
			r.Header.Del("Authorization")
			r.AddCookie(&http.Cookie{Name: "aether-session", Value: session})
		},
		"as bearer": func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+session) },
	} {
		if rec := browse(h, "GET", "/v1/executions", session, "", change); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec := browse(h, "GET", "/v1/executions", "made-up", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("unknown session = %d", rec.Code)
	}
}

// The token is never accepted on the network port.
func TestNetworkPortRefusesTheToken(t *testing.T) {
	h := newServer(t).NetworkHandler()
	if rec := call(h, "GET", "/v1/agents", "secret", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("token over the network = %d", rec.Code)
	}
	if rec := call(h, "GET", "/v1/health", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("health = %d", rec.Code)
	}
}

func TestReplacedVersionsCannotBeStarted(t *testing.T) {
	h := newHandler(t)
	put := func(instructions string) string {
		var a Agent
		rec := call(h, "PUT", "/v1/agents", "secret", `{"name":"v","model":"fake:echo","instructions":"`+instructions+`"}`)
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	old, current := put("one"), put("two")
	if rec := call(h, "POST", "/v1/agents/"+old+"/executions", "secret", `{"input":"x"}`); rec.Code != http.StatusConflict {
		t.Fatalf("old version = %d %s", rec.Code, rec.Body)
	}
	if rec := call(h, "POST", "/v1/agents/"+current+"/executions", "secret", `{"input":"x"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("current version = %d %s", rec.Code, rec.Body)
	}
}

func TestAdminSessionMayGrantAccess(t *testing.T) {
	h := newHandler(t)
	var code UICode
	rec := call(h, "POST", "/v1/ui/codes", "secret", `{"admin":true}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &code); err != nil {
		t.Fatal(err)
	}
	var session UISession
	rec = browse(h, "POST", "/v1/ui/sessions", "", `{"code":"`+code.Code+`"}`, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || !session.Admin {
		t.Fatalf("session = %s", rec.Body)
	}
	if rec := browse(h, "PUT", "/v1/agents", session.Session, `{"name":"x","model":"fake:echo"}`, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	// It still cannot make more sessions, register code, or be used elsewhere.
	if rec := browse(h, "POST", "/v1/ui/codes", session.Session, `{"admin":true}`, nil); rec.Code != http.StatusForbidden {
		t.Errorf("new code = %d", rec.Code)
	}
	python := `{"name":"p","model":"fake:echo","python_tools":[{"name":"t"}]}`
	if rec := browse(h, "PUT", "/v1/agents", session.Session, python, nil); rec.Code != http.StatusForbidden {
		t.Errorf("python tools = %d", rec.Code)
	}
	rebound := func(r *http.Request) { r.Host = "attacker.example:7878" }
	if rec := browse(h, "PUT", "/v1/agents", session.Session, `{}`, rebound); rec.Code != http.StatusUnauthorized {
		t.Errorf("rebound = %d", rec.Code)
	}
}

func TestRemovingAgentsAndWorkflows(t *testing.T) {
	h := newHandler(t)
	create := func() Agent {
		var a Agent
		rec := call(h, "PUT", "/v1/agents", "secret", `{"name":"gone","model":"fake:echo"}`)
		if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	session := signedIn(t, h)
	// The same name can be created and removed repeatedly.
	for range 3 {
		a := create()
		var flow Workflow
		rec := call(h, "PUT", "/v1/workflows", "secret", `{"name":"f","steps":[{"id":"a","type":"agent","agent":"gone","input":"x"}]}`)
		if err := json.Unmarshal(rec.Body.Bytes(), &flow); err != nil || flow.ID == "" {
			t.Fatalf("workflow = %s", rec.Body)
		}
		if rec := browse(h, "DELETE", "/v1/agents/"+a.ID, session, "", nil); rec.Code != http.StatusForbidden {
			t.Fatalf("an ordinary session removed an agent: %d", rec.Code)
		}
		for _, path := range []string{"/v1/agents/" + a.ID, "/v1/workflows/" + flow.ID} {
			if rec := call(h, "DELETE", path, "secret", ""); rec.Code != http.StatusOK {
				t.Fatalf("delete %s = %d %s", path, rec.Code, rec.Body)
			}
			if rec := call(h, "DELETE", path, "secret", ""); rec.Code != http.StatusNotFound {
				t.Fatalf("delete twice %s = %d", path, rec.Code)
			}
		}
		if rec := call(h, "POST", "/v1/agents/"+a.ID+"/executions", "secret", `{"input":"x"}`); rec.Code != http.StatusConflict {
			t.Fatalf("ran a removed agent: %d", rec.Code)
		}
		if rec := call(h, "GET", "/v1/agents", "secret", ""); strings.Contains(rec.Body.String(), "gone") {
			t.Fatalf("still listed: %s", rec.Body)
		}
	}
}

func TestDashboardPages(t *testing.T) {
	h := newHandler(t)
	rec := browse(h, "GET", "/ui/", "", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("page = %d %v", rec.Code, rec.Header())
	}
	// The page's scripts live in folders, and a browser runs them as modules
	// only if they are served as JavaScript.
	for _, path := range []string{"/ui/app.js", "/ui/core/dom.js", "/ui/views/runs.js"} {
		rec := browse(h, "GET", path, "", "", nil)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("%s = %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
	}
}
