// Package fake is a deterministic model provider for tests and local
// development. It makes no network calls.
//
// Models:
//
//	echo         replies "echo: <last message>"
//	sleep-<dur>  waits for a Go duration (for example sleep-10s), then echoes
//	fail         returns an error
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

	switch {
	case req.Model == "echo":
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
	return inference.GenerateResponse{
		Text:         "echo: " + last,
		FinishReason: inference.FinishStop,
	}, nil
}
