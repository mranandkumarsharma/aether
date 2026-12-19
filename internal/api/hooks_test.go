package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aether/internal/workflow"
)

// callHook calls a webhook as a program on this Mac would.
func callHook(h http.Handler, path, secret, body string, edit func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Host = "127.0.0.1:7878"
	if secret != "" {
		req.Header.Set(HookHeader, secret)
	}
	if edit != nil {
		edit(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWebhookStartsARunWithItsSecret(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	steps := `"steps":[{"id":"a","type":"agent","agent":"e","input":"{{input}}"}]`
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"inbox",`+steps+`,"triggers":[{"id":"hook1","type":"webhook","enabled":true}]}`), http.StatusOK)
	path := "/v1/hooks/inbox/hook1"

	// Without a secret made, no call is taken.
	if rec := callHook(h, path, "whs_guess", "hi", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("before a secret: %d %s", rec.Code, rec.Body)
	}
	// Only the token or an admin session may make one, and it names the address.
	secretPath := "/v1/workflows/" + flow.ID + "/hooks/hook1/secret"
	made := decodeAs[HookSecret](t, call(h, "POST", secretPath, "secret", ""), http.StatusCreated)
	if !strings.HasPrefix(made.Secret, "whs_") || made.URL != "http://127.0.0.1:7878"+path || made.Header != HookHeader {
		t.Fatalf("secret = %+v", made)
	}
	if rec := call(h, "POST", "/v1/workflows/"+flow.ID+"/hooks/nope/secret", "secret", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a secret for no webhook: %d", rec.Code)
	}

	for why, c := range map[string]struct {
		secret string
		edit   func(*http.Request)
		want   int
	}{
		"wrong secret": {"whs_wrong", nil, http.StatusUnauthorized},
		"no secret":    {"", nil, http.StatusUnauthorized},
		"from a page":  {made.Secret, func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") }, http.StatusForbidden},
		"other host":   {made.Secret, func(r *http.Request) { r.Host = "evil.example:7878" }, http.StatusForbidden},
		"not text":     {made.Secret, func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("\xff\xfe")) }, http.StatusBadRequest},
	} {
		if rec := callHook(h, path, c.secret, "hi", c.edit); rec.Code != c.want {
			t.Errorf("%s: %d %s", why, rec.Code, rec.Body)
		}
	}
	if rec := callHook(h, "/v1/hooks/inbox/other", made.Secret, "hi", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown webhook: %d", rec.Code)
	}

	// The right secret starts a run with the body as its input.
	started := decodeAs[HookRun](t, callHook(h, path, made.Secret, `{"subject":"hello"}`, nil), http.StatusAccepted)
	run, _, err := s.Store.GetRun(context.Background(), started.RunID)
	if err != nil || run.Input != `{"subject":"hello"}` || run.TriggerID != "hook1" {
		t.Fatalf("run = %+v, %v", run, err)
	}
	// While that run is going, another call waits its turn.
	if rec := callHook(h, path, made.Secret, "again", nil); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("a call while busy: %d %s", rec.Code, rec.Body)
	}

	// A new secret replaces the old one.
	fresh := decodeAs[HookSecret](t, call(h, "POST", secretPath, "secret", ""), http.StatusCreated)
	if rec := callHook(h, path, made.Secret, "hi", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("the old secret still works: %d", rec.Code)
	}

	// The activity names the address and what the calls did, without the secret.
	list := decodeAs[WorkflowTimerList](t, call(h, "GET", "/v1/workflows/"+flow.ID+"/timers", "secret", ""), http.StatusOK)
	hook := list.Timers[0]
	if hook.Type != workflow.TriggerWebhook || hook.URL != made.URL || hook.SecretAt == nil || hook.NextAt != nil {
		t.Fatalf("listed = %+v", hook)
	}
	outcomes := map[string]int{}
	for _, e := range hook.Events {
		outcomes[e.Outcome]++
	}
	if outcomes[workflow.TimerStarted] != 1 || outcomes[workflow.TimerSkipped] != 1 || outcomes[workflow.TimerRefused] < 3 {
		t.Errorf("events = %+v", hook.Events)
	}
	body := call(h, "GET", "/v1/workflows/"+flow.ID+"/timers", "secret", "").Body.String()
	if strings.Contains(body, made.Secret) || strings.Contains(body, fresh.Secret) {
		t.Error("the activity shows a secret")
	}

	// Switched off, a call is refused even with the secret.
	call(h, "PUT", "/v1/workflows", "secret", `{"name":"inbox",`+steps+`,"triggers":[{"id":"hook1","type":"webhook"}]}`)
	if rec := callHook(h, path, fresh.Secret, "hi", nil); rec.Code != http.StatusConflict {
		t.Errorf("a call while off: %d %s", rec.Code, rec.Body)
	}
}

func TestWebhookSecretsNeedAnAdmin(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	for _, r := range s.routes() {
		if strings.Contains(r.pattern, "/secret") && r.browser {
			t.Errorf("%s is open to a plain dashboard session", r.pattern)
		}
	}
	// A body that is too large is refused.
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"big","steps":[{"id":"a","type":"agent","agent":"e","input":"{{input}}"}],"triggers":[{"id":"h","type":"webhook","enabled":true}]}`), http.StatusOK)
	made := decodeAs[HookSecret](t, call(h, "POST", "/v1/workflows/"+flow.ID+"/hooks/h/secret", "secret", ""), http.StatusCreated)
	if rec := callHook(h, "/v1/hooks/big/h", made.Secret, strings.Repeat("x", maxHookBody+1), nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a large body: %d", rec.Code)
	}
}
