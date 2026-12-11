package groq

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aether/internal/inference"
)

const testKey = "test-key-not-real"

// serve points a provider at a local handler and records requested waits.
func serve(t *testing.T, h http.HandlerFunc) (*Provider, *[]time.Duration) {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	p := New(func(context.Context) (string, error) { return testKey, nil })
	p.baseURL = server.URL
	waits := &[]time.Duration{}
	p.wait = func(_ context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		return nil
	}
	return p, waits
}

const answer = `{"choices":[{"message":{"role":"assistant","content":"hi","reasoning":"hmm"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":5,"completion_tokens":2}}`

func TestRequestAndToolCallMapping(t *testing.T) {
	var sent map[string]any
	p, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("request = %s", r.URL.Path)
		}
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &sent); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[
			{"id":"c2","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]},
			"finish_reason":"tool_calls"}]}`)
	})
	got, err := p.Generate(context.Background(), inference.GenerateRequest{
		Model: "m", Instructions: "be brief",
		Messages: []inference.Message{
			{Role: inference.RoleUser, Text: "q"},
			{Role: inference.RoleAssistant, ToolCalls: []inference.ToolCall{{ID: "c1", Name: "list_files", Arguments: "{}"}}},
			{Role: inference.RoleTool, ToolCallID: "c1", Text: ""},
		},
		Tools: []inference.ToolDefinition{{Name: "read_file", Parameters: json.RawMessage(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.FinishReason != inference.FinishToolCalls || len(got.ToolCalls) != 1 ||
		got.ToolCalls[0] != (inference.ToolCall{ID: "c2", Name: "read_file", Arguments: `{"path":"a"}`}) {
		t.Fatalf("response = %+v", got)
	}
	data, _ := json.Marshal(sent["messages"])
	want := `[{"content":"be brief","role":"system"},{"content":"q","role":"user"},` +
		`{"content":"","role":"assistant","tool_calls":[{"function":{"arguments":"{}","name":"list_files"},"id":"c1","type":"function"}]},` +
		`{"content":"","role":"tool","tool_call_id":"c1"}]`
	if string(data) != want {
		t.Fatalf("messages = %s", data)
	}
}

func TestRateLimitIsRetried(t *testing.T) {
	calls := 0
	p, waits := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, answer)
	})
	got, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "m"})
	if err != nil || got.Text != "hi" || got.Usage.InputTokens != 5 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(*waits) != 1 || (*waits)[0] != 7*time.Second {
		t.Fatalf("waits = %v", *waits)
	}
}

func TestFailures(t *testing.T) {
	cases := map[string]struct {
		handler http.HandlerFunc
		want    string
		calls   int
	}{
		"echoed key is redacted": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
			io.WriteString(w, `{"error":{"message":"bad key `+testKey+`"}}`)
		}, "[redacted]", 1},
		"long rate limit": {func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(429)
		}, "try again in 1h", 1},
		"endless rate limit": {func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
		}, "HTTP 429", maxAttempts},
		"malformed tool call twice": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"bad call","code":"tool_use_failed"}}`)
		}, "bad call", 2},
		"server error": {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }, "HTTP 500", 1},
		"redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}, "HTTP 307", 1},
		"not json": {func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "<html>") }, "unreadable", 1},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			p, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				c.handler(w, r)
			})
			_, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "m"})
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), testKey) {
				t.Fatalf("err = %v", err)
			}
			if calls != c.calls {
				t.Errorf("calls = %d, want %d", calls, c.calls)
			}
		})
	}
}

func TestCancellation(t *testing.T) {
	release := make(chan struct{})
	p, _ := serve(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) }) // Runs before the server closes.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := p.Generate(ctx, inference.GenerateRequest{Model: "m"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingKeySendsNothing(t *testing.T) {
	p, _ := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("request was sent") })
	p.key = func(context.Context) (string, error) { return "", errors.New("no API key") }
	if _, err := p.Generate(context.Background(), inference.GenerateRequest{}); err == nil {
		t.Fatal("expected an error")
	}
}
