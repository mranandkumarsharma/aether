package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"aether/internal/accounts"
	"aether/internal/execution"
	"aether/internal/workflow"
)

// threeAccounts is the owner, ana a member, and bea an admin, each with data of
// their own, and their sessions.
func threeAccounts(t *testing.T) (owner, ana, bea *Server, h http.Handler, anaSession, beaSession string) {
	t.Helper()
	owner, ana, bea = newServer(t), newServer(t), newServer(t)
	p := newPeople()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleMember)
	p.Add(context.Background(), "bea", "bea's long password", accounts.RoleAdmin)
	owner.Accounts = p
	for name, s := range map[string]*Server{"ana": ana, "bea": bea} {
		s.Accounts, s.Sessions, s.Account = p, owner.Sessions, name
	}
	owner.Tenants = func(_ context.Context, name string) (*Server, error) {
		switch name {
		case "ana":
			return ana, nil
		case "bea":
			return bea, nil
		}
		return nil, errors.New("no such account")
	}
	h = owner.Handler()
	login := func(name, password string) string {
		return decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"`+name+`","password":"`+password+`"}`), http.StatusCreated).Session
	}
	return owner, ana, bea, h, login("ana", "ana's long password"), login("bea", "bea's long password")
}

func TestWhoAnswersWhatARunAsks(t *testing.T) {
	owner, _, _, h, ana, bea := threeAccounts(t)
	runner := workflow.NewRunner(owner.Store, owner.Engine.(*execution.Engine), func() {}, owner.Log)
	// A step may name only an account that exists.
	if rec := call(h, "PUT", "/v1/workflows", "secret", `{"name":"x","steps":[{"id":"ok","type":"approval","message":"?","approver":"zed"}]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown approver: %d %s", rec.Code, rec.Body)
	}
	named := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"pay","steps":[{"id":"ok","type":"approval","message":"Pay {{input}}?","approver":"ana"}]}`), http.StatusOK)
	anyone := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret",
		`{"name":"tidy","steps":[{"id":"ok","type":"approval","message":"Tidy up?"}]}`), http.StatusOK)
	payRun := decodeAs[WorkflowRun](t, call(h, "POST", "/v1/workflows/"+named.ID+"/runs", "secret", `{"input":"12,000"}`), http.StatusAccepted)
	tidyRun := decodeAs[WorkflowRun](t, call(h, "POST", "/v1/workflows/"+anyone.ID+"/runs", "secret", `{"input":"x"}`), http.StatusAccepted)
	for range 3 {
		if err := runner.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	// Ana is asked only what names her; bea, an admin, only what names no one.
	asked := func(session string) []AskedQuestion {
		return decodeAs[AskedList](t, fromPage(h, "GET", "/v1/asked", session, ""), http.StatusOK).Questions
	}
	if q := asked(ana); len(q) != 1 || q[0].RunID != payRun.ID || q[0].Prompt != "Pay 12,000?" || q[0].Account != "owner" || q[0].Workflow != "pay" {
		t.Fatalf("ana is asked %+v", q)
	}
	if q := asked(bea); len(q) != 1 || q[0].RunID != tidyRun.ID {
		t.Fatalf("bea is asked %+v", q)
	}
	// She sees the question, never the run.
	if rec := fromPage(h, "GET", "/v1/workflow-runs/"+payRun.ID, ana, ""); rec.Code != http.StatusNotFound {
		t.Errorf("ana read the run: %d", rec.Code)
	}
	if rec := fromPage(h, "GET", "/v1/asked/owner/workflow-runs/"+payRun.ID, ana, ""); rec.Code != http.StatusForbidden {
		t.Errorf("ana read the run across: %d", rec.Code)
	}

	decide := func(session, runID string) int {
		return fromPage(h, "POST", "/v1/asked/owner/workflow-runs/"+runID+"/decision", session, `{"step":"ok","decision":"approve"}`).Code
	}
	if code := decide(bea, payRun.ID); code != http.StatusForbidden {
		t.Errorf("an admin answered for ana: %d", code)
	}
	if code := decide(ana, tidyRun.ID); code != http.StatusForbidden {
		t.Errorf("a member answered what names no one: %d", code)
	}
	// Her answer brings back that it was taken, and still nothing of the run.
	rec := fromPage(h, "POST", "/v1/asked/owner/workflow-runs/"+payRun.ID+"/decision", ana, `{"step":"ok","decision":"approve"}`)
	if got := decodeAs[WorkflowRun](t, rec, http.StatusOK); got.ID != payRun.ID || got.State == "" || got.Input != "" || len(got.Steps) != 0 {
		t.Errorf("answering showed ana the run: %+v", got)
	}
	if code := decide(bea, tidyRun.ID); code != http.StatusOK {
		t.Errorf("bea could not answer: %d", code)
	}
	if q := asked(ana); len(q) != 0 {
		t.Errorf("still asked: %+v", q)
	}
}

func TestTheRunsOwnAccountAnswersToo(t *testing.T) {
	_, ana, _, h, anaSession, _ := threeAccounts(t)
	runner := workflow.NewRunner(ana.Store, ana.Engine.(*execution.Engine), func() {}, ana.Log)
	flow := decodeAs[Workflow](t, fromPage(h, "PUT", "/v1/workflows", anaSession,
		`{"name":"ask-bea","steps":[{"id":"ok","type":"approval","message":"?","approver":"bea"}]}`), http.StatusOK)
	run := decodeAs[WorkflowRun](t, fromPage(h, "POST", "/v1/workflows/"+flow.ID+"/runs", anaSession, `{"input":"x"}`), http.StatusAccepted)
	if err := runner.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	decodeAs[WorkflowRun](t, fromPage(h, "POST", "/v1/workflow-runs/"+run.ID+"/decision", anaSession, `{"step":"ok","decision":"deny"}`), http.StatusOK)
}

func TestWhatAnAdminDoesInAnotherAccount(t *testing.T) {
	_, ana, _, h, anaSession, bea := threeAccounts(t)
	fromPage(h, "PUT", "/v1/agents", anaSession, `{"name":"helper","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, fromPage(h, "PUT", "/v1/workflows", anaSession,
		`{"name":"mine","steps":[{"id":"a","type":"agent","agent":"helper","input":"hi"}]}`), http.StatusOK)

	// Bea sees ana's workflows, changes and removes them.
	list := decodeAs[WorkflowList](t, fromPage(h, "GET", "/v1/accounts/ana/workflows", bea, ""), http.StatusOK)
	if len(list.Workflows) != 1 || list.Workflows[0].Name != "mine" {
		t.Fatalf("bea sees %+v", list)
	}
	decodeAs[Workflow](t, fromPage(h, "PUT", "/v1/accounts/ana/workflows", bea,
		`{"name":"mine","steps":[{"id":"a","type":"agent","agent":"helper","input":"hello"}]}`), http.StatusOK)
	if d, _ := ana.Store.ListWorkflows(context.Background()); len(d) != 1 || d[0].Steps[0].Input != "hello" {
		t.Fatalf("ana's workflow = %+v", d)
	}
	// Running things, trying steps and changing agents stay with ana.
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/accounts/ana/workflows/" + flow.ID + "/runs", `{"input":"x"}`},
		{"POST", "/v1/accounts/ana/workflow-test", `{}`},
		{"PUT", "/v1/accounts/ana/agents", `{"name":"x","model":"fake:echo","instructions":"x"}`},
		{"GET", "/v1/accounts/ana/executions", ""},
	} {
		if rec := fromPage(h, c.method, c.path, bea, c.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", c.method, c.path, rec.Code)
		}
	}
	// A member sees no one else's.
	if rec := fromPage(h, "GET", "/v1/accounts/owner/workflows", anaSession, ""); rec.Code != http.StatusForbidden {
		t.Errorf("ana saw the owner's workflows: %d", rec.Code)
	}
	if rec := fromPage(h, "GET", "/v1/accounts/zed/workflows", bea, ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown account: %d", rec.Code)
	}
	now := decodeAs[WorkflowList](t, fromPage(h, "GET", "/v1/accounts/ana/workflows", bea, ""), http.StatusOK).Workflows[0]
	decodeAs[map[string]string](t, fromPage(h, "DELETE", "/v1/accounts/ana/workflows/"+now.ID, bea, ""), http.StatusOK)
	if d, _ := ana.Store.ListWorkflows(context.Background()); len(d) != 0 {
		t.Fatalf("ana's workflows after bea removed it = %+v", d)
	}
}
