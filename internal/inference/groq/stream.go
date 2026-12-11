package groq

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"aether/internal/inference"
	"aether/internal/inference/httpapi"
)

// maxToolCalls bounds the calls assembled from one stream.
const maxToolCalls = 128

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// chunk is one piece of a streamed completion.
type chunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int      `json:"index"`
				ID       string   `json:"id"`
				Function function `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *usage `json:"usage"`
	Groq  *struct {
		Usage *usage `json:"usage"`
	} `json:"x_groq"`
	Error *struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// stream assembles the pieces into the same response a single reply would be.
func (p *Provider) stream(ctx context.Context, header http.Header, key string, body []byte,
	onText func(string)) (inference.GenerateResponse, error) {
	var (
		text      strings.Builder
		calls     []toolCall
		arguments []*strings.Builder
		reason    string
		used      usage
	)
	unreadable := errors.New("unreadable response")
	start := func() {
		text.Reset()
		calls, arguments, reason, used = nil, nil, "", usage{}
	}
	read := func(data []byte) error {
		var c chunk
		if json.Unmarshal(data, &c) != nil {
			return unreadable
		}
		if c.Error != nil {
			code, _ := c.Error.Code.(string)
			return &httpapi.StreamError{Code: code, Message: c.Error.Message}
		}
		if c.Usage != nil {
			used = *c.Usage
		}
		if c.Groq != nil && c.Groq.Usage != nil {
			used = *c.Groq.Usage
		}
		if len(c.Choices) == 0 {
			return nil
		}
		choice := c.Choices[0]
		if choice.FinishReason != "" {
			reason = choice.FinishReason
		}
		for _, d := range choice.Delta.ToolCalls {
			if d.Index < 0 || d.Index >= maxToolCalls || d.Index > len(calls) {
				return unreadable
			}
			if d.Index == len(calls) {
				calls = append(calls, toolCall{Type: "function"})
				arguments = append(arguments, &strings.Builder{})
			}
			if d.ID != "" {
				calls[d.Index].ID = d.ID
			}
			if d.Function.Name != "" {
				calls[d.Index].Function.Name = d.Function.Name
			}
			arguments[d.Index].WriteString(d.Function.Arguments)
		}
		if choice.Delta.Content != "" {
			text.WriteString(choice.Delta.Content)
			onText(text.String())
		}
		return nil
	}
	finish := func() error {
		if reason == "" {
			return httpapi.ErrCutOff
		}
		return nil
	}
	if err := p.API.Stream(ctx, "/chat/completions", header, key, body, start, read, finish); err != nil {
		return inference.GenerateResponse{}, err
	}

	var res response
	res.Choices = make([]struct {
		Message      message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	}, 1)
	for i := range calls {
		calls[i].Function.Arguments = arguments[i].String()
	}
	res.Choices[0].Message = message{Content: text.String(), ToolCalls: calls}
	res.Choices[0].FinishReason = reason
	res.Usage.PromptTokens, res.Usage.CompletionTokens = used.PromptTokens, used.CompletionTokens
	return convert(res), nil
}
