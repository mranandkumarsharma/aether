package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
)

const maxFact = 500

// Memory stores what agents are asked to remember.
type Memory interface {
	AddMemory(ctx context.Context, agentName, id, text string) error
	Recall(ctx context.Context, agentName, query string, limit int) ([]string, error)
	RecallRuns(ctx context.Context, agentName, query string, limit int) ([]string, error)
}

func (r *Runtime) memoryTools() []tool {
	return []tool{
		{
			name: "recall", version: "1", readOnly: true,
			description: "Search facts saved earlier. Check this before asking the user to repeat something.",
			params:      []param{{name: "query", kind: "string", description: "Words to look for. Omit for the most recent."}},
			timeout:     10 * time.Second, maxOutput: maxToolOutput, run: r.recall,
		},
		{
			name: "recall_runs", version: "1", readOnly: true,
			description: "Search the questions and answers of your earlier runs.",
			params:      []param{{name: "query", kind: "string", description: "Words to look for. Omit for the most recent."}},
			timeout:     10 * time.Second, maxOutput: maxToolOutput, run: r.recallRuns,
		},
		{
			// A saved fact steers later runs, so a person approves each one.
			name: "remember", version: "1",
			description: "Save one short fact to use in later runs. The user must approve it.",
			params:      []param{{name: "fact", kind: "string", required: true, description: "The fact, in one sentence."}},
			timeout:     10 * time.Second, maxOutput: maxToolOutput, run: r.remember, preview: previewRemember,
		},
	}
}

func fact(args arguments) (string, error) {
	f, _ := args["fact"].(string)
	f = strings.TrimSpace(f)
	if f == "" || len(f) > maxFact || strings.ContainsFunc(f, hidden) {
		return "", fmt.Errorf("a fact must be 1 to %d bytes of plain text", maxFact)
	}
	return f, nil
}

func previewRemember(_ agent.Agent, args arguments) (string, string, error) {
	f, err := fact(args)
	return "Save to memory:\n+" + f, "memory", err
}

func (r *Runtime) remember(ctx context.Context, a agent.Agent, args arguments, c execution.Call) (string, error) {
	f, err := fact(args)
	if err != nil {
		return "", err
	}
	if r.memory == nil {
		return "", errors.New("memory is not available")
	}
	if err := r.memory.AddMemory(ctx, a.Name, c.InvocationID, f); err != nil {
		return "", err
	}
	return "saved", nil
}

func (r *Runtime) recall(ctx context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	if r.memory == nil {
		return "", errors.New("memory is not available")
	}
	query, _ := args["query"].(string)
	found, err := r.memory.Recall(ctx, a.Name, query, 15)
	return remembered(found, err)
}

func (r *Runtime) recallRuns(ctx context.Context, a agent.Agent, args arguments, _ execution.Call) (string, error) {
	if r.memory == nil {
		return "", errors.New("memory is not available")
	}
	query, _ := args["query"].(string)
	found, err := r.memory.RecallRuns(ctx, a.Name, query, 5)
	return remembered(found, err)
}

func remembered(found []string, err error) (string, error) {
	if err != nil {
		return "", errors.New("memory could not be searched")
	}
	if len(found) == 0 {
		return "[nothing found]", nil
	}
	return strings.Join(found, "\n"), nil
}
