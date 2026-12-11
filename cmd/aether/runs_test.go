package main

import (
	"encoding/json"
	"testing"

	"aether/internal/api"
)

func TestTokensUsed(t *testing.T) {
	event := func(kind, payload string) api.Event { return api.Event{Type: kind, Payload: json.RawMessage(payload)} }
	in, out := tokensUsed([]api.Event{
		event("model.requested", `{}`),
		event("model.responded", `{"usage":{"input_tokens":100,"output_tokens":7}}`),
		event("model.responded", `{"usage":{"input_tokens":150,"output_tokens":3}}`),
		event("tool.succeeded", `{"usage":{"input_tokens":999}}`),
		event("model.responded", `not json`),
	})
	if in != 250 || out != 10 {
		t.Fatalf("tokens = %d in, %d out", in, out)
	}
}
