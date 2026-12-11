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

func toWorkflow(d workflow.Definition) Workflow {
	return Workflow{ID: d.ID, Name: d.Name, Version: d.Version, Steps: d.Steps, CreatedAt: d.CreatedAt}
}

func toRun(r workflow.Run, name string) WorkflowRun {
	return WorkflowRun{
		ID: r.ID, WorkflowID: r.WorkflowID, Name: name, State: string(r.State), Input: r.Input,
		Error: r.Error, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (s *Server) putWorkflow(w http.ResponseWriter, r *http.Request) {
	var req PutWorkflowRequest
	if !s.decode(w, r, &req) {
		return
	}
	d, err := workflow.New(req.Name, req.Steps)
	if err == nil {
		err = workflow.CheckAgents(r.Context(), s.Store, d)
	}
	if err == nil {
		d, err = s.Store.PutWorkflow(r.Context(), d)
	}
	if err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, toWorkflow(d))
}

func (s *Server) listWorkflows(w http.ResponseWriter, r *http.Request) {
	all, err := s.Store.ListWorkflows(r.Context())
	if err != nil {
		s.error(w, err)
		return
	}
	out := WorkflowList{Workflows: make([]Workflow, 0, len(all))}
	for _, d := range all {
		out.Workflows = append(out.Workflows, toWorkflow(d))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	var req CreateExecutionRequest
	if !s.decode(w, r, &req) {
		return
	}
	d, err := s.Store.GetWorkflow(r.Context(), r.PathValue("id"))
	if err != nil {
		s.error(w, err)
		return
	}
	if current, err := s.Store.IsCurrentWorkflow(r.Context(), d.ID); err != nil {
		s.error(w, err)
		return
	} else if !current {
		s.fail(w, http.StatusConflict, "conflict", "that version of the workflow has been replaced")
		return
	}
	active, err := s.Store.ActiveRuns(r.Context())
	if err != nil {
		s.error(w, err)
		return
	}
	if len(active) >= maxQueued {
		s.fail(w, http.StatusTooManyRequests, "queue_full", "too many workflows are running")
		return
	}
	run, steps, err := workflow.Start(r.Context(), s.Store, d, req.Input)
	if err == nil {
		err = s.Store.CreateRun(r.Context(), run, steps)
	}
	if err != nil {
		s.error(w, err)
		return
	}
	s.Workflows.Wake()
	s.respond(w, http.StatusAccepted, toRun(run, d.Name))
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.Store.ListRuns(r.Context(), recentLimit)
	if err != nil {
		s.error(w, err)
		return
	}
	out := WorkflowRunList{Runs: make([]WorkflowRun, 0, len(runs))}
	names := make(map[string]string)
	for _, run := range runs {
		if names[run.WorkflowID] == "" {
			d, err := s.Store.GetWorkflow(r.Context(), run.WorkflowID)
			if err != nil {
				s.error(w, err)
				return
			}
			names[run.WorkflowID] = d.Name
		}
		out.Runs = append(out.Runs, toRun(run, names[run.WorkflowID]))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) writeRun(w http.ResponseWriter, r *http.Request, id string) {
	run, steps, err := s.Store.GetRun(r.Context(), id)
	if err != nil {
		s.error(w, err)
		return
	}
	d, err := s.Store.GetWorkflow(r.Context(), run.WorkflowID)
	if err != nil {
		s.error(w, err)
		return
	}
	out := toRun(run, d.Name)
	for _, st := range steps {
		step := WorkflowStep{
			ID: st.ID, Type: string(st.Type), State: string(st.State),
			ExecutionID: st.ExecutionID, Prompt: st.Prompt, Output: st.Output,
		}
		if st.State == workflow.StepRunning {
			x, err := s.Store.GetExecution(r.Context(), st.ExecutionID)
			if err != nil {
				s.error(w, err)
				return
			}
			step.ExecutionState = string(x.State)
		}
		out.Steps = append(out.Steps, step)
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	s.writeRun(w, r, r.PathValue("id"))
}

func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	executionID, err := s.Store.CancelRun(r.Context(), id)
	if err != nil {
		s.error(w, err)
		return
	}
	if executionID != "" {
		// Already cancelled in the store; this stops work in progress, even if
		// the client has gone.
		if _, err := s.Scheduler.Cancel(context.WithoutCancel(r.Context()), executionID); err != nil {
			s.Log.Debug("cancel workflow step", "execution_id", executionID, "error", err)
		}
	}
	s.writeRun(w, r, id)
}

func (s *Server) decideRun(w http.ResponseWriter, r *http.Request) {
	var req StepDecisionRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Decision != "approve" && req.Decision != "deny" {
		s.fail(w, http.StatusBadRequest, "invalid_request", `decision must be "approve" or "deny"`)
		return
	}
	id := r.PathValue("id")
	if err := workflow.Decide(r.Context(), s.Store, id, req.Step, req.Decision == "approve"); err != nil {
		s.error(w, err)
		return
	}
	s.Workflows.Wake()
	s.writeRun(w, r, id)
}
func (s *Server) removeWorkflow(w http.ResponseWriter, r *http.Request) {
	if err := s.Store.RemoveWorkflow(r.Context(), r.PathValue("id")); err != nil {
		s.error(w, err)
		return
	}
	s.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}
