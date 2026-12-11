// Package agent defines agent configuration. An agent is configuration; one
// particular run of it is an execution.
package agent

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"aether/internal/id"
)

var (
	ErrInvalid  = errors.New("invalid agent")
	ErrNotFound = errors.New("agent not found")
	ErrExists   = errors.New("agent already exists")
)

const maxInstructionBytes = 64 << 10

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// Agent is an immutable agent definition.
type Agent struct {
	ID           string
	Name         string
	Version      int
	Instructions string
	// Model has the form "provider:model".
	Model string
	// Tools names the tools this agent may use. No other tool may run.
	Tools []string
	// AllowedPaths are the only directories its file tools may read.
	AllowedPaths []string
	// WritePaths are the only directories it may change, and then only with
	// approval. Read access does not imply write access.
	WritePaths []string
	CreatedAt  time.Time
}

// New validates the definition and returns version 1 of an agent.
func New(name, instructions, model string) (Agent, error) {
	a := Agent{
		ID:           id.New("agent"),
		Name:         name,
		Version:      1,
		Instructions: instructions,
		Model:        model,
		Tools:        []string{},
		AllowedPaths: []string{},
		WritePaths:   []string{},
		CreatedAt:    time.Now().UTC(),
	}
	if !namePattern.MatchString(name) {
		return Agent{}, fmt.Errorf("%w: name must be 1-64 letters, digits, '-' or '_'", ErrInvalid)
	}
	if len(instructions) > maxInstructionBytes {
		return Agent{}, fmt.Errorf("%w: instructions exceed %d bytes", ErrInvalid, maxInstructionBytes)
	}
	if _, _, err := a.ModelRef(); err != nil {
		return Agent{}, err
	}
	return a, nil
}

// ModelRef splits Model into its provider and model names.
func (a Agent) ModelRef() (provider, model string, err error) {
	provider, model, ok := strings.Cut(a.Model, ":")
	if !ok || provider == "" || model == "" {
		return "", "", fmt.Errorf("%w: model must have the form provider:model", ErrInvalid)
	}
	return provider, model, nil
}
