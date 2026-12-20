package api

import (
	"net/http"
	"testing"
)

func TestRunsRecordTheVersionTheyFollow(t *testing.T) {
	h := newHandler(t)
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	put := func(input string) Workflow {
		return decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
			`{"name":"digest","steps":[{"id":"a","type":"agent","agent":"e","input":"`+input+`"}],"triggers":[{"id":"daily","type":"timer","every":"24h","enabled":false}]}`), http.StatusOK)
	}
	first := put("{{input}}")
	call(h, "POST", "/v1/workflows/"+first.ID+"/runs", "secret", `{"input":"one"}`)
	second := put("again {{input}}")
	call(h, "POST", "/v1/workflows/"+second.ID+"/runs", "secret", `{"input":"two"}`)
	// Another workflow's runs stay out of this one's list.
	call(h, "PUT", "/v1/workflows", "secret", `{"name":"other","steps":[{"id":"a","type":"agent","agent":"e","input":"x"}]}`)

	list := decodeAs[WorkflowRunList](t, call(h, "GET", "/v1/workflow-runs?workflow=digest", "secret", ""), http.StatusOK)
	if len(list.Runs) != 2 || list.Runs[0].Version != 2 || list.Runs[1].Version != 1 || list.Runs[1].Name != "digest" {
		t.Fatalf("runs = %+v", list.Runs)
	}
	if list.Runs[0].Input != "two" || list.Runs[0].Trigger != "" || list.Runs[0].TriggerSpec != nil {
		t.Errorf("a run by hand = %+v", list.Runs[0])
	}
	one := decodeAs[WorkflowRun](t, call(h, "GET", "/v1/workflow-runs/"+list.Runs[1].ID, "secret", ""), http.StatusOK)
	if one.Version != 1 || one.Name != "digest" {
		t.Errorf("the older run = %+v", one)
	}
	// The versions are found from the ID of any of them.
	vs := decodeAs[WorkflowList](t, call(h, "GET", "/v1/workflows/"+first.ID+"/versions", "secret", ""), http.StatusOK)
	if len(vs.Workflows) != 2 || vs.Workflows[1].Name != "digest" {
		t.Errorf("versions from the first = %+v", vs.Workflows)
	}
	if rec := call(h, "GET", "/v1/workflow-runs?limit=0", "secret", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("limit 0: %d", rec.Code)
	}
}

func TestAnAgentKeepsItsVersions(t *testing.T) {
	h := newHandler(t)
	v1 := decodeAs[Agent](t, call(h, "PUT", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"first"}`), http.StatusCreated)
	decodeAs[Agent](t, call(h, "PUT", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"second"}`), http.StatusCreated)
	got := decodeAs[AgentList](t, call(h, "GET", "/v1/agents/"+v1.ID+"/versions", "secret", ""), http.StatusOK)
	if len(got.Agents) != 2 || got.Agents[0].Version != 2 || got.Agents[1].ID != v1.ID || got.Agents[1].Name != "e" {
		t.Fatalf("versions = %+v", got.Agents)
	}
}
