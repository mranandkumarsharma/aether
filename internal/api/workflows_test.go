package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func decodeAs[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var out T
	if rec.Code != status {
		t.Fatalf("status = %d %s, want %d", rec.Code, rec.Body, status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWorkflowDecisionAndCancel(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	// The test advances runs itself, in place of the daemon's loop.
	runner := workflow.NewRunner(s.Store, s.Engine.(*execution.Engine), func() {}, s.Log)
	tick := func() {
		t.Helper()
		if err := runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"f","steps":[{"id":"ask","type":"approval","message":"Go on with {{input}}?"},
		 {"id":"do","type":"agent","agent":"e","input":"{{input}}"}]}`), http.StatusOK)
	if all := decodeAs[WorkflowList](t, call(h, "GET", "/v1/workflows", "secret", ""), http.StatusOK); len(all.Workflows) != 1 {
		t.Fatalf("workflows = %+v", all)
	}

	start := func() *httptest.ResponseRecorder {
		return call(h, "POST", "/v1/workflows/"+flow.ID+"/runs", "secret", `{"input":"it"}`)
	}
	run := decodeAs[WorkflowRun](t, start(), http.StatusAccepted)
	path := "/v1/workflow-runs/" + run.ID
	tick()
	get := func() WorkflowRun { return decodeAs[WorkflowRun](t, call(h, "GET", path, "secret", ""), http.StatusOK) }
	if got := get(); got.State != "WAITING_FOR_APPROVAL" || got.Steps[0].Prompt != "Go on with it?" {
		t.Fatalf("run = %+v", got)
	}

	for body, status := range map[string]int{
		`{"step":"ask","decision":"yes"}`:    http.StatusBadRequest,
		`{"step":"do","decision":"approve"}`: http.StatusConflict, // Not the step being asked about.
	} {
		if rec := call(h, "POST", path+"/decision", "secret", body); rec.Code != status {
			t.Errorf("%s = %d %s", body, rec.Code, rec.Body)
		}
	}
	decodeAs[WorkflowRun](t, call(h, "POST", path+"/decision", "secret", `{"step":"ask","decision":"approve"}`), http.StatusOK)
	tick()
	running := get()
	step := running.Steps[1]
	if step.State != "RUNNING" || step.ExecutionState != "QUEUED" {
		t.Fatalf("agent step = %+v", step)
	}

	cancelled := decodeAs[WorkflowRun](t, call(h, "POST", path+"/cancel", "secret", ""), http.StatusOK)
	x := decodeAs[Execution](t, call(h, "GET", "/v1/executions/"+step.ExecutionID, "secret", ""), http.StatusOK)
	if cancelled.State != "CANCELLED" || x.State != "CANCELLED" {
		t.Fatalf("run %s, its execution %s", cancelled.State, x.State)
	}
	list := decodeAs[WorkflowRunList](t, call(h, "GET", "/v1/workflow-runs", "secret", ""), http.StatusOK)
	if len(list.Runs) != 1 || list.Runs[0].Name != "f" {
		t.Fatalf("runs = %+v", list)
	}

	// A replaced version of a workflow cannot be started.
	decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"f","steps":[{"id":"ask","type":"approval","message":"Changed?"}]}`), http.StatusOK)
	if rec := start(); rec.Code != http.StatusConflict {
		t.Errorf("started a replaced version: %d %s", rec.Code, rec.Body)
	}
	for _, missing := range []string{"/v1/workflow-runs/none", "/v1/workflows/none/runs"} {
		method := "GET"
		if missing == "/v1/workflows/none/runs" {
			method = "POST"
		}
		if rec := call(h, method, missing, "secret", `{"input":"x"}`); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", missing, rec.Code)
		}
	}
}
