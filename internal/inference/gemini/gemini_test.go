package gemini

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aether/internal/inference"
	"aether/internal/inference/httpapi"
	"aether/internal/inference/inferencetest"
)

const (
	thought  = `{"type":"thought","signature":"sig-123","summary":[]}`
	toolCall = `{"type":"function_call","id":"call_1","name":"read_file","arguments":{"path":"a"}}`
)

func TestContract(t *testing.T) {
	inferencetest.Run(t, inferencetest.Adapter{
		New: func(key func(context.Context) (string, error)) (inference.ModelProvider, *httpapi.Client) {
			p := New(key)
			return p, p.API
		},
		ToolCall: `{"status":"requires_action","steps":[` + thought + `,` + toolCall + `]}`,
		Answer: `{"status":"completed","steps":[` + thought + `,{"type":"model_output","content":[{"type":"text","text":"hi"}]}],
			"usage":{"total_input_tokens":5,"total_output_tokens":1,"total_thought_tokens":1}}`,
		Truncated: `{"status":"incomplete","steps":[` + toolCall + `]}`,
		StreamToolCall: inferencetest.Events(
			`{"event_type":"interaction.created","interaction":{"status":"in_progress"}}`,
			`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"sig-123"}}`,
			`{"event_type":"step.stop","index":0}`,
			`{"event_type":"step.start","index":1,"step":{"type":"function_call","id":"call_1","name":"read_file","arguments":{}}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"arguments_delta","arguments":"{\"path\":"}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"arguments_delta","arguments":"\"a\"}"}}`,
			`{"event_type":"step.stop","index":1}`,
			`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`, `[DONE]`),
		StreamAnswer: inferencetest.Events(
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"h"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"text","text":"i"}}`,
			`{"event_type":"step.stop","index":0}`,
			`{"event_type":"interaction.completed","interaction":{"status":"completed","usage":{"total_input_tokens":5,"total_output_tokens":1,"total_thought_tokens":1}}}`,
			`[DONE]`),
		StreamTruncated: inferencetest.Events(
			`{"event_type":"step.start","index":0,"step":{"type":"function_call","id":"call_1","name":"read_file","arguments":{}}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"arguments_delta","arguments":"{\"pa"}}`,
			`{"event_type":"interaction.completed","interaction":{"status":"incomplete"}}`, `[DONE]`),
		StreamError: inferencetest.Events(
			`{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`,
			`{"event_type":"error","error":{"message":"went wrong `+inferencetest.Key+`","code":"internal"}}`),
	})
}

// Gemini refuses a follow-up unless its steps return as it sent them.
func TestStreamedStepsMatchAReply(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, inferencetest.Events(
			`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
			`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"sig-123"}}`,
			`{"event_type":"step.start","index":1,"step":{"type":"model_output"}}`,
			`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Reading."}}`,
			`{"event_type":"step.start","index":2,"step":{"type":"function_call","id":"call_1","name":"read_file","arguments":{},"signature":"kept"}}`,
			`{"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"{\"path\":\"a\"}"}}`,
			`{"event_type":"interaction.completed","interaction":{"status":"requires_action"}}`))
	}))
	defer server.Close()
	p := New(func(context.Context) (string, error) { return inferencetest.Key, nil })
	p.API.BaseURL = server.URL
	got, err := p.Generate(context.Background(), inference.GenerateRequest{Model: "m", OnText: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"signature":"sig-123","type":"thought"},` +
		`{"content":[{"type":"text","text":"Reading."}],"type":"model_output"},` +
		`{"arguments":{"path":"a"},"id":"call_1","name":"read_file","signature":"kept","type":"function_call"}]`
	if string(got.ProviderData) != want || got.Text != "Reading." {
		t.Fatalf("text %q, steps %s", got.Text, got.ProviderData)
	}
}

// The API rejects a follow-up unless the model's steps come back unchanged,
// and Aether must keep the history itself.
func TestStatelessRequestReplaysSteps(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/interactions" || r.Header.Get("X-Goog-Api-Key") != inferencetest.Key {
			t.Errorf("request = %s", r.URL.Path)
		}
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		io.WriteString(w, `{"status":"completed","steps":[]}`)
	}))
	defer server.Close()
	p := New(func(context.Context) (string, error) { return inferencetest.Key, nil })
	p.API.BaseURL = server.URL

	_, err := p.Generate(context.Background(), inference.GenerateRequest{
		Model: "m",
		Messages: []inference.Message{
			{Role: inference.RoleUser, Text: "q"},
			{Role: inference.RoleAssistant, ProviderData: []byte(`[` + thought + `,` + toolCall + `]`),
				ToolCalls: []inference.ToolCall{{ID: "call_1", Name: "read_file", Arguments: `{"path":"a"}`}}},
			{Role: inference.RoleTool, ToolCallID: "call_1", Text: "r"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `"input":[{"type":"user_input","content":[{"type":"text","text":"q"}]},` + thought + `,` + toolCall +
		`,{"type":"function_result","name":"read_file","call_id":"call_1","result":[{"type":"text","text":"r"}]}]`
	if !strings.Contains(body, `"store":false`) || !strings.Contains(body, want) {
		t.Fatalf("body = %s", body)
	}
}

func TestFailedInteraction(t *testing.T) {
	if _, err := decode([]byte(`{"status":"failed"}`)); err == nil {
		t.Fatal("accepted a failed interaction")
	}
}
