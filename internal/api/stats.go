package api

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

const (
	// statsDays is how many days, today included, the activity covers.
	statsDays = 14
	// statsWindow is how far back the counts for each agent and workflow go.
	statsWindow = 30 * 24 * time.Hour
	// statsRecent is how many of the latest outcomes are kept for each.
	statsRecent = 10
)

// Stats is what Aether has done lately, counted in the database.
type Stats struct {
	// Days are the last 14 days by this Mac's clock, oldest first.
	Days []StatsDay `json:"days"`
	// Agents and Workflows count the last 30 days, the busiest first.
	Agents    []AgentStats    `json:"agents"`
	Workflows []WorkflowStats `json:"workflows"`
	// Waiting counts runs and workflow runs of the last 30 days that wait for
	// a person; Active those still at work.
	Waiting int `json:"waiting"`
	Active  int `json:"active"`
}

// StatsDay is one day's runs, workflow runs, and tokens.
type StatsDay struct {
	Date         string `json:"date"`
	Runs         Counts `json:"runs"`
	WorkflowRuns Counts `json:"workflow_runs"`
	Tokens       int    `json:"tokens"`
}

// Counts splits runs by how they ended: done, failed, or anything else
// (cancelled, waiting, or still going).
type Counts struct {
	Done   int `json:"done"`
	Failed int `json:"failed"`
	Other  int `json:"other"`
}

// AgentStats is one agent's runs. Recent are the states of its latest runs,
// oldest first.
type AgentStats struct {
	AgentID string     `json:"agent_id"`
	Counts             // runs by outcome
	Runs    int        `json:"runs"`
	LastAt  *time.Time `json:"last_at,omitempty"`
	Recent  []string   `json:"recent"`
}

// WorkflowStats is one workflow's runs, all its versions together.
type WorkflowStats struct {
	Name   string     `json:"name"`
	Counts            // runs by outcome
	Runs   int        `json:"runs"`
	LastAt *time.Time `json:"last_at,omitempty"`
	Recent []string   `json:"recent"`
}

type statsStore interface {
	ExecutionsSince(ctx context.Context, since time.Time) ([]execution.RunSummary, error)
	TokensSince(ctx context.Context, since time.Time) ([]execution.TokenUse, error)
	RunsSince(ctx context.Context, since time.Time) ([]workflow.RunSummary, error)
	WorkflowNames(ctx context.Context, ids []string) (map[string]string, error)
	ChangeVersion() string
}

// statsAPI counts what Aether has done, for the home screen.
type statsAPI struct {
	replier
	store statsStore
	now   func() time.Time

	// The last answer, kept until the data changes or the day turns.
	mu     sync.Mutex
	key    string
	cached Stats
}

func (h *statsAPI) routes() []route {
	return []route{{"GET /v1/stats", h.stats, true}}
}

func (h *statsAPI) stats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	now = now.In(time.Local)
	key := h.store.ChangeVersion() + " " + now.Format(time.DateOnly)
	h.mu.Lock()
	if key == h.key {
		out := h.cached
		h.mu.Unlock()
		h.respond(w, http.StatusOK, out)
		return
	}
	h.mu.Unlock()
	since := now.Add(-statsWindow)
	runs, err := h.store.ExecutionsSince(ctx, since)
	if err != nil {
		h.error(w, err)
		return
	}
	flows, err := h.store.RunsSince(ctx, since)
	if err != nil {
		h.error(w, err)
		return
	}
	dayStart := startOfDay(now).AddDate(0, 0, -(statsDays - 1))
	tokens, err := h.store.TokensSince(ctx, dayStart)
	if err != nil {
		h.error(w, err)
		return
	}
	ids := make([]string, 0, len(flows))
	for _, f := range flows {
		ids = append(ids, f.WorkflowID)
	}
	names, err := h.store.WorkflowNames(ctx, slices.Compact(slices.Sorted(slices.Values(ids))))
	if err != nil {
		h.error(w, err)
		return
	}
	nameOf := func(id string) (string, error) {
		if name, ok := names[id]; ok {
			return name, nil
		}
		return "removed", nil
	}
	out, err := countActivity(now, runs, flows, tokens, nameOf)
	if err != nil {
		h.error(w, err)
		return
	}
	h.mu.Lock()
	h.key, h.cached = key, out
	h.mu.Unlock()
	h.respond(w, http.StatusOK, out)
}

// countActivity counts runs and tokens by day, agent, and workflow.
func countActivity(now time.Time, runs []execution.RunSummary, flows []workflow.RunSummary,
	tokens []execution.TokenUse, nameOf func(id string) (string, error)) (Stats, error) {
	loc := now.Location()
	first := startOfDay(now).AddDate(0, 0, -(statsDays - 1))
	out := Stats{Days: make([]StatsDay, statsDays), Agents: []AgentStats{}, Workflows: []WorkflowStats{}}
	for i := range out.Days {
		out.Days[i].Date = first.AddDate(0, 0, i).Format(time.DateOnly)
	}
	day := func(at time.Time) int {
		at = at.In(loc)
		if at.Before(first) {
			return -1
		}
		return int(startOfDay(at).Sub(first).Hours()/24 + 0.5)
	}

	agents := map[string]*AgentStats{}
	var agentOrder []string
	for _, r := range runs {
		outcome := executionOutcome(r.State)
		if i := day(r.CreatedAt); i >= 0 && i < statsDays {
			outcome.add(&out.Days[i].Runs)
		}
		a := agents[r.AgentID]
		if a == nil {
			a = &AgentStats{AgentID: r.AgentID, Recent: []string{}}
			agents[r.AgentID] = a
			agentOrder = append(agentOrder, r.AgentID)
		}
		a.Runs++
		outcome.add(&a.Counts)
		at := r.CreatedAt
		a.LastAt = &at
		a.Recent = keepLatest(a.Recent, string(r.State))
		switch {
		case r.State == execution.StateWaitingForApproval || r.State == execution.StateRecoveryRequired:
			out.Waiting++
		case !r.State.Terminal():
			out.Active++
		}
	}
	for _, id := range agentOrder {
		out.Agents = append(out.Agents, *agents[id])
	}

	flowsByName := map[string]*WorkflowStats{}
	var flowOrder []string
	for _, r := range flows {
		name, err := nameOf(r.WorkflowID)
		if err != nil {
			return Stats{}, err
		}
		outcome := runOutcome(r.State)
		if i := day(r.CreatedAt); i >= 0 && i < statsDays {
			outcome.add(&out.Days[i].WorkflowRuns)
		}
		f := flowsByName[name]
		if f == nil {
			f = &WorkflowStats{Name: name, Recent: []string{}}
			flowsByName[name] = f
			flowOrder = append(flowOrder, name)
		}
		f.Runs++
		outcome.add(&f.Counts)
		at := r.CreatedAt
		f.LastAt = &at
		f.Recent = keepLatest(f.Recent, string(r.State))
		switch {
		case r.State == workflow.RunWaiting:
			out.Waiting++
		case !r.State.Terminal():
			out.Active++
		}
	}
	for _, name := range flowOrder {
		out.Workflows = append(out.Workflows, *flowsByName[name])
	}

	for _, t := range tokens {
		if i := day(t.At); i >= 0 && i < statsDays {
			out.Days[i].Tokens += t.Input + t.Output
		}
	}
	sort.SliceStable(out.Agents, func(i, j int) bool { return out.Agents[i].Runs > out.Agents[j].Runs })
	sort.SliceStable(out.Workflows, func(i, j int) bool { return out.Workflows[i].Runs > out.Workflows[j].Runs })
	return out, nil
}

// An outcome is where a run got to, as counted.
type outcome int

const (
	outcomeOther outcome = iota
	outcomeDone
	outcomeFailed
)

func (o outcome) add(c *Counts) {
	switch o {
	case outcomeDone:
		c.Done++
	case outcomeFailed:
		c.Failed++
	default:
		c.Other++
	}
}

func executionOutcome(s execution.State) outcome {
	switch s {
	case execution.StateCompleted:
		return outcomeDone
	case execution.StateFailed:
		return outcomeFailed
	}
	return outcomeOther
}

func runOutcome(s workflow.RunState) outcome {
	switch s {
	case workflow.RunCompleted:
		return outcomeDone
	case workflow.RunFailed:
		return outcomeFailed
	}
	return outcomeOther
}

// keepLatest adds a state, keeping only the latest few.
func keepLatest(recent []string, state string) []string {
	recent = append(recent, state)
	if len(recent) > statsRecent {
		recent = recent[len(recent)-statsRecent:]
	}
	return recent
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}
