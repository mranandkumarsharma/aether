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
	})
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
