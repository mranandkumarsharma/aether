// Package inferencetest is the contract every provider adapter must satisfy.
// It runs each adapter against a local server that replies in that provider's
// format.
package inferencetest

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
	"aether/internal/inference/httpapi"
)

// Key is the fake credential given to adapters.
const Key = "test-key-not-real"

// Adapter describes how to build a provider and the replies its API would send.
type Adapter struct {
	New func(key func(context.Context) (string, error)) (inference.ModelProvider, *httpapi.Client)
	// ToolCall asks for read_file with {"path":"a"} under ID "call_1".
	ToolCall string
	// Answer replies "hi" using 5 input and 2 output tokens.
	Answer string
	// Truncated is cut off while proposing a tool call.
	Truncated string
	// The same replies as server-sent events. StreamAnswer sends "h" then "i".
	StreamToolCall, StreamAnswer, StreamTruncated string
	// StreamError reports a failure with the message "went wrong" partway.
	StreamError string
}

// Events formats data as server-sent events.
func Events(data ...string) string {
	var out strings.Builder
	for _, d := range data {
		out.WriteString("data: " + d + "\n\n")
	}
	return out.String()
}

// Run checks one adapter against the shared contract.
func Run(t *testing.T, a Adapter) {
	t.Helper()
	start := func(t *testing.T, h http.HandlerFunc) inference.ModelProvider {
		t.Helper()
		server := httptest.NewServer(h)
		t.Cleanup(server.Close)
		p, api := a.New(func(context.Context) (string, error) { return Key, nil })
		api.BaseURL = server.URL
		api.Wait = func(context.Context, time.Duration) error { return nil }
		return p
	}
	user := []inference.Message{{Role: inference.RoleUser, Text: "question-marker"}}
	tools := []inference.ToolDefinition{{Name: "read_file", Description: "d", Parameters: json.RawMessage(`{"type":"object"}`)}}
	ctx := context.Background()

	t.Run("tool round trip", func(t *testing.T) {
		var bodies []string
		p := start(t, func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(data))
			if strings.Contains(r.URL.String(), Key) || strings.Contains(string(data), Key) {
				t.Error("key was sent outside the headers")
			}
			if len(bodies) == 1 {
				io.WriteString(w, a.ToolCall)
				return
			}
			io.WriteString(w, a.Answer)
		})
		req := inference.GenerateRequest{Model: "model-marker", Instructions: "instruction-marker", Messages: user, Tools: tools}
		first, err := p.Generate(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		want := inference.ToolCall{ID: "call_1", Name: "read_file", Arguments: `{"path":"a"}`}
		if first.FinishReason != inference.FinishToolCalls || len(first.ToolCalls) != 1 || first.ToolCalls[0] != want {
			t.Fatalf("first = %+v", first)
		}

		req.Messages = append(req.Messages,
			inference.Message{Role: inference.RoleAssistant, ToolCalls: first.ToolCalls, ProviderData: first.ProviderData},
			inference.Message{Role: inference.RoleTool, ToolCallID: "call_1", Text: "result-marker"})
		second, err := p.Generate(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if second.Text != "hi" || second.FinishReason != inference.FinishStop || len(second.ToolCalls) != 0 ||
			second.Usage != (inference.Usage{InputTokens: 5, OutputTokens: 2}) {
			t.Fatalf("second = %+v", second)
		}
		for _, marker := range []string{"model-marker", "instruction-marker", "question-marker", "read_file", "call_1", "result-marker"} {
			if !strings.Contains(bodies[1], marker) {
				t.Errorf("follow-up request lacks %q: %s", marker, bodies[1])
			}
		}
	})

	t.Run("truncated tool call is not run", func(t *testing.T) {
		p := start(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, a.Truncated) })
		got, err := p.Generate(ctx, inference.GenerateRequest{Model: "m", Messages: user})
		if err != nil || got.FinishReason != inference.FinishLength || len(got.ToolCalls) != 0 {
			t.Fatalf("got %+v, %v", got, err)
		}
	})

	t.Run("failures", func(t *testing.T) {
		cases := map[string]struct {
			status int
			header string
			body   string
			want   string
			calls  int
		}{
			"echoed key is redacted": {401, "", `{"error":{"message":"bad ` + Key + `"}}`, "[redacted]", 1},
			"long rate limit":        {429, "3600", "", "try again in 1h", 1},
			"long delay in body":     {429, "", `{"error":{"details":[{"retryDelay":"7200s"}]}}`, "try again in 2h", 1},
			"endless rate limit":     {429, "1", "", "HTTP 429", httpapi.MaxAttempts},
			"overloaded":             {503, "1", "", "HTTP 503", httpapi.MaxAttempts},
			"server error":           {500, "", "", "HTTP 500", 3},
			"bad gateway":            {502, "", "", "HTTP 502", 3},
			"gateway timeout":        {504, "", "", "HTTP 504", 3},
			"bad request":            {400, "", "", "HTTP 400", 1},
			"redirect":               {307, "", "", "HTTP 307", 1},
			"not json":               {200, "", "<html>", "unreadable", 1},
		}
		for name, c := range cases {
			t.Run(name, func(t *testing.T) {
				calls := 0
				p := start(t, func(w http.ResponseWriter, _ *http.Request) {
					calls++
					if c.header != "" {
						w.Header().Set("Retry-After", c.header)
					}
					w.Header().Set("Location", "/elsewhere")
					w.WriteHeader(c.status)
					io.WriteString(w, c.body)
				})
				_, err := p.Generate(ctx, inference.GenerateRequest{Model: "m", Messages: user})
				if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), Key) {
					t.Fatalf("err = %v", err)
				}
				if calls != c.calls {
					t.Errorf("calls = %d, want %d", calls, c.calls)
				}
			})
		}
	})

	stream := func(into *[]string) inference.GenerateRequest {
		return inference.GenerateRequest{Model: "m", Messages: user, Tools: tools,
			OnText: func(soFar string) { *into = append(*into, soFar) }}
	}

	t.Run("streamed tool round trip", func(t *testing.T) {
		var bodies []string
		p := start(t, func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(data))
			if len(bodies) == 1 {
				io.WriteString(w, a.StreamToolCall)
				return
			}
			io.WriteString(w, a.StreamAnswer)
		})
		var seen []string
		req := stream(&seen)
		first, err := p.Generate(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		want := inference.ToolCall{ID: "call_1", Name: "read_file", Arguments: `{"path":"a"}`}
		if first.FinishReason != inference.FinishToolCalls || len(first.ToolCalls) != 1 || first.ToolCalls[0] != want {
			t.Fatalf("first = %+v", first)
		}
		req.Messages = append(req.Messages,
			inference.Message{Role: inference.RoleAssistant, ToolCalls: first.ToolCalls, ProviderData: first.ProviderData},
			inference.Message{Role: inference.RoleTool, ToolCallID: "call_1", Text: "result-marker"})
		second, err := p.Generate(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if second.Text != "hi" || second.FinishReason != inference.FinishStop ||
			second.Usage != (inference.Usage{InputTokens: 5, OutputTokens: 2}) {
			t.Fatalf("second = %+v", second)
		}
		if strings.Join(seen, "|") != "h|hi" {
			t.Errorf("progress = %q", seen)
		}
		for _, body := range bodies {
			if !strings.Contains(body, `"stream":true`) {
				t.Errorf("did not ask for a stream: %s", body)
			}
		}
	})

	t.Run("streamed truncated tool call is not run", func(t *testing.T) {
		p := start(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, a.StreamTruncated) })
		var seen []string
		got, err := p.Generate(ctx, stream(&seen))
		if err != nil || got.FinishReason != inference.FinishLength || len(got.ToolCalls) != 0 {
			t.Fatalf("got %+v, %v", got, err)
		}
	})

	t.Run("a cut off stream starts again", func(t *testing.T) {
		calls := 0
		p := start(t, func(w http.ResponseWriter, _ *http.Request) {
			if calls++; calls == 1 {
				// Everything but the event that ends the answer.
				events := strings.Split(a.StreamAnswer, "\n\n")
				io.WriteString(w, strings.Join(events[:len(events)-3], "\n\n")+"\n\n")
				return
			}
			io.WriteString(w, a.StreamAnswer)
		})
		var seen []string
		got, err := p.Generate(ctx, stream(&seen))
		// The second attempt's text does not follow on from the first's.
		if err != nil || got.Text != "hi" || calls != 2 || seen[len(seen)-1] != "hi" {
			t.Fatalf("got %+v, %v after %d calls; progress %q", got, err, calls, seen)
		}
	})

	t.Run("failure partway through a stream", func(t *testing.T) {
		p := start(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, a.StreamError) })
		var seen []string
		if _, err := p.Generate(ctx, stream(&seen)); err == nil || !strings.Contains(err.Error(), "went wrong") ||
			strings.Contains(err.Error(), Key) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("brief faults are retried", func(t *testing.T) {
		for name, fault := range map[string]func(http.ResponseWriter){
			"server error": func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
			"dropped":      func(http.ResponseWriter) { panic(http.ErrAbortHandler) },
			"cut off midway": func(w http.ResponseWriter) {
				w.Header().Set("Content-Length", "1000")
				io.WriteString(w, "{")
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			},
		} {
			t.Run(name, func(t *testing.T) {
				calls := 0
				p := start(t, func(w http.ResponseWriter, _ *http.Request) {
					if calls++; calls < 3 {
						fault(w)
						return
					}
					io.WriteString(w, a.Answer)
				})
				got, err := p.Generate(ctx, inference.GenerateRequest{Model: "m", Messages: user})
				if err != nil || got.Text != "hi" || calls != 3 {
					t.Fatalf("got %+v, %v after %d calls", got, err, calls)
				}
			})
		}
	})

	t.Run("cancelled while waiting to retry", func(t *testing.T) {
		p, api := a.New(func(context.Context) (string, error) { return Key, nil })
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.WriteHeader(http.StatusInternalServerError)
		}))
		t.Cleanup(server.Close)
		api.BaseURL = server.URL
		ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		_, err := p.Generate(ctx, inference.GenerateRequest{Model: "m", Messages: user})
		if !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
			t.Fatalf("err = %v after %d calls", err, calls)
		}
	})

	t.Run("cancellation", func(t *testing.T) {
		release := make(chan struct{})
		p := start(t, func(http.ResponseWriter, *http.Request) { <-release })
		t.Cleanup(func() { close(release) }) // Runs before the server closes.
		ctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		if _, err := p.Generate(ctx, inference.GenerateRequest{Model: "m", Messages: user}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("missing key sends nothing", func(t *testing.T) {
		p, api := a.New(func(context.Context) (string, error) { return "", errors.New("no API key") })
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("request was sent") }))
		t.Cleanup(server.Close)
		api.BaseURL = server.URL
		if _, err := p.Generate(ctx, inference.GenerateRequest{Model: "m", Messages: user}); err == nil {
			t.Fatal("expected an error")
		}
	})
}
