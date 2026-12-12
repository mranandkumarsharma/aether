// Package fake is a deterministic model provider for tests and local
// development. It makes no network calls.
//
// Models:
//
//	echo         replies "echo: <last message>"
//	sleep-<dur>  waits for a Go duration (for example sleep-10s), then echoes
//	stream-<dur> echoes a word at a time over a Go duration
//	fail         returns an error
//	call-<tool>  calls the tool with the input as its arguments, then replies
//	             with the result
package fake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"aether/internal/inference"
)

type Provider struct{}

func (Provider) Generate(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	var none inference.GenerateResponse

	if name, ok := strings.CutPrefix(req.Model, "call-"); ok {
		return callTool(name, req), nil
	}
	switch {
	case req.Model == "echo":
	case strings.HasPrefix(req.Model, "stream-"):
		d, err := time.ParseDuration(strings.TrimPrefix(req.Model, "stream-"))
		if err != nil {
			return none, fmt.Errorf("fake provider: bad model %q: %w", req.Model, err)
		}
		words := strings.SplitAfter("echo: "+req.Messages[len(req.Messages)-1].Text, " ")
		for i := range words {
			select {
			case <-time.After(d / time.Duration(len(words))):
			case <-ctx.Done():
				return none, ctx.Err()
			}
			if req.OnText != nil {
				req.OnText(strings.Join(words[:i+1], ""))
			}
		}
	case req.Model == "fail":
		return none, errors.New("fake provider: requested failure")
	case strings.HasPrefix(req.Model, "sleep-"):
		d, err := time.ParseDuration(strings.TrimPrefix(req.Model, "sleep-"))
		if err != nil {
			return none, fmt.Errorf("fake provider: bad model %q: %w", req.Model, err)
		}
		select {
		case <-time.After(d):
		case <-ctx.Done():
			return none, ctx.Err()
		}
	default:
		return none, fmt.Errorf("fake provider: unknown model %q", req.Model)
	}

	var last string
	if n := len(req.Messages); n > 0 {
		last = req.Messages[n-1].Text
	}
	// A fixed usage, so that tests of token limits have something to count.
	return inference.GenerateResponse{
		Text:         "echo: " + last,
		FinishReason: inference.FinishStop,
		Usage:        inference.Usage{InputTokens: 100, OutputTokens: 50},
	}, nil
}

func callTool(name string, req inference.GenerateRequest) inference.GenerateResponse {
	last := req.Messages[len(req.Messages)-1]
	if last.Role == inference.RoleTool {
		return inference.GenerateResponse{Text: last.Text, FinishReason: inference.FinishStop}
	}
	return inference.GenerateResponse{
		FinishReason: inference.FinishToolCalls,
		ToolCalls:    []inference.ToolCall{{ID: "call_1", Name: name, Arguments: last.Text}},
	}
}
