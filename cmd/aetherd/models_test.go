package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelsSayWhetherTheirProviderHasAKey(t *testing.T) {
	asked := map[string]int{}
	keys := map[string]func(context.Context) (string, error){
		"groq": func(context.Context) (string, error) { asked["groq"]++; return "gsk_secret", nil },
		"gemini": func(context.Context) (string, error) {
			asked["gemini"]++
			return "", errors.New("no API key; run: security add-generic-password")
		},
	}
	got := modelLister(keys, false, nil)(context.Background())
	if len(got) != len(catalog) {
		t.Fatalf("models = %+v", got)
	}
	for _, m := range got {
		ready := strings.HasPrefix(m.ID, "groq:")
		if m.Ready != ready || (m.Hint == "") == !ready {
			t.Errorf("%s: ready %v, hint %q", m.ID, m.Ready, m.Hint)
		}
		if strings.Contains(m.Hint+m.Label+m.ID, "gsk_") {
			t.Errorf("%s shows the key", m.ID)
		}
		if strings.HasPrefix(m.ID, "fake:") {
			t.Errorf("test model offered outside tests: %s", m.ID)
		}
	}
	if asked["groq"] != 1 || asked["gemini"] != 1 {
		t.Errorf("keys looked up %v times", asked)
	}

	// Under test, the stand-in models come first and are ready.
	got = modelLister(keys, true, nil)(context.Background())
	if len(got) != len(catalog)+len(testModels) || got[0].ID != "fake:echo" || !got[0].Ready {
		t.Errorf("test models = %+v", got)
	}
}

func TestModelsOnThisMacAreOfferedWhenTheirServerRuns(t *testing.T) {
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"object":"list","data":[{"id":"qwen3.5:9b"},{"id":"gemma4:e4b"}]}`))
	}))
	list := localLister(server.URL + "/v1")
	got := modelLister(nil, false, list)(context.Background())
	if len(got) < 2 || got[0].ID != "local:gemma4:e4b" || got[1].ID != "local:qwen3.5:9b" || !got[1].Ready || got[1].Label != "Local · qwen3.5:9b" {
		t.Fatalf("models = %+v", got)
	}
	// Asked again soon, the server is not asked again.
	list(context.Background())
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	// No server: no local models, and nothing else changes.
	server.Close()
	if got := localLister(server.URL + "/v1")(context.Background()); len(got) != 0 {
		t.Errorf("with no server: %+v", got)
	}
	t.Setenv("AETHER_TEST_MODELS", "1")
	if url := defaultLocal(); url != "" {
		t.Errorf("under test, a local server is looked for at %q", url)
	}
	t.Setenv("AETHER_LOCAL_URL", "http://127.0.0.1:1234/v1")
	if url := defaultLocal(); url != "http://127.0.0.1:1234/v1" {
		t.Errorf("AETHER_LOCAL_URL ignored: %q", url)
	}
}

// A page closed while the models are looked up does not hide the local ones
// from the next page.
func TestAPageThatLeavesDoesNotHideTheLocalModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data":[{"id":"qwen3.5:9b"}]}`))
	}))
	defer server.Close()
	list := localLister(server.URL + "/v1")
	gone, leave := context.WithCancel(context.Background())
	leave()
	list(gone)
	if got := list(context.Background()); len(got) != 1 {
		t.Errorf("models = %+v", got)
	}
}
