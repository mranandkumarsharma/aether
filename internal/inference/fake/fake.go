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
//	recall       replies "heard: " and every user message, in order, joined
//	             by " | ", to show what a conversation carried
//	instructions replies with the instructions it was given
//	fenced       replies with the text between <<<TEXT and TEXT>>> in the
//	             last message, as a workflow's classify and extract steps
//	             fence it, so that a test's input decides the answer
package fake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"aether/internal/inference"
)

type Provider struct{}

func (Provider) Generate(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	var none inference.GenerateResponse

	if name, ok := strings.CutPrefix(req.Model, "call-"); ok {
		return callTool(name, req), nil
	}
	switch req.Model {
	case "recall":
		var heard []string
		for _, m := range req.Messages {
			if m.Role == inference.RoleUser {
				heard = append(heard, m.Text)
			}
		}
		return inference.GenerateResponse{Text: "heard: " + strings.Join(heard, " | "), FinishReason: inference.FinishStop,
			Usage: inference.Usage{InputTokens: 100, OutputTokens: 50}}, nil
	case "instructions":
		return inference.GenerateResponse{Text: req.Instructions, FinishReason: inference.FinishStop,
			Usage: inference.Usage{InputTokens: 100, OutputTokens: 50}}, nil
	case "fenced":
		text := req.Messages[len(req.Messages)-1].Text
		if _, rest, ok := strings.Cut(text, "<<<TEXT\n"); ok {
			text, _, _ = strings.Cut(rest, "\nTEXT>>>")
		}
		return inference.GenerateResponse{Text: text, FinishReason: inference.FinishStop,
			Usage: inference.Usage{InputTokens: 100, OutputTokens: 50}}, nil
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

// fakeDims is the size of fake:embed's vectors.
const fakeDims = 256

// Embed is fake:embed: each word, and each pair of words, adds to one of 256
// dimensions chosen by its hash, so texts that share words point the same
// way. It lets tests search "by meaning" with no model.
func (Provider) Embed(_ context.Context, model string, texts []string, _ bool) ([][]float32, error) {
	if model != "embed" {
		return nil, fmt.Errorf("fake provider: %q makes no vectors; use fake:embed", model)
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		v := make([]float32, fakeDims)
		words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for j, w := range words {
			w = strings.TrimSuffix(w, "s")
			v[fnv32(w)%fakeDims]++
			if j > 0 {
				v[fnv32(words[j-1]+" "+w)%fakeDims] += 0.5
			}
		}
		v[fakeDims-1] += 0.01 // never all zero
		out[i] = v
	}
	return out, nil
}

func fnv32(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}
