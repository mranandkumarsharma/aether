// Package groq adapts Groq's OpenAI-compatible chat completions API to the
// Model Gateway contract. It never executes tools.
package groq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"aether/internal/inference"
	"aether/internal/inference/httpapi"
)

const (
	defaultBaseURL = "https://api.groq.com/openai/v1"
	// maxCompletionTokens counts against Groq's tokens-per-minute limit.
	maxCompletionTokens = 2048
)

type Provider struct {
	API *httpapi.Client
	key func(context.Context) (string, error)
}

// New returns a provider. key is called for every request, so that a key added
// or replaced after startup is picked up.
func New(key func(context.Context) (string, error)) *Provider {
	api := httpapi.New("groq", defaultBaseURL)
	// Sent when the model produces a malformed tool call.
	api.RetryOnce = []string{"tool_use_failed"}
	return &Provider{API: api, key: key}
}

type function struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Arguments   string          `json:"arguments,omitempty"`
}

type toolCall struct {
	ID       string   `json:"id,omitempty"`
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type request struct {
	Model               string     `json:"model"`
	Messages            []message  `json:"messages"`
	Tools               []toolCall `json:"tools,omitempty"`
	MaxCompletionTokens int        `json:"max_completion_tokens"`
	Stream              bool       `json:"stream,omitempty"`
}

type response struct {
	Choices []struct {
		Message      message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func toRequest(req inference.GenerateRequest) request {
	out := request{Model: req.Model, MaxCompletionTokens: maxCompletionTokens}
	if req.Instructions != "" {
		out.Messages = append(out.Messages, message{Role: "system", Content: req.Instructions})
	}
	for _, m := range req.Messages {
		msg := message{Role: string(m.Role), Content: m.Text, ToolCallID: m.ToolCallID}
		for _, c := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, toolCall{
				ID: c.ID, Type: "function", Function: function{Name: c.Name, Arguments: c.Arguments},
			})
		}
		out.Messages = append(out.Messages, msg)
	}
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, toolCall{Type: "function", Function: function{
			Name: t.Name, Description: t.Description, Parameters: t.Parameters,
		}})
	}
	return out
}

func (p *Provider) Generate(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	var none inference.GenerateResponse
	key, err := p.key(ctx)
	if err != nil {
		return none, fmt.Errorf("groq: %w", err)
	}
	wire := toRequest(req)
	wire.Stream = req.OnText != nil
	body, err := json.Marshal(wire)
	if err != nil {
		return none, fmt.Errorf("groq: encode request: %w", err)
	}
	header := http.Header{"Authorization": {"Bearer " + key}}
	if wire.Stream {
		return p.stream(ctx, header, key, body, req.OnText)
	}
	data, err := p.API.Post(ctx, "/chat/completions", header, key, body)
	if err != nil {
		return none, err
	}
	return decode(data)
}

func decode(data []byte) (inference.GenerateResponse, error) {
	var res response
	if err := json.Unmarshal(data, &res); err != nil || len(res.Choices) == 0 {
		return inference.GenerateResponse{}, errors.New("groq: unreadable response")
	}
	return convert(res), nil
}

// convert turns a complete response, however it arrived, into Aether's form.
func convert(res response) inference.GenerateResponse {
	choice := res.Choices[0]
	out := inference.GenerateResponse{
		Text:         choice.Message.Content,
		FinishReason: inference.FinishStop,
		Usage: inference.Usage{
			InputTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens,
		},
	}
	for _, c := range choice.Message.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, inference.ToolCall{
			ID: c.ID, Name: c.Function.Name, Arguments: c.Function.Arguments,
		})
	}
	switch {
	case choice.FinishReason == "length":
		out.FinishReason = inference.FinishLength
		// A truncated tool call must not be run.
		out.ToolCalls = nil
	case len(out.ToolCalls) > 0:
		out.FinishReason = inference.FinishToolCalls
	}
	return out
}
