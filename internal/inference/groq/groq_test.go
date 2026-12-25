package groq

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"aether/internal/inference"
	"aether/internal/inference/httpapi"
	"aether/internal/inference/inferencetest"
)

const toolCallsField = `"tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a\"}"}}]`

func TestContract(t *testing.T) {
	inferencetest.Run(t, inferencetest.Adapter{
		New: func(key func(context.Context) (string, error)) (inference.ModelProvider, *httpapi.Client) {
			p := New(key)
			return p, p.API
		},
		ToolCall: `{"choices":[{"message":{"content":null,` + toolCallsField + `},"finish_reason":"tool_calls"}]}`,
		Answer: `{"choices":[{"message":{"content":"hi","reasoning":"hmm"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
		Truncated: `{"choices":[{"message":{` + toolCallsField + `},"finish_reason":"length"}]}`,
		StreamToolCall: inferencetest.Events(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, `[DONE]`),
		StreamAnswer: inferencetest.Events(
			`{"choices":[{"delta":{"role":"assistant","reasoning":"hmm"}}]}`,
			`{"choices":[{"delta":{"content":"h"}}]}`,
			`{"choices":[{"delta":{"content":"i"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}],"x_groq":{"usage":{"prompt_tokens":5,"completion_tokens":2}}}`,
			`[DONE]`),
		StreamTruncated: inferencetest.Events(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"pa"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}]}`, `[DONE]`),
		StreamError: inferencetest.Events(`{"choices":[{"delta":{"content":"h"}}]}`,
			`{"error":{"message":"went wrong `+inferencetest.Key+`","code":"server_error"}}`),
	})
}

func serve(t *testing.T, h http.HandlerFunc) *Provider {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	p := New(func(context.Context) (string, error) { return inferencetest.Key, nil })
	p.API.BaseURL = server.URL
	return p
}

func TestMessageFormat(t *testing.T) {
	var sent map[string]any
	p := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer "+inferencetest.Key {
			t.Errorf("request = %s", r.URL.Path)
		}
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &sent); err != nil {
			t.Error(err)
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	})
	_, err := p.Generate(context.Background(), inference.GenerateRequest{
		Model: "m", Instructions: "be brief",
		Messages: []inference.Message{
			{Role: inference.RoleUser, Text: "q"},
			{Role: inference.RoleAssistant, ToolCalls: []inference.ToolCall{{ID: "c1", Name: "list_files", Arguments: "{}"}}},
			{Role: inference.RoleTool, ToolCallID: "c1", Text: ""},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(sent["messages"])
	want := `[{"content":"be brief","role":"system"},{"content":"q","role":"user"},` +
		`{"content":"","role":"assistant","tool_calls":[{"function":{"arguments":"{}","name":"list_files"},"id":"c1","type":"function"}]},` +
		`{"content":"","role":"tool","tool_call_id":"c1"}]`
	if string(data) != want {
		t.Fatalf("messages = %s", data)
	}
}

func TestMalformedToolCallIsRetriedOnce(t *testing.T) {
	calls := 0
	p := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"bad call","code":"tool_use_failed"}}`)
	})
	if _, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "m"}); err == nil || calls != 2 {
		t.Fatalf("calls = %d, err = %v", calls, err)
	}
}

func TestACompatibleServerOnThisMac(t *testing.T) {
	var auth, model string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		var body struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		model = body.Model
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hello from here"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	}))
	defer server.Close()
	p := NewCompatible("local", server.URL, func(context.Context) (string, error) { return "", nil })
	got, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "qwen3.5:9b",
		Messages: []inference.Message{{Role: inference.RoleUser, Text: "hi"}}})
	if err != nil || got.Text != "hello from here" || model != "qwen3.5:9b" {
		t.Fatalf("got %+v, %v, model %q", got, err, model)
	}
	if auth != "" {
		t.Errorf("a key was sent: %q", auth)
	}
	if p.API.Provider != "local" {
		t.Errorf("provider = %q", p.API.Provider)
	}
}

func TestOnlyStandardServersAreAskedForUsage(t *testing.T) {
	for _, standard := range []bool{true, false} {
		var sent map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewDecoder(r.Body).Decode(&sent)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}`+"\n\n"+`data: {"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1}}`+"\n\ndata: [DONE]\n\n")
		}))
		p := New(func(context.Context) (string, error) { return "k", nil })
		if standard {
			p = NewCompatible("local", server.URL, func(context.Context) (string, error) { return "", nil })
		}
		p.API.BaseURL = server.URL
		got, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "m",
			Messages: []inference.Message{{Role: inference.RoleUser, Text: "x"}}, OnText: func(string) {}})
		server.Close()
		_, asked := sent["stream_options"]
		if err != nil || got.Text != "hi" || asked != standard {
			t.Errorf("standard %v: %+v %v, asked %v", standard, got, err, asked)
		}
		if standard && got.Usage.InputTokens != 4 {
			t.Errorf("usage = %+v", got.Usage)
		}
	}
}

// A server on this Mac has no key. What it says of a failure is shown as it
// said it, and as said by it, not by Groq.
func TestAFailureOfAServerWithNoKeyIsReadable(t *testing.T) {
	answer, status := `{"error":{"message":"model \"qwen\" not found"}}`, http.StatusNotFound
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(answer))
	}))
	defer server.Close()
	p := NewCompatible("local", server.URL, func(context.Context) (string, error) { return "", nil })
	ask := func() error {
		_, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "qwen",
			Messages: []inference.Message{{Role: inference.RoleUser, Text: "hi"}}})
		return err
	}
	if err := ask(); err == nil || err.Error() != `local: HTTP 404: model "qwen" not found` {
		t.Errorf("err = %v", err)
	}
	answer, status = `{}`, http.StatusOK
	if err := ask(); err == nil || err.Error() != "local: unreadable response" {
		t.Errorf("err = %v", err)
	}
}
