package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"aether/internal/agent"
	"aether/internal/audit"
	"aether/internal/execution"
)

// runStore is what the run endpoints read.
type runStore interface {
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
	IsCurrentAgent(ctx context.Context, id string) (bool, error)
	GetExecution(ctx context.Context, id string) (execution.Execution, error)
	ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error)
	ListRecentExecutions(ctx context.Context, limit int) ([]execution.Execution, error)
	ExecutionsOfAgent(ctx context.Context, agentID string, limit int) ([]execution.Execution, error)
	ListEvents(ctx context.Context, executionID string, after int64, limit int) ([]execution.Event, error)
	ListInvocations(ctx context.Context, executionID string) ([]execution.ToolInvocation, error)
	ListApprovals(ctx context.Context, executionID string) ([]execution.Approval, error)
	ExecutionSources(ctx context.Context, ids []string) (map[string]execution.Source, error)
	SearchDirectExecutions(ctx context.Context, q string, limit int) ([]execution.Execution, error)
}

// withSources marks each run with the chat or workflow run it was part of.
func (h *runAPI) withSources(ctx context.Context, items []Execution) error {
	ids := make([]string, len(items))
	for i, x := range items {
		ids[i] = x.ID
	}
	found, err := h.store.ExecutionSources(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		if src, ok := found[items[i].ID]; ok {
			items[i].Source = &RunSource{Kind: src.Kind, ID: src.ID, Name: src.Name}
		}
	}
	return nil
}

// Observer describes what happened to a call whose outcome is unknown.
type Observer interface {
	Observe(a agent.Agent, name, arguments string) string
}

// runAPI serves executions, their events, and the answers a person gives.
type runAPI struct {
	replier
	store     runStore
	engine    Engine
	scheduler Scheduler
	tools     Observer
	// stop, when closed, ends open event streams.
	stop    <-chan struct{}
	streams atomic.Int32
	// note records a decision in the audit log; account is whose runs these are.
	note    func(*http.Request, audit.Event)
	account string
}

func (h *runAPI) routes() []route {
	return []route{
		{"POST /v1/agents/{id}/executions", h.create, true},
		{"GET /v1/executions", h.list, true},
		{"GET /v1/executions/{id}", h.get, true},
		{"GET /v1/executions/{id}/partial", h.partial, true},
		{"POST /v1/executions/{id}/cancel", h.cancel, true},
		{"GET /v1/executions/{id}/events", h.listEvents, true},
		{"GET /v1/executions/{id}/tool-invocations", h.listInvocations, true},
		{"GET /v1/executions/{id}/approvals", h.listApprovals, true},
		{"POST /v1/approvals/{id}/decision", h.decide, true},
		{"POST /v1/tool-invocations/{id}/reconcile", h.reconcile, true},
	}
}

func (h *runAPI) list(w http.ResponseWriter, r *http.Request) {
	direct := r.URL.Query().Get("scope") == "direct"
	limit, ok := h.listLimit(w, r, map[bool]int{true: 200, false: recentLimit}[direct])
	if !ok {
		return
	}
	var all []execution.Execution
	var err error
	switch q := r.URL.Query(); {
	case q.Get("waiting") == "true":
		// Every run that waits for a person, however many came after it.
		all, err = h.store.ListExecutions(r.Context(), execution.StateWaitingForApproval, execution.StateRecoveryRequired)
	case direct:
		// ?scope=direct lists only the runs started on their own, neither a
		// chat's turn nor a workflow's step; q keeps those whose task or answer
		// has the words.
		all, err = h.store.SearchDirectExecutions(r.Context(), strings.TrimSpace(q.Get("q")), limit)
	case q.Get("agent") != "":
		// The runs of every version of one agent.
		all, err = h.store.ExecutionsOfAgent(r.Context(), q.Get("agent"), limit)
	default:
		all, err = h.store.ListRecentExecutions(r.Context(), limit)
	}
	if err != nil {
		h.error(w, err)
		return
	}
	out := ExecutionList{Executions: make([]Execution, 0, len(all))}
	for _, x := range all {
		item := toExecution(x)
		if wantsSummary(r) {
			item.Input, item.Output, item.Error = brief(item.Input), "", brief(item.Error)
		}
		out.Executions = append(out.Executions, item)
	}
	if err := h.withSources(r.Context(), out.Executions); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, out)
}

func (h *runAPI) create(w http.ResponseWriter, r *http.Request) {
	var req CreateExecutionRequest
	if !h.decode(w, r, &req) {
		return
	}
	if req.Input == "" {
		h.fail(w, http.StatusBadRequest, "invalid_request", "input is required")
		return
	}
	if current, err := h.store.IsCurrentAgent(r.Context(), r.PathValue("id")); err != nil {
		h.error(w, err)
		return
	} else if !current {
		h.fail(w, http.StatusConflict, "conflict", "that version of the agent has been replaced")
		return
	}
	queued, err := h.store.ListExecutions(r.Context(), execution.StateQueued)
	if err != nil {
		h.error(w, err)
		return
	}
	if len(queued) >= maxQueued {
		h.fail(w, http.StatusTooManyRequests, "queue_full", "too many executions are waiting to run")
		return
	}
	x, err := h.engine.Create(r.Context(), r.PathValue("id"), req.Input)
	if err != nil {
		h.error(w, err)
		return
	}
	h.scheduler.Wake()
	h.respond(w, http.StatusAccepted, toExecution(x))
}

func (h *runAPI) get(w http.ResponseWriter, r *http.Request) {
	x, err := h.store.GetExecution(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	one := []Execution{toExecution(x)}
	if err := h.withSources(r.Context(), one); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, one[0])
}

// PartialAnswer is the part of an answer received so far. It is not saved, and
// is empty unless the execution is waiting for its model.
type PartialAnswer struct {
	State string `json:"state"`
	Text  string `json:"text"`
}

// partial is small, so that it can be asked for often while an answer arrives.
func (h *runAPI) partial(w http.ResponseWriter, r *http.Request) {
	x, err := h.store.GetExecution(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	out := PartialAnswer{State: string(x.State)}
	if x.State == execution.StateWaitingForModel {
		out.Text = h.engine.Partial(x.ID)
	}
	h.respond(w, http.StatusOK, out)
}

func (h *runAPI) cancel(w http.ResponseWriter, r *http.Request) {
	x, err := h.scheduler.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, toExecution(x))
}

func (h *runAPI) listEvents(w http.ResponseWriter, r *http.Request) {
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			h.fail(w, http.StatusBadRequest, "invalid_request", "after must be a non-negative integer")
			return
		}
		after = n
	}
	id := r.PathValue("id")
	if _, err := h.store.GetExecution(r.Context(), id); err != nil {
		h.error(w, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		h.streamEvents(w, r, id, after)
		return
	}
	events, err := h.store.ListEvents(r.Context(), id, after, maxEventsPage)
	if err != nil {
		h.error(w, err)
		return
	}
	out := EventList{Events: make([]Event, 0, len(events))}
	for _, e := range events {
		out.Events = append(out.Events, toEvent(e))
	}
	h.respond(w, http.StatusOK, out)
}

func (h *runAPI) listInvocations(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	x, err := h.store.GetExecution(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	a, err := h.store.GetAgent(r.Context(), x.AgentID)
	if err != nil {
		h.error(w, err)
		return
	}
	invocations, err := h.store.ListInvocations(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	out := ToolInvocationList{ToolInvocations: make([]ToolInvocation, 0, len(invocations))}
	for _, i := range invocations {
		item := toInvocation(i)
		if i.State == execution.InvocationUnknown {
			item.Observation = h.tools.Observe(a, i.Name, i.Arguments)
		}
		out.ToolInvocations = append(out.ToolInvocations, item)
	}
	h.respond(w, http.StatusOK, out)
}
