package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestNestedWorkflowsAndNodeKinds(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)

	nodes := decodeAs[WorkflowNodeList](t, call(h, "GET", "/v1/workflow-nodes", "secret", ""), http.StatusOK)
	categories := map[string]bool{}
	for _, n := range nodes.Nodes {
		categories[n.Category] = true
		if n.Name == "" || n.Description == "" {
			t.Errorf("node %+v is not described", n)
		}
	}
	if len(nodes.Nodes) < 10 || !categories["action"] || !categories["control"] || !categories["blocking"] {
		t.Fatalf("nodes = %+v", nodes)
	}
	// A browser may read them, so that the builder can offer them.
	if rec := browse(h, "GET", "/v1/workflow-nodes", signedIn(t, h), "", nil); rec.Code != http.StatusOK {
		t.Fatalf("a dashboard session could not list nodes: %d", rec.Code)
	}

	good := `{"name":"nested","steps":[
	  {"id":"v","type":"set_variable","name":"who","value":"{{input}}"},
	  {"id":"each","type":"for_each","items":"a\nb","format":"lines","body":[
	    {"id":"pick","type":"if_else","condition":{"any":[{"left":"{{vars.item}}","op":"equals","right":"a"}]},
	     "then":[{"id":"say","type":"agent","agent":"e","input":"{{vars.item}} for {{vars.who}}"}]}],
	   "on_error":[{"id":"nap","type":"sleep_for","duration":"1m"}]}]}`
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret", good), http.StatusOK)
	if got := flow.Steps[1].Body[0].Then[0].ID; got != "say" || flow.Steps[1].OnError[0].Duration != "1m" {
		t.Fatalf("nested steps came back as %+v", flow.Steps)
	}
	run := decodeAs[WorkflowRun](t, call(h, "POST", "/v1/workflows/"+flow.ID+"/runs", "secret", `{"input":"Ann"}`), http.StatusAccepted)
	runner := workflow.NewRunner(s.Store, s.Engine.(*execution.Engine), func() {}, s.Log)
	for range 3 {
		if err := runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := decodeAs[WorkflowRun](t, call(h, "GET", "/v1/workflow-runs/"+run.ID, "secret", ""), http.StatusOK)
	if got.Variables["who"] != `"Ann"` || len(got.Steps) != 1 || got.Steps[0].Block != "each[1] › pick then" || got.Steps[0].Position != 0 {
		t.Fatalf("run = %+v", got)
	}

	// What is wrong is said.
	for body, want := range map[string]string{
		`{"name":"a","steps":[{"id":"x","type":"if_else","then":[{"id":"y","type":"stop"}]}]}`:                                                            "condition",
		`{"name":"a","steps":[{"id":"x","type":"agent","agent":"e","input":"{{vars.nope}}"}]}`:                                                            "nope",
		`{"name":"a","steps":[{"id":"x","type":"sleep_for","duration":"1s","agent":"e"}]}`:                                                                "does not use agent",
		`{"name":"a","steps":[{"id":"x","type":"agent","agent":"ghost","input":"hi"}]}`:                                                                   "ghost",
		`{"name":"a","steps":[{"id":"x","type":"while","condition":{"all":[{"left":"a","op":"equals","right":"a"}]},"body":[{"id":"y","type":"stop"}]}]}`: "max_iterations",
	} {
		rec := call(h, "PUT", "/v1/workflows", "secret", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s, want it to mention %q", body, rec.Code, rec.Body, want)
		}
	}
}

func TestWorkflowStepRunsAnotherWorkflow(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	runner := workflow.NewRunner(s.Store, s.Engine.(*execution.Engine), func() {}, s.Log)
	tick := func() {
		t.Helper()
		if err := runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// The workflow a step names must exist when it is saved.
	rec := call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"outer","steps":[{"id":"in","type":"workflow","workflow":"inner","input":"{{input}}"}]}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "inner") {
		t.Fatalf("saved a step for a missing workflow: %d %s", rec.Code, rec.Body)
	}
	decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"inner","steps":[{"id":"ask","type":"approval","message":"{{input}}?"}]}`), http.StatusOK)
	outer := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"outer","steps":[{"id":"in","type":"workflow","workflow":"inner","input":"{{input}}"}]}`), http.StatusOK)
	run := decodeAs[WorkflowRun](t, call(h, "POST", "/v1/workflows/"+outer.ID+"/runs", "secret", `{"input":"go"}`), http.StatusAccepted)
	tick()
	tick()
	path := "/v1/workflow-runs/" + run.ID
	got := decodeAs[WorkflowRun](t, call(h, "GET", path, "secret", ""), http.StatusOK)
	if len(got.Steps) != 1 || got.Steps[0].ChildRunID == "" || got.Steps[0].ChildState != "WAITING_FOR_APPROVAL" {
		t.Fatalf("run = %+v", got)
	}
	child := decodeAs[WorkflowRun](t, call(h, "GET", "/v1/workflow-runs/"+got.Steps[0].ChildRunID, "secret", ""), http.StatusOK)
	if child.ParentRunID != run.ID || child.Steps[0].Prompt != "go?" {
		t.Fatalf("child = %+v", child)
	}

	// Cancelling the outer run cancels the inner one.
	decodeAs[WorkflowRun](t, call(h, "POST", path+"/cancel", "secret", ""), http.StatusOK)
	child = decodeAs[WorkflowRun](t, call(h, "GET", "/v1/workflow-runs/"+child.ID, "secret", ""), http.StatusOK)
	if child.State != "CANCELLED" {
		t.Fatalf("the inner run is %s", child.State)
	}
}

func TestOneStepCanBeTriedAlone(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	work := t.TempDir()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	call(h, "POST", "/v1/agents", "secret", `{"name":"reader","model":"fake:echo","tools":["read_file"],"allowed_paths":["`+work+`"]}`)

	x := decodeAs[Execution](t, call(h, "POST", "/v1/workflow-test", "secret",
		`{"step":{"id":"a","type":"agent","agent":"e","input":"say {{input}} and {{steps.x.output}}"},
		  "sample":{"input":"hi","outputs":{"x":"ex"}}}`), http.StatusAccepted)
	if x.Input != "say hi and ex" || x.State != "QUEUED" {
		t.Fatalf("agent step trial = %+v", x)
	}
	// A tool step is one call of the tool with no model, in the agent's own folders.
	x = decodeAs[Execution](t, call(h, "POST", "/v1/workflow-test", "secret",
		`{"step":{"id":"r","type":"tool","agent":"reader","tool":"read_file","arguments":{"path":"{{vars.file}}"}},
		  "sample":{"vars":{"file":"`+work+`/a.txt"}}}`), http.StatusAccepted)
	if x.State != "QUEUED" || !strings.Contains(x.Input, "read_file") {
		t.Fatalf("tool step trial = %+v", x)
	}

	for body, want := range map[string]string{
		`{"step":{"id":"a","type":"agent","agent":"e","input":"{{vars.nope}}"},"sample":{}}`:          "nope",
		`{"step":{"id":"a","type":"agent","agent":"ghost","input":"hi"},"sample":{}}`:                 "ghost",
		`{"step":{"id":"a","type":"sleep_for","duration":"1m"},"sample":{}}`:                          "only an agent or tool",
		`{"step":{"id":"a","type":"tool","agent":"e","tool":"read_file","arguments":{}},"sample":{}}`: "no tool",
	} {
		rec := call(h, "POST", "/v1/workflow-test", "secret", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s, want it to mention %q", body, rec.Code, rec.Body, want)
		}
	}
	// Nothing about a workflow was saved.
	if all := decodeAs[WorkflowList](t, call(h, "GET", "/v1/workflows", "secret", ""), http.StatusOK); len(all.Workflows) != 0 {
		t.Fatalf("workflows = %+v", all)
	}
}

func TestWorkflowParamsAndVariablesPassedBetweenWorkflows(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	inner := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"inner","params":["who"],"steps":[{"id":"v","type":"set_variable","name":"greeting","value":"hi {{vars.who}}"}]}`), http.StatusOK)
	if len(inner.Params) != 1 || inner.Params[0] != "who" {
		t.Fatalf("params = %v", inner.Params)
	}
	for body, want := range map[string]string{
		`{"name":"a","steps":[{"id":"s","type":"workflow","workflow":"inner","input":"x","with":{"nobody":"x"}}]}`: "no param",
		`{"name":"a","steps":[{"id":"s","type":"workflow","workflow":"inner","input":"x","returns":["missing"]}]}`: "never sets",
		`{"name":"a","params":["Bad Name"],"steps":[{"id":"s","type":"stop"}]}`:                                    "param",
		`{"name":"a","steps":[{"id":"s","type":"agent","agent":"e","input":"x","with":{"who":"x"}}]}`:              "does not use with",
	} {
		rec := call(h, "PUT", "/v1/workflows", "secret", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s, want it to mention %q", body, rec.Code, rec.Body, want)
		}
	}
	outer := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"outer","steps":[{"id":"s","type":"workflow","workflow":"inner","input":"x","with":{"who":"{{input}}"},"returns":["greeting"]}]}`), http.StatusOK)
	runner := workflow.NewRunner(s.Store, s.Engine.(*execution.Engine), func() {}, s.Log)
	run := decodeAs[WorkflowRun](t, call(h, "POST", "/v1/workflows/"+outer.ID+"/runs", "secret", `{"input":"Ann"}`), http.StatusAccepted)
	for range 4 {
		if err := runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := decodeAs[WorkflowRun](t, call(h, "GET", "/v1/workflow-runs/"+run.ID, "secret", ""), http.StatusOK)
	if got.State != "COMPLETED" || got.Variables["greeting"] != `"hi Ann"` {
		t.Fatalf("run = %s, variables %v", got.State, got.Variables)
	}
}

func TestTimersShowWhatTheyDid(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"t","steps":[{"id":"a","type":"agent","agent":"e","input":"hi"}],
		  "triggers":[{"id":"hourly","type":"timer","every":"1h","enabled":true},
		              {"id":"mornings","type":"timer","cron":"0 9 * * MON-FRI","zone":"UTC"}]}`), http.StatusOK)
	path := "/v1/workflows/" + flow.ID + "/timers"
	got := decodeAs[WorkflowTimerList](t, call(h, "GET", path, "secret", ""), http.StatusOK)
	if len(got.Timers) != 2 || got.Timers[0].Events == nil || len(got.Timers[0].Events) != 0 || got.Timers[0].NextAt != nil {
		t.Fatalf("before any run: %+v", got)
	}

	ctx := context.Background()
	key := workflow.TimerKey("t", "hourly")
	next := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := s.Store.StartTimer(ctx, key, "every 1h", next); err != nil {
		t.Fatal(err)
	}
	for _, e := range []workflow.TimerEvent{
		{At: next.Add(-2 * time.Hour), Outcome: workflow.TimerStarted, RunID: "run_1"},
		{At: next.Add(-time.Hour), Outcome: workflow.TimerSkipped, RunID: "run_1", Detail: "the last run was still going"},
	} {
		if err := s.Store.LogTimer(ctx, key, e); err != nil {
			t.Fatal(err)
		}
	}
	got = decodeAs[WorkflowTimerList](t, call(h, "GET", path, "secret", ""), http.StatusOK)
	hourly, mornings := got.Timers[0], got.Timers[1]
	if hourly.NextAt == nil || !hourly.NextAt.Equal(next) || len(hourly.Events) != 2 ||
		hourly.Events[0].Outcome != "SKIPPED" || hourly.Events[1].RunID != "run_1" {
		t.Fatalf("hourly = %+v", hourly)
	}
	if mornings.Cron != "0 9 * * MON-FRI" || mornings.Zone != "UTC" || mornings.Enabled || mornings.NextAt != nil || len(mornings.Events) != 0 {
		t.Fatalf("mornings = %+v", mornings)
	}
	if rec := call(h, "GET", "/v1/workflows/none/timers", "secret", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a missing workflow = %d", rec.Code)
	}
}

func TestTriggersAreSavedAndChecked(t *testing.T) {
	h := newHandler(t)
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	steps := `"steps":[{"id":"a","type":"agent","agent":"e","input":"{{input}}"}]`
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"t",`+steps+`,"triggers":[{"id":"hourly","type":"timer","every":"1h","enabled":true}]}`), http.StatusOK)
	if len(flow.Triggers) != 1 || !flow.Triggers[0].Enabled || flow.Version != 1 {
		t.Fatalf("workflow = %+v", flow)
	}
	// Changing only a trigger makes a new version; saving the same again does not.
	again := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"t",`+steps+`,"triggers":[{"id":"hourly","type":"timer","every":"2h"}]}`), http.StatusOK)
	same := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"t",`+steps+`,"triggers":[{"id":"hourly","type":"timer","every":"2h"}]}`), http.StatusOK)
	if again.Version != 2 || same.Version != 2 || same.ID != again.ID || again.Triggers[0].Enabled {
		t.Fatalf("versions %d then %d", again.Version, same.Version)
	}
	// None is an empty list, not null.
	none := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret", `{"name":"u",`+steps+`}`), http.StatusOK)
	if none.Triggers == nil {
		t.Error("triggers came back as null")
	}
	for body, want := range map[string]string{
		`{"name":"v",` + steps + `,"triggers":[{"id":"t","type":"timer","every":"5s"}]}`:            "every must be",
		`{"name":"v",` + steps + `,"triggers":[{"id":"t","type":"email","every":"1h"}]}`:            "type must be timer, webhook, folder, after, or mail",
		`{"name":"v",` + steps + `,"triggers":[{"id":"t","type":"webhook","every":"1h"}]}`:          "a webhook takes only an input",
		`{"name":"v",` + steps + `,"triggers":[{"id":"t","type":"folder","folder":"in"}]}`:          "folder must be a full path",
		`{"name":"v",` + steps + `,"triggers":[{"id":"t","type":"mail","every":"10s"}]}`:            "from 1m to 1h",
		`{"name":"v",` + steps + `,"triggers":[{"id":"t","type":"timer","every":"1h","from":"a"}]}`: "from and subject go with a mail trigger",
	} {
		rec := call(h, "PUT", "/v1/workflows", "secret", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
}

func TestEveryVersionOfAWorkflowCanBeListed(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	put := func(name, input string) Workflow {
		return decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
			`{"name":"`+name+`","steps":[{"id":"a","type":"agent","agent":"e","input":"`+input+`"}]}`), http.StatusOK)
	}
	first := put("my_flow", "one")
	put("my_flow", "two")
	last := put("my_flow", "three")
	// A workflow whose name matches only if "_" were a wildcard is not mixed in.
	put("myXflow", "other")
	put("myXflow", "other again")

	// Any version finds them all, the newest first.
	for _, id := range []string{first.ID, last.ID} {
		got := decodeAs[WorkflowList](t, call(h, "GET", "/v1/workflows/"+id+"/versions", "secret", ""), http.StatusOK)
		if len(got.Workflows) != 3 || got.Workflows[0].Version != 3 || got.Workflows[2].Version != 1 ||
			got.Workflows[0].Steps[0].Input != "three" || got.Workflows[2].Steps[0].Input != "one" {
			t.Fatalf("versions from %s = %+v", id, got.Workflows)
		}
		for _, v := range got.Workflows {
			if v.Name != "my_flow" {
				t.Fatalf("another workflow was mixed in: %+v", v)
			}
		}
	}
	if rec := call(h, "GET", "/v1/workflows/none/versions", "secret", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("a missing workflow = %d", rec.Code)
	}
}

func TestAFolderTriggerMayStartAtHome(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"f","steps":[{"id":"do","type":"agent","agent":"e","input":"{{input}}"}],
		  "triggers":[{"id":"folder1","type":"folder","folder":"~/Documents/new_folder"}]}`), http.StatusOK)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := flow.Triggers[0].Folder, filepath.Join(home, "Documents", "new_folder"); got != want {
		t.Errorf("folder = %q, want %q", got, want)
	}
}
