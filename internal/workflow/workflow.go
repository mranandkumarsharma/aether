// Package workflow runs fixed sequences of steps above executions. Each agent
// step is an ordinary execution. All progress is read from the store, so a
// restarted daemon carries on without repeating a step.
package workflow

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/id"
)

var (
	ErrInvalid  = errors.New("invalid workflow")
	ErrNotFound = errors.New("workflow not found")
	ErrConflict = errors.New("workflow state conflict")
)

type StepType string

const (
	StepAgent    StepType = "agent"
	StepApproval StepType = "approval"
)

// Step is one part of a definition.
type Step struct {
	ID   string   `json:"id"`
	Type StepType `json:"type"`
	// Agent and Input are for agent steps.
	Agent string `json:"agent,omitempty"`
	Input string `json:"input,omitempty"`
	// Message is what an approval step asks.
	Message string `json:"message,omitempty"`
}

// Definition is an immutable version of a workflow.
type Definition struct {
	ID        string
	Name      string
	Version   int
	Steps     []Step
	CreatedAt time.Time
}

type RunState string

const (
	RunRunning   RunState = "RUNNING"
	RunWaiting   RunState = "WAITING_FOR_APPROVAL"
	RunCompleted RunState = "COMPLETED"
	RunFailed    RunState = "FAILED"
	RunCancelled RunState = "CANCELLED"
)

func (s RunState) Terminal() bool {
	return s == RunCompleted || s == RunFailed || s == RunCancelled
}

type StepState string

const (
	StepPending StepState = "PENDING"
	StepRunning StepState = "RUNNING"
	StepWaiting StepState = "WAITING_FOR_APPROVAL"
	StepDone    StepState = "DONE"
	StepFailed  StepState = "FAILED"
)

type Run struct {
	ID         string
	WorkflowID string
	State      RunState
	Input      string
	Error      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// RunStep is the progress of one step in one run.
type RunStep struct {
	Position int
	ID       string
	Type     StepType
	// AgentID is fixed when the run starts.
	AgentID     string
	State       StepState
	ExecutionID string
	Prompt      string
	Output      string
}

const (
	maxSteps     = 20
	maxTemplate  = 16 << 10
	maxPrompt    = 256 << 10
	maxRunsInput = 256 << 10
)

var (
	name        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	placeholder = regexp.MustCompile(`\{\{[^{}]*\}\}`)
	reference   = regexp.MustCompile(`^\{\{steps\.([a-zA-Z0-9][a-zA-Z0-9_-]*)\.output\}\}$`)
)

// New validates a definition. Templates may use only {{input}} and the output
// of an earlier agent step.
func New(workflowName string, steps []Step) (Definition, error) {
	invalid := func(format string, args ...any) (Definition, error) {
		return Definition{}, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
	}
	if !name.MatchString(workflowName) {
		return invalid("name must be 1-64 letters, digits, '-' or '_'")
	}
	if len(steps) == 0 || len(steps) > maxSteps {
		return invalid("a workflow has 1 to %d steps", maxSteps)
	}
	seen := make(map[string]StepType)
	for _, s := range steps {
		if !name.MatchString(s.ID) || seen[s.ID] != "" {
			return invalid("step id %q is invalid or repeated", s.ID)
		}
		template := s.Input
		switch s.Type {
		case StepAgent:
			if s.Agent == "" || s.Input == "" || s.Message != "" {
				return invalid("agent step %q needs agent and input only", s.ID)
			}
		case StepApproval:
			if s.Message == "" || s.Agent != "" || s.Input != "" {
				return invalid("approval step %q needs a message only", s.ID)
			}
			template = s.Message
		default:
			return invalid("step %q: type must be agent or approval", s.ID)
		}
		if len(template) > maxTemplate {
			return invalid("step %q: text is too long", s.ID)
		}
		for _, p := range placeholder.FindAllString(template, -1) {
			if p == "{{input}}" {
				continue
			}
			if m := reference.FindStringSubmatch(p); m == nil || seen[m[1]] != StepAgent {
				return invalid("step %q: %s must be {{input}} or an earlier agent step's output", s.ID, p)
			}
		}
		seen[s.ID] = s.Type
	}
	return Definition{
		ID: id.New("wf"), Name: workflowName, Version: 1, Steps: steps, CreatedAt: time.Now().UTC(),
	}, nil
}

// render fills a template once; text that was substituted is never expanded.
func render(template, input string, outputs map[string]string) string {
	return placeholder.ReplaceAllStringFunc(template, func(p string) string {
		if p == "{{input}}" {
			return input
		}
		if m := reference.FindStringSubmatch(p); m != nil {
			return outputs[m[1]]
		}
		return p
	})
}

// Agents looks up the current agents by name.
type Agents interface {
	ListAgents(ctx context.Context) ([]agent.Agent, error)
}

// Start builds a run, fixing which agent version each step uses.
func Start(ctx context.Context, agents Agents, d Definition, input string) (Run, []RunStep, error) {
	if strings.TrimSpace(input) == "" || len(input) > maxRunsInput {
		return Run{}, nil, fmt.Errorf("%w: input is required", ErrInvalid)
	}
	ids, err := agentIDs(ctx, agents)
	if err != nil {
		return Run{}, nil, err
	}
	now := time.Now().UTC()
	run := Run{ID: id.New("run"), WorkflowID: d.ID, State: RunRunning, Input: input, CreatedAt: now, UpdatedAt: now}
	var steps []RunStep
	for i, s := range d.Steps {
		step := RunStep{Position: i, ID: s.ID, Type: s.Type, State: StepPending}
		if s.Type == StepAgent {
			var ok bool
			if step.AgentID, ok = ids[s.Agent]; !ok {
				return Run{}, nil, fmt.Errorf("%w: no agent named %q", ErrInvalid, s.Agent)
			}
		}
		steps = append(steps, step)
	}
	return run, steps, nil
}

func agentIDs(ctx context.Context, agents Agents) (map[string]string, error) {
	all, err := agents.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	ids := make(map[string]string, len(all))
	for _, a := range all {
		ids[a.Name] = a.ID
	}
	return ids, nil
}

// CheckAgents reports a step that names an agent that does not exist.
func CheckAgents(ctx context.Context, agents Agents, d Definition) error {
	ids, err := agentIDs(ctx, agents)
	if err != nil {
		return err
	}
	for _, s := range d.Steps {
		if s.Type == StepAgent && ids[s.Agent] == "" {
			return fmt.Errorf("%w: no agent named %q", ErrInvalid, s.Agent)
		}
	}
	return nil
}
