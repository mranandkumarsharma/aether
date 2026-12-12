package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"aether/internal/api"
)

func addWorkflow(ctx context.Context, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var req api.PutWorkflowRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var d api.Workflow
	if err := c.do(ctx, http.MethodPut, "/v1/workflows", req, &d); err != nil {
		return err
	}
	fmt.Printf("%s version %d\n", printable(d.Name), d.Version)
	return nil
}

func decideStep(ctx context.Context, runID, step, decision string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var run api.WorkflowRun
	path := "/v1/workflow-runs/" + url.PathEscape(runID) + "/decision"
	return c.do(ctx, http.MethodPost, path, api.StepDecisionRequest{Step: step, Decision: decision}, &run)
}

func runWorkflow(ctx context.Context, name, input string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.WorkflowList
	if err := c.do(ctx, http.MethodGet, "/v1/workflows", nil, &list); err != nil {
		return err
	}
	var workflowID string
	for _, d := range list.Workflows {
		if d.Name == name {
			workflowID = d.ID
		}
	}
	if workflowID == "" {
		return fmt.Errorf("no workflow named %q", name)
	}
	var run api.WorkflowRun
	path := "/v1/workflows/" + url.PathEscape(workflowID) + "/runs"
	if err := c.do(ctx, http.MethodPost, path, api.CreateExecutionRequest{Input: input}, &run); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "run", run.ID)

	var terminal *bufio.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		terminal = bufio.NewReader(os.Stdin)
	}
	path = "/v1/workflow-runs/" + url.PathEscape(run.ID)
	// A step in a loop has a record for each pass, so records are told apart by
	// position.
	reported := make(map[int]bool)
	for {
		if err := c.do(ctx, http.MethodGet, path, nil, &run); err != nil {
			return err
		}
		var last string
		for _, step := range run.Steps {
			switch {
			case step.State == "DONE" || step.State == "FAILED":
				if step.Type == "agent" && step.State == "DONE" {
					last = step.Output
				}
				if !reported[step.Position] {
					reported[step.Position] = true
					fmt.Fprintln(os.Stderr, strings.ToLower(step.State)+":", printable(where(step)))
				}
			case step.State == "SLEEPING":
				if !reported[step.Position] {
					reported[step.Position] = true
					if step.WakeAt != nil {
						fmt.Fprintf(os.Stderr, "sleeping until %s: %s\n", step.WakeAt.Local().Format("Mon 15:04:05"), printable(where(step)))
					}
				}
			case step.ExecutionState == "WAITING_FOR_APPROVAL":
				if err := c.askApproval(ctx, step.ExecutionID, terminal); err != nil {
					return err
				}
			case step.ExecutionState == "RECOVERY_REQUIRED":
				return fmt.Errorf("step %s needs you to check what happened: aether execution inspect %s", step.ID, step.ExecutionID)
			case step.State == "WAITING_FOR_APPROVAL":
				if err := c.askStep(ctx, run.ID, step, terminal); err != nil {
					return err
				}
			}
		}
		switch run.State {
		case "COMPLETED":
			fmt.Println(printable(last))
			return nil
		case "FAILED", "CANCELLED":
			return fmt.Errorf("run %s: %s %s", run.ID, run.State, run.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopped waiting; run %s was not cancelled", run.ID)
		case <-time.After(pollInterval):
		}
	}
}

// where names a step record, with its place if it is inside another step.
func where(step api.WorkflowStep) string {
	if step.Block == "" {
		return step.ID
	}
	return step.ID + " (" + step.Block + ")"
}

// exportWorkflow prints a workflow as the JSON that `workflow add` reads. Its
// timers are printed switched off, since a file should not start work by itself.
func exportWorkflow(ctx context.Context, name string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.WorkflowList
	if err := c.do(ctx, http.MethodGet, "/v1/workflows", nil, &list); err != nil {
		return err
	}
	for _, d := range list.Workflows {
		if d.Name != name {
			continue
		}
		req := api.PutWorkflowRequest{Name: d.Name, Params: d.Params, Limits: d.Limits, Steps: d.Steps}
		for _, t := range d.Triggers {
			t.Enabled = false
			req.Triggers = append(req.Triggers, t)
		}
		out, err := json.MarshalIndent(req, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(out))
		return nil
	}
	return fmt.Errorf("no workflow named %q", name)
}

// showTimers prints the timers of a workflow, when each fires next, and what
// each did lately.
func showTimers(ctx context.Context, name string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.WorkflowList
	if err := c.do(ctx, http.MethodGet, "/v1/workflows", nil, &list); err != nil {
		return err
	}
	for _, d := range list.Workflows {
		if d.Name != name {
			continue
		}
		var timers api.WorkflowTimerList
		if err := c.do(ctx, http.MethodGet, "/v1/workflows/"+url.PathEscape(d.ID)+"/timers", nil, &timers); err != nil {
			return err
		}
		if len(timers.Timers) == 0 {
			fmt.Println("no timers")
		}
		for _, t := range timers.Timers {
			state := "off"
			switch {
			case t.Enabled && t.NextAt != nil:
				state = "next " + t.NextAt.Local().Format("2006-01-02 15:04")
			case t.Enabled:
				state = "on, not yet seen running"
			}
			fmt.Printf("%s (%s)\n", printable(t.ID), state)
			for _, e := range t.Events {
				line := "  " + e.At.Local().Format("2006-01-02 15:04") + "  " + e.Outcome
				if e.RunID != "" {
					line += "  " + printable(e.RunID)
				}
				if e.Detail != "" {
					line += "  " + printable(e.Detail)
				}
				fmt.Println(line)
			}
		}
		return nil
	}
	return fmt.Errorf("no workflow named %q", name)
}

// listWorkflows prints each workflow with its timers.
func listWorkflows(ctx context.Context) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.WorkflowList
	if err := c.do(ctx, http.MethodGet, "/v1/workflows", nil, &list); err != nil {
		return err
	}
	for _, d := range list.Workflows {
		fmt.Printf("%s  version %d  %d steps\n", printable(d.Name), d.Version, len(d.Steps))
		for _, t := range d.Triggers {
			state := "off"
			if t.Enabled {
				state = "on"
			}
			when := "every " + printable(t.Every)
			if t.Cron != "" {
				when = "at " + printable(t.Cron)
				if t.Zone != "" {
					when += " " + printable(t.Zone)
				}
			}
			fmt.Printf("  %s %s %s (%s)\n", printable(t.ID), printable(t.Type), when, state)
		}
	}
	return nil
}

// listNodes prints the kinds of step a workflow may use.
func listNodes(ctx context.Context) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var list api.WorkflowNodeList
	if err := c.do(ctx, http.MethodGet, "/v1/workflow-nodes", nil, &list); err != nil {
		return err
	}
	for _, n := range list.Nodes {
		fmt.Printf("%-13s %-9s %s\n", printable(n.Type), printable(n.Category), printable(n.Description))
	}
	return nil
}

func (c *client) askStep(ctx context.Context, runID string, step api.WorkflowStep, input *bufio.Reader) error {
	fmt.Fprintf(os.Stderr, "\n--- step %s wants approval ---\n%s\n---\n", printable(step.ID), printable(step.Prompt))
	decision := ""
	if input != nil {
		decision = ask(ctx, input, "Continue? [y/n] ")
	}
	if decision == "" {
		return fmt.Errorf("left waiting. Decide with: aether workflow approve %s %s (or deny)", runID, step.ID)
	}
	var run api.WorkflowRun
	return c.do(ctx, http.MethodPost, "/v1/workflow-runs/"+url.PathEscape(runID)+"/decision",
		api.StepDecisionRequest{Step: step.ID, Decision: decision}, &run)
}
