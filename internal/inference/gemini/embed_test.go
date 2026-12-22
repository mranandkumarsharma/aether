package gemini

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aether/internal/inference/inferencetest"
)

func TestEmbedAsksForQueryOrDocumentVectors(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models/gemini-embedding-001:batchEmbedContents" || r.Header.Get("X-Goog-Api-Key") != inferencetest.Key {
			t.Errorf("request = %s", r.URL.Path)
		}
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		io.WriteString(w, `{"embeddings":[{"values":[0.1,0.2]},{"values":[0.3,0.4]}]}`)
	}))
	defer server.Close()
	p := New(func(context.Context) (string, error) { return inferencetest.Key, nil })
	p.API.BaseURL = server.URL
	got, err := p.Embed(context.Background(), "gemini-embedding-001", []string{"a", "b"}, true)
	if err != nil || len(got) != 2 || got[1][1] != 0.4 {
		t.Fatalf("vectors = %v, %v", got, err)
	}
	for _, want := range []string{`"taskType":"RETRIEVAL_QUERY"`, `"model":"models/gemini-embedding-001"`, `"outputDimensionality":768`, `"text":"b"`} {
		if !strings.Contains(body, want) {
			t.Errorf("request lacks %s: %s", want, body)
		}
	}
	if strings.Contains(server.URL+body, inferencetest.Key) {
		t.Error("the key was sent in the body")
	}
}
