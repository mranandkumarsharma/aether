package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestChangesAnswerAtTheNextWrite(t *testing.T) {
	s := newServer(t)
	stop := make(chan struct{})
	s.Stop = stop
	h := s.Handler()
	first := decodeAs[Changes](t, call(h, "GET", "/v1/changes", "secret", ""), http.StatusOK)
	if first.Version == "" {
		t.Fatal("no version")
	}
	// A write while waiting answers the wait with a new version.
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- call(h, "GET", "/v1/changes?since="+first.Version, "secret", "") }()
	time.Sleep(100 * time.Millisecond)
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	select {
	case rec := <-done:
		got := decodeAs[Changes](t, rec, http.StatusOK)
		if got.Version == first.Version {
			t.Fatal("same version after a write")
		}
		first = got
	case <-time.After(3 * time.Second):
		t.Fatal("a write did not answer the wait")
	}
	// The daemon stopping ends a wait, so that it does not hold up shutting down.
	go func() { done <- call(h, "GET", "/v1/changes?since="+first.Version, "secret", "") }()
	time.Sleep(100 * time.Millisecond)
	close(stop)
	select {
	case rec := <-done:
		if got := decodeAs[Changes](t, rec, http.StatusOK); got.Version != first.Version {
			t.Fatalf("version moved: %q", got.Version)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stopping did not end the wait")
	}
}
