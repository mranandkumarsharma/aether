// Package registry registers agents. It applies, in order, every rule an agent
// must pass before it is stored, whoever asks.
package registry

import (
	"context"
	"sync"

	"aether/internal/agent"
	"aether/internal/inference"
)

// Store holds agent versions.
type Store interface {
	CreateAgent(ctx context.Context, a agent.Agent) error
	// PutAgent stores a new version, or returns the existing one if nothing
	// differs.
	PutAgent(ctx context.Context, a agent.Agent) (agent.Agent, error)
	ListAllAgents(ctx context.Context) ([]agent.Agent, error)
}

// Tools decides what an agent may be given.
type Tools interface {
	// PrepareMCP replaces the agent's MCP grants with ones for refs.
	PrepareMCP(ctx context.Context, a *agent.Agent, refs []string) error
	Prepare(a *agent.Agent) error
	// CheckWriteAccess refuses an agent that could write tool code, or whose
	// tool code another agent could write.
	CheckWriteAccess(a agent.Agent, others []agent.Agent) error
}

// Providers knows which model providers exist.
type Providers interface {
	Get(name string) (inference.ModelProvider, error)
}

// Registry registers agents. Use one for a store: it serializes registration.
type Registry struct {
	store     Store
	tools     Tools
	providers Providers
	// mu is held from the check across all agents until the agent is stored,
	// so that two registrations cannot each pass before the other is visible.
	mu sync.Mutex
}

// New returns a registry.
func New(store Store, tools Tools, providers Providers) *Registry {
	return &Registry{store: store, tools: tools, providers: providers}
}

// Register validates an agent and stores it. With replace, an agent of the same
// name gets a new version. It returns what was stored, and whether that is a
// new record.
func (r *Registry) Register(ctx context.Context, a agent.Agent, mcpTools []string, replace bool) (agent.Agent, bool, error) {
	var none agent.Agent
	// Grants sent by a client are never trusted: PrepareMCP replaces them.
	if err := r.tools.PrepareMCP(ctx, &a, mcpTools); err != nil {
		return none, false, err
	}
	if err := r.tools.Prepare(&a); err != nil {
		return none, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	others, err := r.store.ListAllAgents(ctx)
	if err != nil {
		return none, false, err
	}
	if err := r.tools.CheckWriteAccess(a, others); err != nil {
		return none, false, err
	}
	provider, _, err := a.ModelRef()
	if err != nil {
		return none, false, err
	}
	if _, err := r.providers.Get(provider); err != nil {
		return none, false, err
	}
	if !replace {
		if err := r.store.CreateAgent(ctx, a); err != nil {
			return none, false, err
		}
		return a, true, nil
	}
	stored, err := r.store.PutAgent(ctx, a)
	if err != nil {
		return none, false, err
	}
	return stored, stored.ID == a.ID, nil
}
