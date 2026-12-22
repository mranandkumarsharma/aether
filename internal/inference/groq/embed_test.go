package groq

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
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
