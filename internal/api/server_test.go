package api

import (
	"aether/internal/replay"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
	"aether/internal/ui"
)

type noopScheduler struct{ engine *execution.Engine }

func (noopScheduler) Wake() {}

func (n noopScheduler) Cancel(ctx context.Context, id string) (execution.Execution, error) {
	return n.engine.Cancel(ctx, id)
}

func newHandler(t *testing.T) http.Handler { return newServer(t).Handler() }

func newServer(t *testing.T) *Server {
	t.Helper()
	store, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	providers := inference.Registry{"fake": fake.Provider{}}
	runtime, err := tools.New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := execution.NewEngine(store, providers, runtime, execution.DefaultLimits())
	return &Server{
		Store: store, Engine: engine, Scheduler: noopScheduler{engine},
		Providers: providers, Tools: runtime, Token: "secret", Sessions: ui.NewSessions(), Workflows: noopScheduler{engine}, Address: "127.0.0.1:7878", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		CaseStore: func(ctx context.Context, path string) (replay.Store, error) { return sqlite.Open(ctx, path) },
	}
}

func call(h http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuthentication(t *testing.T) {
	h := newHandler(t)
	if rec := call(h, "GET", "/v1/health", "", ""); rec.Code != http.StatusOK {
		t.Errorf("health = %d", rec.Code)
	}
	for _, token := range []string{"", "wrong"} {
		for _, path := range []string{"/v1/agents", "/v1/executions/x", "/unknown"} {
			if rec := call(h, "GET", path, token, ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("GET %s with token %q = %d", path, token, rec.Code)
			}
		}
	}
}

func TestRequestRejections(t *testing.T) {
	h := newHandler(t)
	valid := `{"name":"a","model":"fake:echo"}`
	if rec := call(h, "POST", "/v1/agents", "secret", valid); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	cases := []struct {
		name, method, path, body string
		want                     int
	}{
		{"duplicate", "POST", "/v1/agents", valid, 409},
		{"unknown provider", "POST", "/v1/agents", `{"name":"b","model":"nope:x"}`, 400},
		{"bad name", "POST", "/v1/agents", `{"name":"../b","model":"fake:echo"}`, 400},
		{"unknown field", "POST", "/v1/agents", `{"name":"b","model":"fake:echo","extra":1}`, 400},
		{"unknown tool", "POST", "/v1/agents", `{"name":"b","model":"fake:echo","tools":["shell"],"allowed_paths":["/tmp"]}`, 400},
		{"tool without path", "POST", "/v1/agents", `{"name":"b","model":"fake:echo","tools":["read_file"]}`, 400},
		{"whole filesystem", "POST", "/v1/agents", `{"name":"b","model":"fake:echo","tools":["read_file"],"allowed_paths":["/"]}`, 400},
		{"trailing data", "POST", "/v1/agents", `{"name":"b","model":"fake:echo"}{}`, 400},
		{"too large", "POST", "/v1/agents", `{"name":"` + strings.Repeat("a", maxBodyBytes) + `"}`, 413},
		{"missing agent", "POST", "/v1/agents/none/executions", `{"input":"x"}`, 404},
		{"missing execution", "GET", "/v1/executions/none/events", "", 404},
		{"bad cursor", "GET", "/v1/executions/none/events?after=-1", "", 400},
	}
	for _, c := range cases {
		if rec := call(h, c.method, c.path, "secret", c.body); rec.Code != c.want {
			t.Errorf("%s: status = %d, want %d: %.200s", c.name, rec.Code, c.want, rec.Body)
		}
	}
}

func TestExecutionLifecycle(t *testing.T) {
	h := newHandler(t)
	var a Agent
	rec := call(h, "POST", "/v1/agents", "secret", `{"name":"a","model":"fake:echo"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	var x Execution
	rec = call(h, "POST", "/v1/agents/"+a.ID+"/executions", "secret", `{"input":"hi"}`)
	if err := json.Unmarshal(rec.Body.Bytes(), &x); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusAccepted || x.State != "QUEUED" || x.StartedAt != nil {
		t.Fatalf("create = %d %+v", rec.Code, x)
	}
	rec = call(h, "POST", "/v1/executions/"+x.ID+"/cancel", "secret", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"CANCELLED"`) {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body)
	}
	var events EventList
	rec = call(h, "GET", "/v1/executions/"+x.ID+"/events?after=2", "secret", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events.Events) != 1 || events.Events[0].Type != "execution.cancelled" {
		t.Fatalf("events = %+v", events)
	}
}

func TestListSummaries(t *testing.T) {
	h := newHandler(t)
	rec := call(h, "POST", "/v1/agents", "secret", `{"name":"s","model":"fake:echo","instructions":"x"}`)
	var a Agent
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil || a.ID == "" {
		t.Fatalf("agent = %s", rec.Body)
	}
	// Characters of two bytes, so a cut by bytes would split one.
	input := strings.Repeat("é", 500)
	if rec := call(h, "POST", "/v1/agents/"+a.ID+"/executions", "secret", `{"input":"`+input+`"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("run = %d %s", rec.Code, rec.Body)
	}
	for path, want := range map[string]int{"/v1/executions": 500, "/v1/executions?summary=true": 200} {
		var list ExecutionList
		if err := json.Unmarshal(call(h, "GET", path, "secret", "").Body.Bytes(), &list); err != nil || len(list.Executions) != 1 {
			t.Fatalf("%s: %v", path, err)
		}
		if got := list.Executions[0].Input; got != strings.Repeat("é", want) {
			t.Errorf("%s: input has %d bytes, want %d characters", path, len(got), want)
		}
	}
}

// The page's "Needs you" and an agent's own page ask for these, so that later
// runs of others never push out what waits or what an agent did.
func TestListsOfWhatWaitsAndOfOneAgent(t *testing.T) {
	h := newHandler(t)
	make := func(name, instructions string) string {
		return decodeAs[Agent](t, call(h, "PUT", "/v1/agents", "secret", `{"name":"`+name+`","model":"fake:echo","instructions":"`+instructions+`"}`), 201).ID
	}
	start := func(agent string) string {
		return decodeAs[Execution](t, call(h, "POST", "/v1/agents/"+agent+"/executions", "secret", `{"input":"x"}`), 202).ID
	}
	list := func(path string) []string {
		ids := []string{}
		for _, x := range decodeAs[ExecutionList](t, call(h, "GET", path, "secret", ""), 200).Executions {
			ids = append(ids, x.ID)
		}
		return ids
	}
	old := make("a", "one")
	first := start(old)
	other := start(make("b", "x"))
	now := make("a", "two")
	second := start(now)
	for _, id := range []string{old, now} {
		if got := list("/v1/executions?agent=" + id); !slices.Equal(got, []string{second, first}) {
			t.Errorf("runs of a, by %s = %v, want %v", id, got, []string{second, first})
		}
	}
	if got := list("/v1/executions?limit=1&agent=" + now); !slices.Equal(got, []string{second}) {
		t.Errorf("one run of a = %v", got)
	}
	if got := list("/v1/executions?agent=none"); len(got) != 0 {
		t.Errorf("runs of no agent = %v (other is %s)", got, other)
	}
	if got := list("/v1/executions?waiting=true"); len(got) != 0 {
		t.Errorf("waiting, with only queued runs = %v", got)
	}
	runs := decodeAs[WorkflowRunList](t, call(h, "GET", "/v1/workflow-runs?waiting=true", "secret", ""), 200)
	if len(runs.Runs) != 0 {
		t.Errorf("waiting workflow runs = %+v", runs)
	}
}
