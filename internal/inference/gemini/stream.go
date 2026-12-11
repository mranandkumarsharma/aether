package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"aether/internal/inference"
	"aether/internal/inference/httpapi"
)

// maxSteps bounds the steps assembled from one stream.
const maxSteps = 128

// event is one server-sent event of a streamed interaction.
type event struct {
	Type  string `json:"event_type"`
	Index int    `json:"index"`
	// Step is how a step begins; every field of it is kept.
	Step  map[string]json.RawMessage `json:"step"`
	Delta struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		Signature string          `json:"signature"`
		Arguments string          `json:"arguments"`
		Content   json.RawMessage `json:"content"`
	} `json:"delta"`
	Interaction *response `json:"interaction"`
	Error       *struct {
		Message string `json:"message"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// partial is a step being assembled.
type partial struct {
	fields          map[string]json.RawMessage
	text, arguments strings.Builder
	summary         []json.RawMessage
}

// finished returns the step as a single reply would have held it. Gemini needs
// its steps back unchanged during tool use.
func (p *partial) finished() (json.RawMessage, error) {
	set := func(name string, value any) error {
		data, err := json.Marshal(value)
		p.fields[name] = data
		return err
	}
	var err error
	if p.text.Len() > 0 {
		err = set("content", []content{{Type: "text", Text: p.text.String()}})
	}
	if err == nil && p.arguments.Len() > 0 {
		if !json.Valid([]byte(p.arguments.String())) {
			return nil, errors.New("gemini: unreadable tool arguments")
		}
		err = set("arguments", json.RawMessage(p.arguments.String()))
	}
	if err == nil && p.summary != nil {
		err = set("summary", p.summary)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(p.fields)
}

// stream assembles the events into the same response a single reply would be.
// The final event reports status and usage but not the steps.
func (p *Provider) stream(ctx context.Context, header http.Header, key string, body []byte,
	onText func(string)) (inference.GenerateResponse, error) {
	var (
		none  inference.GenerateResponse
		steps []*partial
		final *response
		text  strings.Builder
	)
	unreadable := errors.New("unreadable response")
	start := func() {
		steps, final = nil, nil
		text.Reset()
	}
	read := func(data []byte) error {
		var e event
		if json.Unmarshal(data, &e) != nil {
			return unreadable
		}
		switch e.Type {
		case "error":
			if e.Error == nil {
				return unreadable
			}
			code, _ := e.Error.Code.(string)
			return &httpapi.StreamError{Code: code, Message: e.Error.Message}
		case "step.start":
			if e.Index != len(steps) || e.Index >= maxSteps || e.Step == nil {
				return unreadable
			}
			steps = append(steps, &partial{fields: e.Step})
		case "step.delta":
			if e.Index < 0 || e.Index >= len(steps) {
				return unreadable
			}
			s := steps[e.Index]
			switch e.Delta.Type {
			case "text":
				s.text.WriteString(e.Delta.Text)
				text.WriteString(e.Delta.Text)
				onText(text.String())
			case "arguments_delta":
				s.arguments.WriteString(e.Delta.Arguments)
			case "thought_signature":
				signature, err := json.Marshal(e.Delta.Signature)
				if err != nil {
					return err
				}
				s.fields["signature"] = signature
			case "thought_summary":
				s.summary = append(s.summary, e.Delta.Content)
			}
		case "interaction.completed":
			final = e.Interaction
		}
		return nil
	}
	finish := func() error {
		if final == nil {
			return httpapi.ErrCutOff
		}
		return nil
	}
	if err := p.API.Stream(ctx, "/interactions", header, key, body, start, read, finish); err != nil {
		return none, err
	}
	for _, s := range steps {
		raw, err := s.finished()
		if err != nil {
			// A truncated call may hold half its arguments; none is run.
			if final.Status == "incomplete" {
				continue
			}
			return none, err
		}
		final.Steps = append(final.Steps, raw)
	}
	return convert(*final)
}
