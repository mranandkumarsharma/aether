// Package gemini adapts Google's Gemini Interactions API to the Model Gateway
// contract. It never executes tools.
//
// Requests are stateless (store=false): Aether holds the conversation. The
// model's steps, including its reasoning signatures, are kept as ProviderData
// and sent back unchanged, which the API requires during tool use.
package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"aether/internal/inference"
	"aether/internal/inference/httpapi"
)

const (
	defaultBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	// maxOutputTokens includes the model's reasoning.
	maxOutputTokens = 4096
)

type Provider struct {
	API *httpapi.Client
	key func(context.Context) (string, error)
}

// New returns a provider. key is called for every request.
func New(key func(context.Context) (string, error)) *Provider {
	return &Provider{API: httpapi.New("gemini", defaultBaseURL), key: key}
}

type content struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type step struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Content   []content       `json:"content,omitempty"`
	Result    []content       `json:"result,omitempty"`
}

type tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type request struct {
	Model             string            `json:"model"`
	Store             bool              `json:"store"`
	SystemInstruction string            `json:"system_instruction,omitempty"`
	Input             []json.RawMessage `json:"input"`
	Tools             []tool            `json:"tools,omitempty"`
	Stream            bool              `json:"stream,omitempty"`
	GenerationConfig  struct {
		MaxOutputTokens int `json:"max_output_tokens"`
	} `json:"generation_config"`
}

type response struct {
	Status string            `json:"status"`
	Steps  []json.RawMessage `json:"steps"`
	Usage  struct {
		Input   int `json:"total_input_tokens"`
		Output  int `json:"total_output_tokens"`
		Thought int `json:"total_thought_tokens"`
	} `json:"usage"`
}

func toRequest(req inference.GenerateRequest) (request, error) {
	out := request{Model: req.Model, SystemInstruction: req.Instructions}
	out.GenerationConfig.MaxOutputTokens = maxOutputTokens
	for _, t := range req.Tools {
		out.Tools = append(out.Tools, tool{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}

	add := func(s step) error {
		data, err := json.Marshal(s)
		out.Input = append(out.Input, data)
		return err
	}
	// A function result must name the function that was called.
	names := make(map[string]string)
	for _, m := range req.Messages {
		var err error
		switch m.Role {
		case inference.RoleUser:
			err = add(step{Type: "user_input", Content: []content{{Type: "text", Text: m.Text}}})
		case inference.RoleTool:
			err = add(step{Type: "function_result", CallID: m.ToolCallID, Name: names[m.ToolCallID],
				Result: []content{{Type: "text", Text: m.Text}}})
		case inference.RoleAssistant:
			for _, c := range m.ToolCalls {
				names[c.ID] = c.Name
			}
			if len(m.ProviderData) > 0 {
				var steps []json.RawMessage
				if err = json.Unmarshal(m.ProviderData, &steps); err == nil {
					out.Input = append(out.Input, steps...)
				}
				break
			}
			if m.Text != "" {
				err = add(step{Type: "model_output", Content: []content{{Type: "text", Text: m.Text}}})
			}
			for _, c := range m.ToolCalls {
				if err == nil {
					args := json.RawMessage(c.Arguments)
					if !json.Valid(args) {
						args = json.RawMessage(`{}`)
					}
					err = add(step{Type: "function_call", ID: c.ID, Name: c.Name, Arguments: args})
				}
			}
		default:
			err = fmt.Errorf("unknown message role %q", m.Role)
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (p *Provider) Generate(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	var none inference.GenerateResponse
	key, err := p.key(ctx)
	if err != nil {
		return none, fmt.Errorf("gemini: %w", err)
	}
	wire, err := toRequest(req)
	if err != nil {
		return none, fmt.Errorf("gemini: build request: %w", err)
	}
	wire.Stream = req.OnText != nil
	body, err := json.Marshal(wire)
	if err != nil {
		return none, fmt.Errorf("gemini: encode request: %w", err)
	}
	// The key goes in a header, never the URL, which could be logged.
	header := http.Header{"X-Goog-Api-Key": {key}}
	if wire.Stream {
		return p.stream(ctx, header, key, body, req.OnText)
	}
	data, err := p.API.Post(ctx, "/interactions", header, key, body)
	if err != nil {
		return none, err
	}
	return decode(data)
}

func decode(data []byte) (inference.GenerateResponse, error) {
	var res response
	if err := json.Unmarshal(data, &res); err != nil {
		return inference.GenerateResponse{}, errors.New("gemini: unreadable response")
	}
	return convert(res)
}

// convert turns a complete interaction, however it arrived, into Aether's form.
func convert(res response) (inference.GenerateResponse, error) {
	var none inference.GenerateResponse
	unreadable := errors.New("gemini: unreadable response")
	switch res.Status {
	case "completed", "requires_action", "incomplete":
	default:
		return none, fmt.Errorf("gemini: interaction ended with status %q", res.Status)
	}

	out := inference.GenerateResponse{
		FinishReason: inference.FinishStop,
		Usage:        inference.Usage{InputTokens: res.Usage.Input, OutputTokens: res.Usage.Output + res.Usage.Thought},
	}
	var text strings.Builder
	for _, raw := range res.Steps {
		var s step
		if err := json.Unmarshal(raw, &s); err != nil {
			return none, unreadable
		}
		switch s.Type {
		case "model_output":
			for _, c := range s.Content {
				if c.Type == "text" {
					text.WriteString(c.Text)
				}
			}
		case "function_call":
			args := string(s.Arguments)
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, inference.ToolCall{ID: s.ID, Name: s.Name, Arguments: args})
		}
	}
	out.Text = text.String()
	switch {
	case res.Status == "incomplete":
		out.FinishReason = inference.FinishLength
		// A truncated tool call must not be run.
		out.ToolCalls = nil
	case len(out.ToolCalls) > 0:
		out.FinishReason = inference.FinishToolCalls
		// Only tool turns are replayed.
		replay, err := json.Marshal(res.Steps)
		if err != nil {
			return none, unreadable
		}
		out.ProviderData = replay
	}
	return out, nil
}

// Embed asks Gemini for vectors (batchEmbedContents), telling it whether the
// texts are queries or documents, and asking for at most 768 dimensions.
func (p *Provider) Embed(ctx context.Context, model string, texts []string, query bool) ([][]float32, error) {
	key, err := p.key(ctx)
	if err != nil {
		return nil, err
	}
	task := "RETRIEVAL_DOCUMENT"
	if query {
		task = "RETRIEVAL_QUERY"
	}
	type part struct {
		Text string `json:"text"`
	}
	type item struct {
		Model   string `json:"model"`
		Content struct {
			Parts []part `json:"parts"`
		} `json:"content"`
		TaskType   string `json:"taskType"`
		Dimensions int    `json:"outputDimensionality"`
	}
	var req struct {
		Requests []item `json:"requests"`
	}
	for _, t := range texts {
		it := item{Model: "models/" + model, TaskType: task, Dimensions: 768}
		it.Content.Parts = []part{{Text: t}}
		req.Requests = append(req.Requests, it)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	data, err := p.API.Post(ctx, "/models/"+url.PathEscape(model)+":batchEmbedContents", http.Header{"X-Goog-Api-Key": {key}}, key, body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Embeddings []struct {
			Values []float32 `json:"values"`
		} `json:"embeddings"`
	}
	if err := json.Unmarshal(data, &out); err != nil || len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("gemini: the embedding answer could not be read")
	}
	vectors := make([][]float32, len(texts))
	for i, e := range out.Embeddings {
		vectors[i] = e.Values
	}
	return vectors, nil
}
