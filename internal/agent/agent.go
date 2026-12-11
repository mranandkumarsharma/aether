// Package agent defines agent configuration. An agent is configuration; one
// particular run of it is an execution.
package agent

import (
	"encoding/json"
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

// Param is one argument of a custom tool.
type Param struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // string, integer, number, or boolean
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
}

// CustomTool is a Python function the daemon runs in its own process.
type CustomTool struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Params      []Param `json:"parameters"`
	// ReadOnly tools run without approval and may be repeated.
	ReadOnly       bool   `json:"read_only"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Python         string `json:"python"`
	SDKPath        string `json:"sdk_path"`
	Module         string `json:"module"`
	// ModuleHash is set at registration. A changed file does not run.
	ModuleHash string `json:"module_hash"`
}

// Command is a program the user allows an agent to run, with fixed arguments.
type Command struct {
	Name string `json:"name"`
	// Argv starts with the absolute path of the program.
	Argv []string `json:"argv"`
}

// MCPTool is one tool of an MCP server, as it was when the user granted it.
type MCPTool struct {
	// Name is what the model sees.
	Name        string          `json:"name"`
	Server      string          `json:"server"`
	Tool        string          `json:"tool"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
	Hash        string          `json:"hash"`
	ReadOnly    bool            `json:"read_only,omitempty"`
	// ServerHash pins the server's program, arguments, and secrets.
	ServerHash string `json:"server_hash"`
	// CodeDirs hold the server's program, which agents must not write.
	CodeDirs []string `json:"code_dirs,omitempty"`
}

// Options configures tools that need more than folders. Every field is a
// grant made by the user.
type Options struct {
	// Hosts are the only sites web_fetch may read.
	Hosts      []string  `json:"allowed_hosts,omitempty"`
	Commands   []Command `json:"commands,omitempty"`
	CommandDir string    `json:"command_dir,omitempty"`
	SkillsDir  string    `json:"skills_dir,omitempty"`
	// MCP is filled in by the daemon from "server/tool" references.
	MCP []MCPTool `json:"mcp,omitempty"`
}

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
	// Custom describes the Python tools among Tools.
	Custom    []CustomTool
	Options   Options
	CreatedAt time.Time
	// Retired is set when an agent is read from storage and it is a version that
	// has been replaced or removed. Retired versions can still finish their runs.
	Retired bool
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
		Custom:       []CustomTool{},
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
