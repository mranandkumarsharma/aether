package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func stream(h http.Handler, path, lastID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Accept", "text/event-stream")
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestEventStream(t *testing.T) {
	h := newHandler(t)
	var a Agent
	var x Execution
	rec := call(h, "POST", "/v1/agents", "secret", `{"name":"a","model":"fake:echo"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	rec = call(h, "POST", "/v1/agents/"+a.ID+"/executions", "secret", `{"input":"hi"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	path := "/v1/executions/" + x.ID + "/events"

	// The stream stays open until the execution ends.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- stream(h, path, "") }()
	select {
	case <-done:
		t.Fatal("stream of a queued execution ended early")
	case <-time.After(300 * time.Millisecond):
	}
	call(h, "POST", "/v1/executions/"+x.ID+"/cancel", "secret", "")
	select {
	case rec = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not end")
	}
	body := rec.Body.String()
	for _, want := range []string{"id: 1\nevent: execution.created\n", "id: 3\nevent: execution.cancelled\n",
		"event: end\ndata: {\"state\":\"CANCELLED\"}\n\n"} {
		if !strings.Contains(body, want) {
			t.Fatalf("stream lacks %q:\n%s", want, body)
		}
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("content type = %s", got)
	}

	resumed := stream(h, path, "2").Body.String()
	if strings.Contains(resumed, "execution.created") || !strings.Contains(resumed, "id: 3\n") {
		t.Fatalf("resumed stream:\n%s", resumed)
	}
	if rec := stream(h, path, "x"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad Last-Event-ID = %d", rec.Code)
	}
}
