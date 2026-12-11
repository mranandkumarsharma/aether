package api

import (
	"context"
	"net/http"
	"time"

	"aether/internal/workflow"
)

type Workflow struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Version   int             `json:"version"`
	Steps     []workflow.Step `json:"steps"`
	CreatedAt time.Time       `json:"created_at"`
}

type WorkflowList struct {
	Workflows []Workflow `json:"workflows"`
}

type PutWorkflowRequest struct {
	Name  string          `json:"name"`
	Steps []workflow.Step `json:"steps"`
}

type WorkflowStep struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	State       string `json:"state"`
	ExecutionID string `json:"execution_id,omitempty"`
	// ExecutionState shows when an agent step is waiting for a person.
	ExecutionState string `json:"execution_state,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Output         string `json:"output,omitempty"`
}

type WorkflowRun struct {
	ID         string         `json:"id"`
	WorkflowID string         `json:"workflow_id"`
	Name       string         `json:"name"`
	State      string         `json:"state"`
	Input      string         `json:"input"`
	Error      string         `json:"error,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	Steps      []WorkflowStep `json:"steps,omitempty"`
}

type WorkflowRunList struct {
	Runs []WorkflowRun `json:"runs"`
}

// StepDecisionRequest answers an approval step, named so that the answer
// cannot apply to a different question.
type StepDecisionRequest struct {
	Step     string `json:"step"`
	Decision string `json:"decision"`
}

// workflowStore is what the workflow endpoints need, beyond what running one
// already requires.
type workflowStore interface {
	workflow.Store
	workflow.Agents
	PutWorkflow(ctx context.Context, d workflow.Definition) (workflow.Definition, error)
	ListWorkflows(ctx context.Context) ([]workflow.Definition, error)
	IsCurrentWorkflow(ctx context.Context, id string) (bool, error)
	RemoveWorkflow(ctx context.Context, id string) error
	CreateRun(ctx context.Context, run workflow.Run, steps []workflow.RunStep) error
	ListRuns(ctx context.Context, limit int) ([]workflow.Run, error)
}

// workflowAPI serves workflow definitions and their runs.
type workflowAPI struct {
	replier
	store     workflowStore
	scheduler Scheduler
	// runner is woken when a run can advance.
	runner interface{ Wake() }
}

func (h *workflowAPI) routes() []route {
	return []route{
		{"PUT /v1/workflows", h.put, false},
		{"GET /v1/workflows", h.list, true},
		{"DELETE /v1/workflows/{id}", h.remove, false},
		{"POST /v1/workflows/{id}/runs", h.startRun, true},
		{"GET /v1/workflow-runs", h.listRuns, true},
		{"GET /v1/workflow-runs/{id}", h.getRun, true},
		{"POST /v1/workflow-runs/{id}/cancel", h.cancelRun, true},
		{"POST /v1/workflow-runs/{id}/decision", h.decideRun, true},
	}
}

func toWorkflow(d workflow.Definition) Workflow {
	return Workflow{ID: d.ID, Name: d.Name, Version: d.Version, Steps: d.Steps, CreatedAt: d.CreatedAt}
}

func toRun(r workflow.Run, name string) WorkflowRun {
	return WorkflowRun{
		ID: r.ID, WorkflowID: r.WorkflowID, Name: name, State: string(r.State), Input: r.Input,
		Error: r.Error, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (h *workflowAPI) put(w http.ResponseWriter, r *http.Request) {
	var req PutWorkflowRequest
	if !h.decode(w, r, &req) {
		return
	}
	d, err := workflow.New(req.Name, req.Steps)
	if err == nil {
		err = workflow.CheckAgents(r.Context(), h.store, d)
	}
	if err == nil {
		d, err = h.store.PutWorkflow(r.Context(), d)
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, toWorkflow(d))
}

func (h *workflowAPI) list(w http.ResponseWriter, r *http.Request) {
	all, err := h.store.ListWorkflows(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	out := WorkflowList{Workflows: make([]Workflow, 0, len(all))}
	for _, d := range all {
		out.Workflows = append(out.Workflows, toWorkflow(d))
	}
	h.respond(w, http.StatusOK, out)
}

func (h *workflowAPI) startRun(w http.ResponseWriter, r *http.Request) {
	var req CreateExecutionRequest
	if !h.decode(w, r, &req) {
		return
	}
	d, err := h.store.GetWorkflow(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	if current, err := h.store.IsCurrentWorkflow(r.Context(), d.ID); err != nil {
		h.error(w, err)
		return
	} else if !current {
		h.fail(w, http.StatusConflict, "conflict", "that version of the workflow has been replaced")
		return
	}
	active, err := h.store.ActiveRuns(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	if len(active) >= maxQueued {
		h.fail(w, http.StatusTooManyRequests, "queue_full", "too many workflows are running")
		return
	}
	run, steps, err := workflow.Start(r.Context(), h.store, d, req.Input)
	if err == nil {
		err = h.store.CreateRun(r.Context(), run, steps)
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.runner.Wake()
	h.respond(w, http.StatusAccepted, toRun(run, d.Name))
}

func (h *workflowAPI) listRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := h.store.ListRuns(r.Context(), recentLimit)
	if err != nil {
		h.error(w, err)
		return
	}
	out := WorkflowRunList{Runs: make([]WorkflowRun, 0, len(runs))}
	names := make(map[string]string)
	for _, run := range runs {
		if names[run.WorkflowID] == "" {
			d, err := h.store.GetWorkflow(r.Context(), run.WorkflowID)
			if err != nil {
				h.error(w, err)
				return
			}
			names[run.WorkflowID] = d.Name
		}
		item := toRun(run, names[run.WorkflowID])
		if wantsSummary(r) {
			item.Input, item.Error = brief(item.Input), brief(item.Error)
		}
		out.Runs = append(out.Runs, item)
	}
	h.respond(w, http.StatusOK, out)
}

func (h *workflowAPI) writeRun(w http.ResponseWriter, r *http.Request, id string) {
	run, steps, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	d, err := h.store.GetWorkflow(r.Context(), run.WorkflowID)
	if err != nil {
		h.error(w, err)
		return
	}
	out := toRun(run, d.Name)
	for _, st := range steps {
		step := WorkflowStep{
			ID: st.ID, Type: string(st.Type), State: string(st.State),
			ExecutionID: st.ExecutionID, Prompt: st.Prompt, Output: st.Output,
		}
		if st.State == workflow.StepRunning {
			x, err := h.store.GetExecution(r.Context(), st.ExecutionID)
			if err != nil {
				h.error(w, err)
				return
			}
			step.ExecutionState = string(x.State)
		}
		out.Steps = append(out.Steps, step)
	}
	h.respond(w, http.StatusOK, out)
}

func (h *workflowAPI) getRun(w http.ResponseWriter, r *http.Request) {
	h.writeRun(w, r, r.PathValue("id"))
}

func (h *workflowAPI) cancelRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	executionID, err := h.store.CancelRun(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	if executionID != "" {
		// Already cancelled in the store; this stops work in progress, even if
		// the client has gone.
		if _, err := h.scheduler.Cancel(context.WithoutCancel(r.Context()), executionID); err != nil {
			h.log.Debug("cancel workflow step", "execution_id", executionID, "error", err)
		}
	}
	h.writeRun(w, r, id)
}

func (h *workflowAPI) decideRun(w http.ResponseWriter, r *http.Request) {
	var req StepDecisionRequest
	if !h.decode(w, r, &req) {
		return
	}
	if req.Decision != "approve" && req.Decision != "deny" {
		h.fail(w, http.StatusBadRequest, "invalid_request", `decision must be "approve" or "deny"`)
		return
	}
	id := r.PathValue("id")
	if err := workflow.Decide(r.Context(), h.store, id, req.Step, req.Decision == "approve"); err != nil {
		h.error(w, err)
		return
	}
	h.runner.Wake()
	h.writeRun(w, r, id)
}

func (h *workflowAPI) remove(w http.ResponseWriter, r *http.Request) {
	if err := h.store.RemoveWorkflow(r.Context(), r.PathValue("id")); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}
