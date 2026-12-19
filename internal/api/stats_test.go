package api

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func TestActivityIsCountedByDayAgentAndWorkflow(t *testing.T) {
	loc := time.FixedZone("IST", 5*3600+1800)
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, loc)
	at := func(daysAgo, hour int) time.Time {
		return time.Date(2026, 12, 20-daysAgo, hour, 0, 0, 0, loc).UTC()
	}
	runs := []execution.RunSummary{
		{AgentID: "a", State: execution.StateCompleted, CreatedAt: at(20, 9)}, // before the days, inside the window
		{AgentID: "a", State: execution.StateFailed, CreatedAt: at(1, 23)},
		{AgentID: "b", State: execution.StateCompleted, CreatedAt: at(0, 0)}, // the first minute of today
		{AgentID: "a", State: execution.StateWaitingForApproval, CreatedAt: at(0, 8)},
		{AgentID: "a", State: execution.StateRunning, CreatedAt: at(0, 9)},
	}
	flows := []workflow.RunSummary{
		{WorkflowID: "v1", State: workflow.RunCompleted, CreatedAt: at(2, 12)},
		{WorkflowID: "v2", State: workflow.RunWaiting, CreatedAt: at(0, 7)}, // a new version of the same workflow
		{WorkflowID: "x", State: workflow.RunCancelled, CreatedAt: at(0, 6)},
	}
	tokens := []execution.TokenUse{{At: at(0, 8), Input: 100, Output: 50}, {At: at(13, 1), Input: 1, Output: 1}, {At: at(14, 1), Input: 9, Output: 9}}
	names := map[string]string{"v1": "digest", "v2": "digest", "x": "other"}
	got, err := countActivity(now, runs, flows, tokens, func(id string) (string, error) { return names[id], nil })
	if err != nil {
		t.Fatal(err)
	}

	if len(got.Days) != statsDays || got.Days[0].Date != "2026-12-07" || got.Days[13].Date != "2026-12-20" {
		t.Fatalf("days = %+v", got.Days)
	}
	today, yesterday := got.Days[13], got.Days[12]
	if today.Runs != (Counts{Done: 1, Other: 2}) || yesterday.Runs != (Counts{Failed: 1}) {
		t.Errorf("runs today %+v, yesterday %+v", today.Runs, yesterday.Runs)
	}
	if today.WorkflowRuns != (Counts{Other: 2}) || got.Days[11].WorkflowRuns != (Counts{Done: 1}) {
		t.Errorf("workflow runs today %+v, two days ago %+v", today.WorkflowRuns, got.Days[11].WorkflowRuns)
	}
	if today.Tokens != 150 || got.Days[0].Tokens != 2 {
		t.Errorf("tokens today %d, first day %d", today.Tokens, got.Days[0].Tokens)
	}
	if got.Waiting != 2 || got.Active != 1 {
		t.Errorf("waiting %d, active %d", got.Waiting, got.Active)
	}
	// The busiest first; each with its latest states, oldest first.
	a := got.Agents[0]
	if a.AgentID != "a" || a.Runs != 4 || a.Done != 1 || a.Failed != 1 || a.Other != 2 || !a.LastAt.Equal(at(0, 9)) ||
		!reflect.DeepEqual(a.Recent, []string{"COMPLETED", "FAILED", "WAITING_FOR_APPROVAL", "RUNNING"}) {
		t.Errorf("agent a = %+v", a)
	}
	if len(got.Workflows) != 2 || got.Workflows[0].Name != "digest" || got.Workflows[0].Runs != 2 ||
		!reflect.DeepEqual(got.Workflows[0].Recent, []string{"COMPLETED", "WAITING_FOR_APPROVAL"}) {
		t.Errorf("workflows = %+v", got.Workflows)
	}

	// Only the latest few states are kept.
	var many []execution.RunSummary
	for i := range 15 {
		many = append(many, execution.RunSummary{AgentID: "c", State: execution.StateCompleted, CreatedAt: at(0, 1).Add(time.Duration(i) * time.Minute)})
	}
	many[14].State = execution.StateFailed
	got, _ = countActivity(now, many, nil, nil, nil)
	if r := got.Agents[0].Recent; len(r) != statsRecent || r[len(r)-1] != "FAILED" {
		t.Errorf("recent = %v", r)
	}
	// A failure to name a workflow is reported.
	if _, err := countActivity(now, nil, flows, nil, func(string) (string, error) { return "", errors.New("boom") }); err == nil {
		t.Error("a naming failure was ignored")
	}
}

func TestStatsAreServed(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`)
	agentList := decodeAs[AgentList](t, call(h, "GET", "/v1/agents", "secret", ""), http.StatusOK)
	call(h, "POST", "/v1/agents/"+agentList.Agents[0].ID+"/executions", "secret", `{"input":"hi"}`)
	got := decodeAs[Stats](t, call(h, "GET", "/v1/stats", "secret", ""), http.StatusOK)
	today := got.Days[len(got.Days)-1]
	if len(got.Days) != statsDays || today.Date != time.Now().Format(time.DateOnly) || today.Runs.Other != 1 ||
		len(got.Agents) != 1 || got.Agents[0].Runs != 1 || got.Active != 1 {
		t.Fatalf("stats = %+v", got)
	}
}
