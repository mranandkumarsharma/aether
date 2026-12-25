package api

import (
	"aether/internal/audit"
	"aether/internal/ui"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"aether/internal/accounts"
	"aether/internal/execution"
	"aether/internal/workflow"
)

type Workflow struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Version int             `json:"version"`
	Steps   []workflow.Step `json:"steps"`
	// Params are the variables a workflow step that runs this one may give.
	Params []string        `json:"params"`
	Limits workflow.Limits `json:"limits"`
	// Triggers start the workflow by itself, such as a timer.
	Triggers  []workflow.Trigger `json:"triggers"`
	CreatedAt time.Time          `json:"created_at"`
}

type WorkflowList struct {
	Workflows []Workflow `json:"workflows"`
}

type PutWorkflowRequest struct {
	Name string `json:"name"`
	// Params are variables that a workflow step may give when it runs this one.
	Params []string `json:"params,omitempty"`
	// Limits stop a run that goes on too long or uses too many tokens.
	Limits   workflow.Limits    `json:"limits"`
	Steps    []workflow.Step    `json:"steps"`
	Triggers []workflow.Trigger `json:"triggers,omitempty"`
}

// WorkflowStep is one pass of a step through a run. A step inside a loop has a
// pass for each time round.
type WorkflowStep struct {
	// Position numbers the passes of a run in the order they began.
	Position    int    `json:"position"`
	ID          string `json:"id"`
	Type        string `json:"type"`
	State       string `json:"state"`
	ExecutionID string `json:"execution_id,omitempty"`
	// Block says where in the definition the pass was, such as "files[2] › then".
	Block string `json:"block,omitempty"`
	Error string `json:"error,omitempty"`
	// WakeAt is when a sleeping step resumes.
	WakeAt *time.Time `json:"wake_at,omitempty"`
	// StartedAt and FinishedAt time the step; absent when not known yet.
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// ExecutionState shows when an agent step is waiting for a person.
	ExecutionState string `json:"execution_state,omitempty"`
	Prompt         string `json:"prompt,omitempty"`
	Output         string `json:"output,omitempty"`
	// Options are the answers an ask step accepts; none means any text.
	Options []string `json:"options,omitempty"`
	// ChildRunID is the run a workflow step started, and ChildState its state
	// while it is going.
	ChildRunID string `json:"child_run_id,omitempty"`
	ChildState string `json:"child_state,omitempty"`
}

type WorkflowRun struct {
	// Queued says the run waits for an earlier run of its one-at-a-time
	// workflow to finish; it is given only when one run is asked for.
	Queued     bool   `json:"queued,omitempty"`
	ID         string `json:"id"`
	WorkflowID string `json:"workflow_id"`
	Name       string `json:"name"`
	State      string `json:"state"`
	// Needs says what holds a run that is going until a person acts:
	// WAITING_FOR_APPROVAL or RECOVERY_REQUIRED, in one of its steps' runs.
	Needs     string    `json:"needs,omitempty"`
	Input     string    `json:"input"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Trigger names the trigger that started the run; absent when started by hand.
	Trigger string `json:"trigger,omitempty"`
	// Version is the version of the workflow the run follows.
	Version int `json:"version,omitempty"`
	// TriggerSpec is that trigger as the run's version defines it.
	TriggerSpec *workflow.Trigger `json:"trigger_spec,omitempty"`
	// ParentRunID is the run whose workflow step started this one.
	ParentRunID string         `json:"parent_run_id,omitempty"`
	Steps       []WorkflowStep `json:"steps,omitempty"`
	// Variables holds what the run has set, as JSON text, shortened.
	Variables map[string]string `json:"variables,omitempty"`
}

// WorkflowNode describes a kind of step, for building workflows.
type WorkflowNode struct {
	Type        string `json:"type"`
	Category    string `json:"category"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type WorkflowNodeList struct {
	Nodes []WorkflowNode `json:"nodes"`
}

type WorkflowRunList struct {
	Runs []WorkflowRun `json:"runs"`
}

// TryStepRequest asks to try one agent or tool step alone, with made-up values
// for what its text refers to.
type TryStepRequest struct {
	Step   workflow.Step   `json:"step"`
	Sample workflow.Sample `json:"sample"`
}

// WorkflowTimer is a timer of a workflow with what it has done lately.
type WorkflowTimer struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// URL and SecretAt are a webhook's address, and when its secret was made.
	URL      string     `json:"url,omitempty"`
	SecretAt *time.Time `json:"secret_at,omitempty"`
	Folder   string     `json:"folder,omitempty"`
	Pattern  string     `json:"pattern,omitempty"`
	From     string     `json:"from,omitempty"`
	Subject  string     `json:"subject,omitempty"`
	Every    string     `json:"every,omitempty"`
	Cron     string     `json:"cron,omitempty"`
	Zone     string     `json:"zone,omitempty"`
	Enabled  bool       `json:"enabled"`
	// NextAt is when it fires next, once it has been seen running.
	NextAt *time.Time `json:"next_at,omitempty"`
	// Events are the latest times it came due, the newest first.
	Events []TimerEvent `json:"events"`
}

// TimerEvent is one time a timer came due: it started a run (STARTED), waited
// because the last run was still going (SKIPPED), or could not start one
// (FAILED).
type TimerEvent struct {
	At      time.Time `json:"at"`
	Outcome string    `json:"outcome"`
	RunID   string    `json:"run_id,omitempty"`
	Detail  string    `json:"detail,omitempty"`
}

type WorkflowTimerList struct {
	Timers []WorkflowTimer `json:"timers"`
}

// timerEvents is how many events of each timer are shown.
const timerEvents = 20

// StepDecisionRequest answers an approval step, named so that the answer
// cannot apply to a different question.
type StepDecisionRequest struct {
	Step     string `json:"step"`
	Decision string `json:"decision"`
}

// StepAnswerRequest answers an ask step, named so that the answer cannot apply
// to a different question.
type StepAnswerRequest struct {
	Step   string `json:"step"`
	Answer string `json:"answer"`
}

// workflowStore is what the workflow endpoints need, beyond what running one
// already requires.
type workflowStore interface {
	workflow.Store
	workflow.Agents
	PutWorkflow(ctx context.Context, d workflow.Definition) (workflow.Definition, error)
	ListWorkflows(ctx context.Context) ([]workflow.Definition, error)
	WorkflowVersions(ctx context.Context, name string) ([]workflow.Definition, error)
	IsCurrentWorkflow(ctx context.Context, id string) (bool, error)
	RemoveWorkflow(ctx context.Context, id string) error
	CreateRun(ctx context.Context, run workflow.Run) error
	ListRuns(ctx context.Context, limit int) ([]workflow.Run, error)
	ListRunsOf(ctx context.Context, workflowName string, limit int) ([]workflow.Run, error)
	SearchRuns(ctx context.Context, q string, limit int) ([]workflow.Run, error)
	HeldRuns(ctx context.Context) (map[string]string, error)
	ListExecutions(ctx context.Context, states ...execution.State) ([]execution.Execution, error)
	WorkflowNames(ctx context.Context, ids []string) (map[string]string, error)
	HookSecret(ctx context.Context, key string) (string, time.Time, bool, error)
	SetHookSecret(ctx context.Context, key, hash string, at time.Time) error
}

// workflowAPI serves workflow definitions and their runs.
type workflowAPI struct {
	replier
	store     workflowStore
	scheduler Scheduler
	// runner is woken when a run can advance.
	runner interface{ Wake() }
	engine Engine
	// address is where the daemon takes calls, for webhook URLs; account is
	// whose data this is, empty for the owner, and part of those URLs.
	address string
	account string
	// grantsOf gives what an account's agents may reach.
	grantsOf func(ctx context.Context, user string) (accounts.Grants, error)
	// note records what people do; holder is the account whose data this is,
	// as a session would say; known says whether an account may answer.
	note   func(*http.Request, audit.Event)
	holder func(ctx context.Context) (ui.Session, error)
	known  func(ctx context.Context, name string) error
	// publicURL, when set, is the address in webhook URLs; reachable says
	// whether a call named an address of this daemon.
	publicURL string
	reachable func(host string) bool
}

func (h *workflowAPI) routes() []route {
	return []route{
		{"GET /v1/workflow-nodes", h.nodes, true},
		{"PUT /v1/workflows", h.put, false},
		{"GET /v1/workflows", h.list, true},
		{"GET /v1/workflows/{id}/timers", h.timers, true},
		{"GET /v1/workflows/{id}/versions", h.versions, true},
		{"DELETE /v1/workflows/{id}", h.remove, false},
		{"POST /v1/workflows/{id}/runs", h.startRun, true},
		{"POST /v1/workflow-test", h.tryStep, true},
		{"GET /v1/workflow-runs", h.listRuns, true},
		{"GET /v1/workflow-runs/{id}", h.getRun, true},
		{"POST /v1/workflow-runs/{id}/cancel", h.cancelRun, true},
		{"POST /v1/workflow-runs/{id}/retry", h.retryRun, true},
		{"POST /v1/workflow-runs/{id}/decision", h.decideRun, true},
		{"POST /v1/workflow-runs/{id}/answer", h.answerRun, true},
		{"POST /v1/workflows/{id}/hooks/{trigger}/secret", h.newHookSecret, false},
	}
}

func toWorkflow(d workflow.Definition) Workflow {
	return Workflow{ID: d.ID, Name: d.Name, Version: d.Version, Steps: d.Steps, Params: append([]string{}, d.Params...), Limits: d.Limits, Triggers: append([]workflow.Trigger{}, d.Triggers...), CreatedAt: d.CreatedAt}
}

// toRun describes a run of the definition d, which is nil when the workflow is
// gone.
func toRun(r workflow.Run, d *workflow.Definition) WorkflowRun {
	out := WorkflowRun{
		ID: r.ID, WorkflowID: r.WorkflowID, Name: "removed", State: string(r.State), Input: r.Input,
		Error: r.Error, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Trigger: r.TriggerID, ParentRunID: r.ParentRunID,
	}
	if d != nil {
		out.Name, _, _ = strings.Cut(d.Name, "~")
		out.Version = d.Version
		for _, t := range d.Triggers {
			if t.ID == r.TriggerID {
				out.TriggerSpec = &t
			}
		}
	}
	return out
}

func (h *workflowAPI) nodes(w http.ResponseWriter, _ *http.Request) {
	out := WorkflowNodeList{Nodes: []WorkflowNode{}}
	for _, k := range workflow.Kinds() {
		out.Nodes = append(out.Nodes, WorkflowNode{
			Type: string(k.Type), Category: string(k.Category), Name: k.Name, Description: k.Description,
		})
	}
	h.respond(w, http.StatusOK, out)
}

func (h *workflowAPI) put(w http.ResponseWriter, r *http.Request) {
	var req PutWorkflowRequest
	if !h.decode(w, r, &req) {
		return
	}
	// A folder may be written from the home folder, as ~/Downloads.
	for i := range req.Triggers {
		if req.Triggers[i].Folder != "" {
			req.Triggers[i].Folder = expandHome(req.Triggers[i].Folder)
		}
	}
	// What a member's workflows may watch is the member's, whoever saves them.
	holder, err := h.holder(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	if err := h.memberMayTrigger(r.Context(), holder, req.Triggers); err != nil {
		h.fail(w, http.StatusForbidden, "forbidden", err.Error())
		return
	}
	d, err := workflow.NewWithParams(req.Name, req.Params, req.Steps, req.Triggers...)
	if err == nil {
		d, err = d.WithLimits(req.Limits)
	}
	if err == nil {
		for _, name := range workflow.Approvers(d) {
			if h.known(r.Context(), name) != nil {
				err = fmt.Errorf("%w: no account named %q can answer here", workflow.ErrInvalid, name)
				break
			}
		}
	}
	if err == nil {
		err = workflow.CheckAgents(r.Context(), h.store, d)
	}
	if err == nil {
		err = workflow.CheckWorkflows(r.Context(), h.store, d)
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

// tryStep starts an ordinary execution for one step: the agent given the
// step's input, or one call of its tool. It has the agent's permissions and asks
// for the same approvals as in a run, and nothing about a workflow is saved.
func (h *workflowAPI) tryStep(w http.ResponseWriter, r *http.Request) {
	var req TryStepRequest
	if !h.decode(w, r, &req) {
		return
	}
	trial, err := workflow.TrialOf(r.Context(), h.store, req.Step, req.Sample)
	if err != nil {
		h.error(w, err)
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
	var x execution.Execution
	if trial.Tool != "" {
		x, err = h.engine.CreateTool(r.Context(), trial.AgentID, trial.Tool, trial.Text)
	} else {
		x, err = h.engine.Create(r.Context(), trial.AgentID, trial.Text)
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.scheduler.Wake()
	h.respond(w, http.StatusAccepted, toExecution(x))
}

// versions lists every version of a workflow, the newest first, given any one.
func (h *workflowAPI) versions(w http.ResponseWriter, r *http.Request) {
	d, err := h.store.GetWorkflow(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	// An earlier version is stored as name~version; every version shares the name.
	name, _, _ := strings.Cut(d.Name, "~")
	all, err := h.store.WorkflowVersions(r.Context(), name)
	if err != nil {
		h.error(w, err)
		return
	}
	out := WorkflowList{Workflows: make([]Workflow, 0, len(all))}
	for _, v := range all {
		item := toWorkflow(v)
		item.Name = name
		out.Workflows = append(out.Workflows, item)
	}
	h.respond(w, http.StatusOK, out)
}

func (h *workflowAPI) timers(w http.ResponseWriter, r *http.Request) {
	d, err := h.store.GetWorkflow(r.Context(), r.PathValue("id"))
	if err != nil {
		h.error(w, err)
		return
	}
	out := WorkflowTimerList{Timers: []WorkflowTimer{}}
	for _, t := range d.Triggers {
		key := workflow.TimerKey(d.Name, t.ID)
		item := WorkflowTimer{ID: t.ID, Type: t.Type, Every: t.Every, Cron: t.Cron, Zone: t.Zone, Folder: t.Folder, Pattern: t.Pattern,
			From: t.From, Subject: t.Subject,
			Enabled: t.Enabled, Events: []TimerEvent{}}
		timer, found, err := h.store.Timer(r.Context(), key)
		if err != nil {
			h.error(w, err)
			return
		}
		if t.Type == workflow.TriggerWebhook {
			item.URL = h.hookURL(d.Name, t.ID)
			_, at, made, err := h.store.HookSecret(r.Context(), key)
			if err != nil {
				h.error(w, err)
				return
			}
			if made {
				item.SecretAt = &at
			}
		}
		if found && t.Enabled && t.Type == workflow.TriggerTimer {
			next := timer.Next
			item.NextAt = &next
		}
		events, err := h.store.TimerLog(r.Context(), key, timerEvents)
		if err != nil {
			h.error(w, err)
			return
		}
		for _, e := range events {
			item.Events = append(item.Events, TimerEvent{At: e.At, Outcome: e.Outcome, RunID: e.RunID, Detail: e.Detail})
		}
		out.Timers = append(out.Timers, item)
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
	run, err := workflow.StartRun(r.Context(), h.store, d, req.Input)
	if err == nil {
		err = h.store.CreateRun(r.Context(), run)
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.runner.Wake()
	h.respond(w, http.StatusAccepted, toRun(run, &d))
}

func (h *workflowAPI) listRuns(w http.ResponseWriter, r *http.Request) {
	limit, ok := h.listLimit(w, r, recentLimit)
	if !ok {
		return
	}
	var runs []workflow.Run
	var err error
	if r.URL.Query().Get("waiting") == "true" {
		// Every run that waits for a person, however many came after it.
		runs, err = h.store.WaitingRuns(r.Context())
	} else if name := r.URL.Query().Get("workflow"); name != "" {
		// ?workflow=NAME lists the runs of every version of one workflow.
		runs, err = h.store.ListRunsOf(r.Context(), name, limit)
	} else if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" {
		// q finds runs whose input, workflow name, or any step's text has it.
		runs, err = h.store.SearchRuns(r.Context(), q, limit)
	} else {
		runs, err = h.store.ListRuns(r.Context(), limit)
	}
	if err != nil {
		h.error(w, err)
		return
	}
	held, err := h.store.HeldRuns(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	out := WorkflowRunList{Runs: make([]WorkflowRun, 0, len(runs))}
	versions := map[string]*workflow.Definition{}
	for _, run := range runs {
		d, seen := versions[run.WorkflowID]
		if !seen {
			if got, err := h.store.GetWorkflow(r.Context(), run.WorkflowID); err == nil {
				d = &got
			} else if !errors.Is(err, workflow.ErrNotFound) {
				h.error(w, err)
				return
			}
			versions[run.WorkflowID] = d
		}
		item := toRun(run, d)
		item.Needs = held[run.ID]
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
	held, err := h.store.HeldRuns(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	out := toRun(run, &d)
	out.Needs = held[run.ID]
	if out.Queued, err = workflow.Queued(r.Context(), h.store, run); err != nil {
		h.error(w, err)
		return
	}
	for _, st := range steps {
		step := WorkflowStep{
			Position: st.Position, ID: st.ID, Type: string(st.Type), State: string(st.State),
			ExecutionID: st.ExecutionID, Prompt: st.Prompt, Output: st.Output, Block: st.Block, Error: st.Error,
			ChildRunID: st.ChildRunID,
		}
		if st.Type == workflow.StepAsk {
			if def, found := d.Step(st.ID); found {
				step.Options = def.Options
			}
		}
		// A parallel step's runs are opened one by one; it has no one state.
		if st.State == workflow.StepRunning && st.ChildRunID != "" && st.Type != workflow.StepParallel {
			child, _, err := h.store.GetRun(r.Context(), st.ChildRunID)
			if err != nil {
				h.error(w, err)
				return
			}
			step.ChildState = string(child.State)
		}
		if !st.WakeAt.IsZero() {
			wake := st.WakeAt
			step.WakeAt = &wake
		}
		if !st.StartedAt.IsZero() {
			started := st.StartedAt
			step.StartedAt = &started
		}
		if !st.FinishedAt.IsZero() {
			finished := st.FinishedAt
			step.FinishedAt = &finished
		}
		if st.State == workflow.StepRunning && st.ExecutionID != "" {
			x, err := h.store.GetExecution(r.Context(), st.ExecutionID)
			if err != nil {
				h.error(w, err)
				return
			}
			step.ExecutionState = string(x.State)
		}
		out.Steps = append(out.Steps, step)
	}
	for name, value := range run.Engine.Vars {
		if out.Variables == nil {
			out.Variables = map[string]string{}
		}
		out.Variables[name] = clip(string(value), variableDisplay)
	}
	h.respond(w, http.StatusOK, out)
}

// writeAnswered answers whoever answered a step: with the run, for its own
// account or an admin, and for someone a step only named, with no more than
// that it was taken.
func (h *workflowAPI) writeAnswered(w http.ResponseWriter, r *http.Request, id string) {
	if who := callerOf(r); who.User == h.accountName() || who.Admin {
		h.writeRun(w, r, id)
		return
	}
	run, _, err := h.store.GetRun(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, WorkflowRun{ID: run.ID, State: string(run.State), CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt})
}

func (h *workflowAPI) getRun(w http.ResponseWriter, r *http.Request) {
	h.writeRun(w, r, r.PathValue("id"))
}

func (h *workflowAPI) cancelRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	executionIDs, err := h.store.CancelRun(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	// Already cancelled in the store; this stops work in progress, even if the
	// client has gone.
	for _, executionID := range executionIDs {
		if _, err := h.scheduler.Cancel(context.WithoutCancel(r.Context()), executionID); err != nil {
			h.log.Debug("cancel workflow step", "execution_id", executionID, "error", err)
		}
	}
	h.writeRun(w, r, id)
}

// retryRun continues a failed run from the step it failed at.
func (h *workflowAPI) retryRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := workflow.RunAgain(r.Context(), h.store, id); err != nil {
		h.error(w, err)
		return
	}
	h.runner.Wake()
	h.writeRun(w, r, id)
}

func (h *workflowAPI) answerRun(w http.ResponseWriter, r *http.Request) {
	var req StepAnswerRequest
	if !h.decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if !h.mayAnswer(w, r, id, req.Step) {
		return
	}
	if err := workflow.Answer(r.Context(), h.store, id, req.Step, req.Answer); err != nil {
		h.error(w, err)
		return
	}
	h.answered(r, id, req.Step, audit.Answered, req.Answer)
	h.runner.Wake()
	h.writeAnswered(w, r, id)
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
	if !h.mayAnswer(w, r, id, req.Step) {
		return
	}
	if err := workflow.Decide(r.Context(), h.store, id, req.Step, req.Decision == "approve"); err != nil {
		h.error(w, err)
		return
	}
	action := audit.Denied
	if req.Decision == "approve" {
		action = audit.Approved
	}
	h.answered(r, id, req.Step, action, "")
	h.runner.Wake()
	h.writeAnswered(w, r, id)
}

func (h *workflowAPI) remove(w http.ResponseWriter, r *http.Request) {
	if err := h.store.RemoveWorkflow(r.Context(), r.PathValue("id")); err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}

// variableDisplay is how much of a variable a run shows.
const variableDisplay = 2000

// clip is the start of s, cut between characters.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// mayAnswer refuses, with a reply, a caller who may not answer a run's step.
// A step that names a person is theirs to answer, and the run's own account's;
// one that names no one is the account's, or any admin's.
func (h *workflowAPI) mayAnswer(w http.ResponseWriter, r *http.Request, runID, stepID string) bool {
	approver, err := workflow.ApproverOf(r.Context(), h.store, runID, stepID)
	if err != nil {
		h.error(w, err)
		return false
	}
	if !MayAnswer(callerOf(r), h.accountName(), approver) {
		who := "this account or an admin"
		if approver != "" {
			who = approver + " or this account"
		}
		h.fail(w, http.StatusForbidden, "forbidden", "only "+who+" may answer this step")
		return false
	}
	return true
}

// MayAnswer says whether who may answer a step of a run of account, which
// names approver, or no one.
func MayAnswer(who ui.Session, account, approver string) bool {
	switch {
	case who.User == "":
		return false
	case who.User == account:
		return true
	case approver != "":
		return who.User == approver
	}
	return who.Admin
}

func (h *workflowAPI) accountName() string {
	if h.account == "" {
		return accounts.Owner
	}
	return h.account
}

// answered records who answered a run's step, in the account the run is in.
func (h *workflowAPI) answered(r *http.Request, runID, stepID, action, answer string) {
	if h.note == nil {
		return
	}
	detail := "workflow run " + runID + ", step " + stepID
	if answer != "" {
		detail += ": " + clip(answer, 80)
	}
	h.note(r, audit.Event{Account: h.accountName(), Actor: callerOf(r).User, Action: action, Detail: detail})
}
