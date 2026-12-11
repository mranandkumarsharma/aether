// Package groq adapts Groq's OpenAI-compatible chat completions API to the
// Model Gateway contract. It never executes tools.
package groq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aether/internal/inference"
)

const (
	defaultBaseURL = "https://api.groq.com/openai/v1"
	// maxCompletionTokens counts against Groq's tokens-per-minute limit.
	maxCompletionTokens = 2048
	maxResponseBytes    = 4 << 20
	maxAttempts         = 6
	maxRetryWait        = time.Minute
)

type Provider struct {
	key     func(context.Context) (string, error)
	baseURL string
	client  *http.Client
	wait    func(context.Context, time.Duration) error
}

// New returns a provider. key is called for every request, so that a key added
// or replaced after startup is picked up.
func New(key func(context.Context) (string, error)) *Provider {
	return &Provider{
		key:     key,
		baseURL: defaultBaseURL,
		client: &http.Client{
			Timeout: 2 * time.Minute,
			// A redirect could carry the request elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		wait: sleep,
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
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

type apiError struct {
	Error struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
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

// Generate sends one request. Rate-limited requests are retried, which is safe
// because a request has no side effects.
func (p *Provider) Generate(ctx context.Context, req inference.GenerateRequest) (inference.GenerateResponse, error) {
	var none inference.GenerateResponse
	key, err := p.key(ctx)
	if err != nil {
		return none, fmt.Errorf("groq: %w", err)
	}
	body, err := json.Marshal(toRequest(req))
	if err != nil {
		return none, fmt.Errorf("groq: encode request: %w", err)
	}

	retriedToolUse := false
	for attempt := 1; ; attempt++ {
		status, header, data, err := p.post(ctx, key, body)
		if err != nil {
			return none, err
		}
		if status == http.StatusOK {
			return decode(data)
		}

		var apiErr apiError
		_ = json.Unmarshal(data, &apiErr) // A non-JSON body leaves it empty.
		failure := fmt.Errorf("groq: HTTP %d: %s", status,
			strings.ReplaceAll(apiErr.Error.Message, key, "[redacted]"))
		if status == http.StatusUnauthorized {
			return none, fmt.Errorf("%w (check the stored Groq API key)", failure)
		}
		if attempt >= maxAttempts {
			return none, failure
		}
		switch {
		case status == http.StatusTooManyRequests:
			delay := retryAfter(header)
			if delay > maxRetryWait {
				return none, fmt.Errorf("groq: rate limit reached; try again in %s", delay.Round(time.Second))
			}
			if err := p.wait(ctx, delay); err != nil {
				return none, fmt.Errorf("groq: waiting for rate limit: %w", err)
			}
		case apiErr.Error.Code == "tool_use_failed" && !retriedToolUse:
			// The model produced a malformed tool call. Try once more.
			retriedToolUse = true
		default:
			return none, failure
		}
	}
}

func retryAfter(h http.Header) time.Duration {
	seconds, err := strconv.ParseFloat(h.Get("Retry-After"), 64)
	if err != nil || seconds < 0 {
		return 10 * time.Second
	}
	return max(time.Duration(seconds*float64(time.Second)), time.Second)
}

func (p *Provider) post(ctx context.Context, key string, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("groq: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("groq: send request: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("groq: read response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return 0, nil, nil, errors.New("groq: response is too large")
	}
	return res.StatusCode, res.Header, data, nil
}

func decode(data []byte) (inference.GenerateResponse, error) {
	var res response
	if err := json.Unmarshal(data, &res); err != nil || len(res.Choices) == 0 {
		return inference.GenerateResponse{}, errors.New("groq: unreadable response")
	}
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
	return out, nil
}
