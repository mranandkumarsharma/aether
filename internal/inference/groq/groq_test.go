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
