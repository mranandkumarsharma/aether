// Package inference is the provider-neutral Model Gateway contract. Provider
// adapters implement it and never execute tools.
package inference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	// RoleTool carries the result of one tool call back to the model.
	RoleTool Role = "tool"
)

type Message struct {
	Role Role   `json:"role"`
	Text string `json:"text"`
	// ToolCalls is set on assistant messages that requested tools.
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// ToolCallID is set on tool messages.
	ToolCallID string `json:"tool_call_id,omitempty"`
	// ProviderData is returned unchanged on assistant messages.
	ProviderData json.RawMessage `json:"provider_data,omitempty"`
}

// ToolDefinition describes a tool the model may propose calling.
type ToolDefinition struct {
	Name        string
	Description string
	// Parameters is a JSON Schema object.
	Parameters json.RawMessage
}

// ToolCall is a tool invocation proposed by a model. It is untrusted input.
type ToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Arguments is the model's raw text, which may not be valid JSON.
	Arguments string `json:"arguments"`
}

type FinishReason string

const (
	FinishStop      FinishReason = "stop"
	FinishToolCalls FinishReason = "tool_calls"
	FinishLength    FinishReason = "length"
)

type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type GenerateRequest struct {
	Model        string
	Instructions string
	Messages     []Message
	Tools        []ToolDefinition
	// OnText, if set, lets a provider stream its answer. It is called with all
	// the text received so far, which starts over if the request is retried.
	// What Generate returns is the answer; this is only for showing progress.
	OnText func(soFar string)
}

// GenerateResponse is persisted in the event journal, so changes to its JSON
// form must stay backward compatible.
type GenerateResponse struct {
	Text         string       `json:"text"`
	ToolCalls    []ToolCall   `json:"tool_calls,omitempty"`
	FinishReason FinishReason `json:"finish_reason"`
	Usage        Usage        `json:"usage"`
	// ProviderData is opaque state that the same provider needs to continue
	// the conversation, such as reasoning signatures.
	ProviderData json.RawMessage `json:"provider_data,omitempty"`
}

// ModelProvider generates one model response. Implementations must return
// promptly when ctx ends.
type ModelProvider interface {
	Generate(ctx context.Context, req GenerateRequest) (GenerateResponse, error)
}

var ErrUnknownProvider = errors.New("unknown model provider")

// Registry looks providers up by name. It is read-only after daemon startup.
type Registry map[string]ModelProvider

func (r Registry) Get(name string) (ModelProvider, error) {
	p, ok := r[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, name)
	}
	return p, nil
}

// Embedder turns texts into vectors, for searching by meaning. query says the
// texts are what someone is looking for rather than what is searched, which
// some models are told. A provider that has it may be asked; it returns one
// vector a text, in order.
type Embedder interface {
	Embed(ctx context.Context, model string, texts []string, query bool) ([][]float32, error)
}
