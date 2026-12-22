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
	WritePaths   []string `json:"write_paths,omitempty"`
	// PythonTools are functions the daemon runs in worker processes. Their
	// module_hash is ignored and computed by the daemon.
	PythonTools []agent.CustomTool `json:"python_tools,omitempty"`
	// MCPTools are "server/tool" references to servers already added.
	MCPTools []string `json:"mcp_tools,omitempty"`
	agent.Options
}

type Agent struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Version      int                `json:"version"`
	Instructions string             `json:"instructions"`
	Model        string             `json:"model"`
	Tools        []string           `json:"tools"`
	AllowedPaths []string           `json:"allowed_paths"`
	WritePaths   []string           `json:"write_paths"`
	PythonTools  []agent.CustomTool `json:"python_tools"`
	agent.Options
	CreatedAt time.Time `json:"created_at"`
}

type AgentList struct {
	Agents []Agent `json:"agents"`
}

// UICode is a single-use code that signs a browser in.
type UICode struct {
	Code string `json:"code"`
	URL  string `json:"url,omitempty"`
}

type UISession struct {
	Session string `json:"session"`
	Admin   bool   `json:"admin"`
	// User is whose the session is.
	User string `json:"user"`
}

// UICodeRequest asks for a sign-in code. Admin lets the session grant access.
type UICodeRequest struct {
	Admin bool `json:"admin,omitempty"`
}

type Memory struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type MemoryList struct {
	Memories []Memory `json:"memories"`
}

type ExecutionList struct {
	Executions []Execution `json:"executions"`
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
	// Source is what the run was part of: a chat or a workflow run. It is
	// absent for a run started on its own.
	Source *RunSource `json:"source,omitempty"`
}

// RunSource names the chat or workflow run that a run was part of.
type RunSource struct {
	Kind string `json:"kind"` // chat or workflow
	ID   string `json:"id"`   // the chat's ID, or the workflow run's
	Name string `json:"name"` // the chat's title, or the workflow's name
}

type Approval struct {
	ID           string     `json:"id"`
	ExecutionID  string     `json:"execution_id"`
	InvocationID string     `json:"invocation_id"`
	ToolName     string     `json:"tool_name"`
	Arguments    string     `json:"arguments"`
	Summary      string     `json:"summary"`
	State        string     `json:"state"`
	CreatedAt    time.Time  `json:"created_at"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
	// Rule, on one still pending, is the rule that would let such calls run
	// without asking, when one may be made.
	Rule *RuleRequest `json:"rule,omitempty"`
}

type ApprovalList struct {
	Approvals []Approval `json:"approvals"`
}

// DecisionRequest settles an approval. Decision is "approve" or "deny".
type DecisionRequest struct {
	Decision string `json:"decision"`
}

// ReconcileRequest records what really happened to an UNKNOWN invocation.
// Outcome is "succeeded" or "failed".
type ReconcileRequest struct {
	Outcome string `json:"outcome"`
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
	// Observation helps a person reconcile an UNKNOWN invocation.
	Observation string `json:"observation,omitempty"`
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
		AllowedPaths: a.AllowedPaths, WritePaths: a.WritePaths, PythonTools: a.Custom, Options: a.Options,
		CreatedAt: a.CreatedAt,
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

func toApproval(a execution.Approval) Approval {
	out := Approval{
		ID: a.ID, ExecutionID: a.ExecutionID, InvocationID: a.InvocationID, ToolName: a.ToolName,
		Arguments: a.Arguments, Summary: a.Summary, State: string(a.State), CreatedAt: a.CreatedAt,
	}
	if !a.DecidedAt.IsZero() {
		out.DecidedAt = &a.DecidedAt
	}
	return out
}

func toInvocation(i execution.ToolInvocation) ToolInvocation {
	return ToolInvocation{
		ID: i.ID, Name: i.Name, Version: i.Version, Arguments: i.Arguments,
		State: string(i.State), Output: i.Output, Error: i.Error,
		CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt,
	}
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
