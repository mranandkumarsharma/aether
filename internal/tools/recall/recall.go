// Package recall implements the memory tools.
package recall

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

const maxFact = 500

// Memory stores what agents are asked to remember. Storage implements it.
type Memory interface {
	AddMemory(ctx context.Context, agentName, id, text string) error
	Recall(ctx context.Context, agentName, query string, limit int) ([]string, error)
	RecallRuns(ctx context.Context, agentName, query string, limit int) ([]string, error)
}

type tools struct{ memory Memory }

// Tools returns recall, recall_runs, and remember.
func Tools(memory Memory) []toolkit.Tool {
	r := tools{memory}
	return []toolkit.Tool{
		{
			Name: "recall", Version: "1", ReadOnly: true, Quiet: true,
			Description: "Search saved facts. Check before asking the user to repeat something.",
			Params:      []toolkit.Param{{Name: "query", Kind: "string", Description: "Omit for the most recent."}},
			Timeout:     10 * time.Second, MaxOutput: toolkit.MaxOutput, Run: r.recall,
		},
		{
			Name: "recall_runs", Version: "1", ReadOnly: true, Quiet: true, Outside: true,
			Description: "Search your earlier questions and answers.",
			Params:      []toolkit.Param{{Name: "query", Kind: "string", Description: "Omit for the most recent."}},
			Timeout:     10 * time.Second, MaxOutput: toolkit.MaxOutput, Run: r.recallRuns,
		},
		{
			// A saved fact steers later runs, so a person approves each one.
			Name: "remember", Version: "1",
			Description: "Save one short fact for later runs.",
			Params:      []toolkit.Param{{Name: "fact", Kind: "string", Required: true, Description: "One sentence."}},
			Timeout:     10 * time.Second, MaxOutput: toolkit.MaxOutput, Run: r.remember, Preview: previewRemember,
		},
	}
}

func fact(args toolkit.Args) (string, error) {
	f, _ := args["fact"].(string)
	f = strings.TrimSpace(f)
	if f == "" || len(f) > maxFact || strings.ContainsFunc(f, toolkit.Hidden) {
		return "", fmt.Errorf("a fact must be 1 to %d bytes of plain text", maxFact)
	}
	return f, nil
}

func previewRemember(_ agent.Agent, args toolkit.Args) (string, string, error) {
	f, err := fact(args)
	return "Save to memory:\n+" + f, "memory", err
}

func (r tools) remember(ctx context.Context, a agent.Agent, args toolkit.Args, c execution.Call) (string, error) {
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

func (r tools) recall(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	if r.memory == nil {
		return "", errors.New("memory is not available")
	}
	query, _ := args["query"].(string)
	found, err := r.memory.Recall(ctx, a.Name, query, 15)
	return remembered(found, err)
}

func (r tools) recallRuns(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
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
