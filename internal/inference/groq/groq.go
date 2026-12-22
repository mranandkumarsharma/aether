// Package groq adapts Groq's OpenAI-compatible chat completions API to the
// Model Gateway contract. It never executes tools.
package groq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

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
	// askUsage asks a streamed reply to end with what it used, as standard
	// servers say only when asked; Groq says it in its own field.
	askUsage bool
	// ReasoningEffort, when set, is sent with every request: "none" stops a
	// model on this Mac from thinking at length before each answer, which
	// made a short reply take 14 s instead of 0.3 s (qwen3.5:9b on Ollama).
	// May be set only before use.
	ReasoningEffort string
}

// New returns a provider. key is called for every request, so that a key added
// or replaced after startup is picked up.
func New(key func(context.Context) (string, error)) *Provider {
	api := httpapi.New("groq", defaultBaseURL)
	// Sent when the model produces a malformed tool call.
	api.RetryOnce = []string{"tool_use_failed"}
	return &Provider{API: api, key: key}
}

// NewCompatible returns a provider for another server that speaks the same
// OpenAI-format API, such as Ollama, LM Studio, or llama.cpp's server running
// on this Mac. Such a server needs no key; key may return "". Requests may take
// up to 10 minutes, as a model on this Mac is slower than one in the cloud.
func NewCompatible(name, baseURL string, key func(context.Context) (string, error)) *Provider {
	api := httpapi.New(name, baseURL)
	api.SetTimeout(10 * time.Minute)
	return &Provider{API: api, key: key, askUsage: true}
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
	ReasoningEffort     string     `json:"reasoning_effort,omitempty"`
	Stream              bool       `json:"stream,omitempty"`
	StreamOptions       *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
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
	wire.ReasoningEffort = p.ReasoningEffort
	wire.Stream = req.OnText != nil
	if wire.Stream && p.askUsage {
		wire.StreamOptions = &struct {
			IncludeUsage bool `json:"include_usage"`
		}{true}
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return none, fmt.Errorf("groq: encode request: %w", err)
	}
	header := http.Header{}
	// A server on this Mac takes no key; none is sent then.
	if key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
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

// Embed asks an OpenAI-compatible server, such as Ollama on this Mac, for
// vectors (POST /embeddings).
func (p *Provider) Embed(ctx context.Context, model string, texts []string, _ bool) ([][]float32, error) {
	key, err := p.key(ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"model": model, "input": texts})
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	if key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
	data, err := p.API.Post(ctx, "/embeddings", header, key, body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &out); err != nil || len(out.Data) != len(texts) {
		return nil, fmt.Errorf("the embedding answer could not be read")
	}
	vectors := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(texts) || len(d.Embedding) == 0 {
			return nil, fmt.Errorf("the embedding answer could not be read")
		}
		vectors[d.Index] = d.Embedding
	}
	return vectors, nil
}
