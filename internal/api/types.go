package api

import (
	"encoding/json"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
)

// These types are the public v1 contract. See contracts/api.md.

type CreateAgentRequest struct {
	Name         string   `json:"name"`
	Instructions string   `json:"instructions"`
	Model        string   `json:"model"`
	Tools        []string `json:"tools,omitempty"`
	AllowedPaths []string `json:"allowed_paths,omitempty"`
}

type Agent struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Version      int       `json:"version"`
	Instructions string    `json:"instructions"`
	Model        string    `json:"model"`
	Tools        []string  `json:"tools"`
	AllowedPaths []string  `json:"allowed_paths"`
	CreatedAt    time.Time `json:"created_at"`
}

type AgentList struct {
	Agents []Agent `json:"agents"`
}

type CreateExecutionRequest struct {
	Input string `json:"input"`
}

type Execution struct {
	ID           string     `json:"id"`
	AgentID      string     `json:"agent_id"`
	AgentVersion int        `json:"agent_version"`
	SessionID    string     `json:"session_id"`
	State        string     `json:"state"`
	Input        string     `json:"input"`
	Output       string     `json:"output,omitempty"`
	Error        string     `json:"error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
}

type ToolInvocation struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Arguments string    `json:"arguments"`
	State     string    `json:"state"`
	Output    string    `json:"output,omitempty"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ToolInvocationList struct {
	ToolInvocations []ToolInvocation `json:"tool_invocations"`
}

type Event struct {
	Sequence      int64           `json:"sequence"`
	Type          string          `json:"type"`
	SchemaVersion int             `json:"schema_version"`
	Payload       json.RawMessage `json:"payload"`
	CreatedAt     time.Time       `json:"created_at"`
}

type EventList struct {
	Events []Event `json:"events"`
}

type Error struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func toAgent(a agent.Agent) Agent {
	return Agent{
		ID: a.ID, Name: a.Name, Version: a.Version,
		Instructions: a.Instructions, Model: a.Model, Tools: a.Tools,
		AllowedPaths: a.AllowedPaths, CreatedAt: a.CreatedAt,
	}
}

func toEvent(e execution.Event) Event {
	return Event{
		Sequence: e.Sequence, Type: string(e.Type), SchemaVersion: e.SchemaVersion,
		Payload: publicPayload(e), CreatedAt: e.CreatedAt,
	}
}

// publicPayload removes provider state, which clients have no use for.
func publicPayload(e execution.Event) json.RawMessage {
	if e.Type != execution.EventModelResponded {
		return e.Payload
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &fields) != nil {
		return e.Payload
	}
	if _, ok := fields["provider_data"]; !ok {
		return e.Payload
	}
	delete(fields, "provider_data")
	data, err := json.Marshal(fields)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return data
}

func toExecution(x execution.Execution) Execution {
	out := Execution{
		ID: x.ID, AgentID: x.AgentID, AgentVersion: x.AgentVersion, SessionID: x.SessionID,
		State: string(x.State), Input: x.Input, Output: x.Output, Error: x.Error,
		CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt,
	}
	if !x.StartedAt.IsZero() {
		out.StartedAt = &x.StartedAt
	}
	return out
}
