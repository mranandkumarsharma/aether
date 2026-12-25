package groq

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"aether/internal/inference"
)

func TestEmbedUsesTheOpenAIShape(t *testing.T) {
	var body string
	p := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			t.Errorf("path = %s", r.URL.Path)
		}
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		// Out of order on purpose: the index says which text each is for.
		io.WriteString(w, `{"data":[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}]}`)
	})
	got, err := p.Embed(context.Background(), "nomic-embed-text", []string{"a", "b"}, false)
	if err != nil || got[0][0] != 1 || got[1][0] != 3 {
		t.Fatalf("vectors = %v, %v", got, err)
	}
	if !strings.Contains(body, `"input":["a","b"]`) || !strings.Contains(body, `"model":"nomic-embed-text"`) {
		t.Errorf("body = %s", body)
	}
}

func TestReasoningEffortIsSentOnlyWhenSet(t *testing.T) {
	var body string
	p := serve(t, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
	})
	req := inference.GenerateRequest{Model: "m", Messages: []inference.Message{{Role: inference.RoleUser, Text: "x"}}}
	if _, err := p.Generate(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "reasoning_effort") {
		t.Errorf("sent unasked: %s", body)
	}
	p.ReasoningEffort = "none"
	if _, err := p.Generate(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, `"reasoning_effort":"none"`) {
		t.Errorf("not sent: %s", body)
	}
}

func TestAnEmbeddingAnswerThatLeavesATextOutIsRefused(t *testing.T) {
	p := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"data":[{"index":0,"embedding":[1,2]},{"index":0,"embedding":[3,4]}]}`)
	})
	if got, err := p.Embed(context.Background(), "m", []string{"a", "b"}, false); err == nil {
		t.Errorf("vectors = %v", got)
	}
}
