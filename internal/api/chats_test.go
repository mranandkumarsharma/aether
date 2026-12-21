package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"aether/internal/execution"
	"aether/internal/workflow"
)

func TestChattingWithAnAgent(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	engine := s.Engine.(*execution.Engine)
	ag := decodeAs[Agent](t, call(h, "POST", "/v1/agents", "secret", `{"name":"helper","model":"fake:recall","instructions":"x"}`), http.StatusCreated)
	started := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"my name is Ana","notes":"be kind"}`), http.StatusAccepted)
	// With no model asked for, the chat keeps the agent's, as it is now.
	if started.Chat.Title != "my name is Ana" || started.Chat.Notes != "be kind" || started.Chat.Model != "fake:recall" {
		t.Fatalf("chat = %+v", started.Chat)
	}
	id := started.Chat.ID
	// The next message waits until the answer is in.
	if rec := call(h, "POST", "/v1/chats/"+id+"/messages", "secret", `{"message":"too soon"}`); rec.Code != http.StatusConflict {
		t.Fatalf("a message before the answer: %d", rec.Code)
	}
	engine.Run(context.Background(), started.Turn.ID)
	next := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats/"+id+"/messages", "secret", `{"message":"what is my name?"}`), http.StatusAccepted)
	engine.Run(context.Background(), next.Turn.ID)

	got := decodeAs[ChatDetail](t, call(h, "GET", "/v1/chats/"+id, "secret", ""), http.StatusOK)
	if len(got.Turns) != 2 || got.Turns[1].Output != "heard: my name is Ana | what is my name?" {
		t.Fatalf("turns = %+v", got.Turns)
	}
	// The chat's title and notes change; its model is fixed once it starts.
	changed := decodeAs[Chat](t, call(h, "PATCH", "/v1/chats/"+id, "secret", `{"title":"Names","notes":"be brief"}`), http.StatusOK)
	if changed.Model != "fake:recall" || changed.Title != "Names" || changed.Notes != "be brief" {
		t.Errorf("changed = %+v", changed)
	}
	if rec := call(h, "PATCH", "/v1/chats/"+id, "secret", `{"model":"fake:echo"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "model_fixed") {
		t.Errorf("changing the model: %d %s", rec.Code, rec.Body)
	}
	// Saving the same model again, as a settings form may, is fine.
	decodeAs[Chat](t, call(h, "PATCH", "/v1/chats/"+id, "secret", `{"model":"fake:recall"}`), http.StatusOK)
	// A model chosen at the start is the chat's, whatever the agent uses later.
	own := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"hi","model":"fake:echo"}`), http.StatusAccepted)
	if own.Chat.Model != "fake:echo" {
		t.Errorf("chosen model = %q", own.Chat.Model)
	}
	if rec := call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"hi","model":"nobody:model"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown model: %d", rec.Code)
	}
	list := decodeAs[ChatList](t, call(h, "GET", "/v1/chats", "secret", ""), http.StatusOK)
	if len(list.Chats) != 2 || list.Chats[1].Title != "Names" {
		t.Errorf("chats = %+v", list.Chats)
	}
	// A run that is not a chat is not one.
	run := decodeAs[Execution](t, call(h, "POST", "/v1/agents/"+ag.ID+"/executions", "secret", `{"input":"hi"}`), http.StatusAccepted)
	for _, path := range []string{"/v1/chats/" + run.SessionID, "/v1/chats/nothing"} {
		if rec := call(h, "GET", path, "secret", ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	if rec := call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"  "}`); rec.Code != http.StatusBadRequest {
		t.Errorf("an empty message: %d", rec.Code)
	}
}

func TestRunsSayWhatTheyWerePartOf(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	ag := decodeAs[Agent](t, call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`), http.StatusCreated)
	chat := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"hello there"}`), http.StatusAccepted)
	alone := decodeAs[Execution](t, call(h, "POST", "/v1/agents/"+ag.ID+"/executions", "secret", `{"input":"hi"}`), http.StatusAccepted)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret", `{"name":"greet","steps":[{"id":"a","type":"agent","agent":"e","input":"{{input}}"}]}`), http.StatusOK)
	run := decodeAs[WorkflowRun](t, call(h, "POST", "/v1/workflows/"+flow.ID+"/runs", "secret", `{"input":"wf"}`), http.StatusAccepted)
	runner := workflow.NewRunner(s.Store, s.Engine.(*execution.Engine), func() {}, s.Log)
	if err := runner.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}

	got := map[string]*RunSource{}
	for _, x := range decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?summary=true", "secret", ""), http.StatusOK).Executions {
		got[x.ID] = x.Source
	}
	if src := got[chat.Turn.ID]; src == nil || src.Kind != "chat" || src.ID != chat.Chat.ID || src.Name != "hello there" {
		t.Errorf("chat turn source = %+v", src)
	}
	var step *RunSource
	for _, src := range got {
		if src != nil && src.Kind == "workflow" {
			step = src
		}
	}
	if step == nil || step.ID != run.ID || step.Name != "greet" {
		t.Errorf("a workflow step's source = %+v", step)
	}
	if src, ok := got[alone.ID]; !ok || src != nil {
		t.Errorf("a run on its own = %+v", src)
	}
	one := decodeAs[Execution](t, call(h, "GET", "/v1/executions/"+chat.Turn.ID, "secret", ""), http.StatusOK)
	if one.Source == nil || one.Source.Kind != "chat" {
		t.Errorf("one run's source = %+v", one.Source)
	}
}

func TestHistorySearchesEachKindOnItsOwn(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	engine := s.Engine.(*execution.Engine)
	ag := decodeAs[Agent](t, call(h, "POST", "/v1/agents", "secret", `{"name":"pilot","model":"fake:echo","instructions":"x"}`), http.StatusCreated)
	goa := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"plan a trip"}`), http.StatusAccepted)
	engine.Run(context.Background(), goa.Turn.ID)
	next := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats/"+goa.Chat.ID+"/messages", "secret", `{"message":"which beaches in Goa are quiet?"}`), http.StatusAccepted)
	engine.Run(context.Background(), next.Turn.ID)
	other := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"fix my resume"}`), http.StatusAccepted)
	engine.Run(context.Background(), other.Turn.ID)
	direct := decodeAs[Execution](t, call(h, "POST", "/v1/agents/"+ag.ID+"/executions", "secret", `{"input":"Goa weather report"}`), http.StatusAccepted)
	engine.Run(context.Background(), direct.ID)
	flow := decodeAs[Workflow](t, call(h, "PUT", "/v1/workflows", "secret", `{"name":"travel","steps":[{"id":"a","type":"agent","agent":"pilot","input":"{{input}}"}]}`), http.StatusOK)
	call(h, "POST", "/v1/workflows/"+flow.ID+"/runs", "secret", `{"input":"book Goa"}`)
	call(h, "POST", "/v1/workflows/"+flow.ID+"/runs", "secret", `{"input":"book Delhi"}`)

	// Chats: found by any message, not only the first; each once.
	chats := decodeAs[ChatList](t, call(h, "GET", "/v1/chats?q=goa", "secret", ""), http.StatusOK).Chats
	if len(chats) != 1 || chats[0].ID != goa.Chat.ID || chats[0].Turns != 2 || !strings.Contains(chats[0].Match, "Goa") {
		t.Fatalf("chats with goa = %+v", chats)
	}
	if all := decodeAs[ChatList](t, call(h, "GET", "/v1/chats", "secret", ""), http.StatusOK).Chats; len(all) != 2 || all[0].Match == "" {
		t.Errorf("every chat = %+v", all)
	}
	// Direct runs: only runs on their own, never a chat's turns.
	runs := decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?scope=direct&q=goa", "secret", ""), http.StatusOK).Executions
	if len(runs) != 1 || runs[0].ID != direct.ID {
		t.Errorf("direct runs with goa = %+v", runs)
	}
	// Found by its answer, and by its agent's name, too.
	for _, q := range []string{"echo%3A", "PILO"} {
		if hits := decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?scope=direct&q="+q, "secret", ""), http.StatusOK).Executions; len(hits) != 1 {
			t.Errorf("direct runs with %q = %d", q, len(hits))
		}
	}
	if none := decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?scope=direct&q=zzz", "secret", ""), http.StatusOK).Executions; len(none) != 0 {
		t.Errorf("direct runs with zzz = %d", len(none))
	}
	if all := decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?scope=direct", "secret", ""), http.StatusOK).Executions; len(all) != 1 {
		t.Errorf("every direct run = %d", len(all))
	}
	// Workflow runs: by input (and workflow name, and step text).
	wruns := decodeAs[WorkflowRunList](t, call(h, "GET", "/v1/workflow-runs?q=goa", "secret", ""), http.StatusOK).Runs
	if len(wruns) != 1 || wruns[0].Input != "book Goa" {
		t.Errorf("workflow runs with goa = %+v", wruns)
	}
	if named := decodeAs[WorkflowRunList](t, call(h, "GET", "/v1/workflow-runs?q=trav", "secret", ""), http.StatusOK).Runs; len(named) != 2 {
		t.Errorf("workflow runs by name = %d", len(named))
	}
	// % and _ are only text.
	if none := decodeAs[ChatList](t, call(h, "GET", "/v1/chats?q=%25", "secret", ""), http.StatusOK).Chats; len(none) != 0 {
		t.Errorf("%% matched %d chats", len(none))
	}
}

func TestChatsCanBeArchivedAndDeleted(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	engine := s.Engine.(*execution.Engine)
	ag := decodeAs[Agent](t, call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`), http.StatusCreated)
	keep := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"keep me"}`), http.StatusAccepted)
	engine.Run(context.Background(), keep.Turn.ID)
	gone := decodeAs[ChatTurn](t, call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"old trip notes"}`), http.StatusAccepted)
	engine.Run(context.Background(), gone.Turn.ID)
	path := "/v1/chats/" + gone.Chat.ID
	expectStatus := func(t *testing.T, rec interface{ Result() *http.Response }, want int) {
		t.Helper()
		if got := rec.Result().StatusCode; got != want {
			t.Errorf("status = %d, want %d", got, want)
		}
	}
	ids := func(query string) []string {
		var out []string
		for _, c := range decodeAs[ChatList](t, call(h, "GET", "/v1/chats"+query, "secret", ""), http.StatusOK).Chats {
			out = append(out, c.ID)
		}
		return out
	}

	// Archived: out of the list, and found only when asked for, by search too.
	if c := decodeAs[Chat](t, call(h, "PATCH", path, "secret", `{"archived":true}`), http.StatusOK); !c.Archived || c.Title != "old trip notes" {
		t.Fatalf("archived chat = %+v", c)
	}
	if got := ids(""); len(got) != 1 || got[0] != keep.Chat.ID {
		t.Errorf("chats = %v", got)
	}
	if got := ids("?archived=true&q=trip"); len(got) != 1 || got[0] != gone.Chat.ID {
		t.Errorf("archived chats with trip = %v", got)
	}
	// A new message brings it back.
	next := decodeAs[ChatTurn](t, call(h, "POST", path+"/messages", "secret", `{"message":"more"}`), http.StatusAccepted)
	if got := ids(""); len(got) != 2 {
		t.Errorf("chats after a new message = %v", got)
	}

	// Not deleted while a turn is unfinished.
	call(h, "DELETE", path, "secret", "")
	if c := decodeAs[ChatDetail](t, call(h, "GET", path, "secret", ""), http.StatusOK); len(c.Turns) != 2 {
		t.Fatalf("turns after a refused delete = %d", len(c.Turns))
	}
	expectStatus(t, call(h, "DELETE", path, "secret", ""), http.StatusConflict)
	engine.Run(context.Background(), next.Turn.ID)

	// Deleted with every turn; the other chat stays.
	expectStatus(t, call(h, "DELETE", path, "secret", ""), http.StatusOK)
	expectStatus(t, call(h, "GET", path, "secret", ""), http.StatusNotFound)
	expectStatus(t, call(h, "GET", "/v1/executions/"+gone.Turn.ID, "secret", ""), http.StatusNotFound)
	expectStatus(t, call(h, "GET", "/v1/executions/"+keep.Turn.ID, "secret", ""), http.StatusOK)
	expectStatus(t, call(h, "DELETE", path, "secret", ""), http.StatusNotFound)
	if got := ids(""); len(got) != 1 || got[0] != keep.Chat.ID {
		t.Errorf("chats after delete = %v", got)
	}
	// A run on its own is not a chat.
	direct := decodeAs[Execution](t, call(h, "POST", "/v1/agents/"+ag.ID+"/executions", "secret", `{"input":"x"}`), http.StatusAccepted)
	engine.Run(context.Background(), direct.ID)
	x, err := s.Store.GetExecution(context.Background(), direct.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, call(h, "DELETE", "/v1/chats/"+x.SessionID, "secret", ""), http.StatusNotFound)
}

func TestSnippetsCutAroundTheWords(t *testing.T) {
	long := strings.Repeat("मौसम ", 30) + "Goa beaches " + strings.Repeat("word ", 40)
	got := snippet(long, "goa")
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") || !strings.Contains(got, "Goa beaches") {
		t.Errorf("snippet = %q", got)
	}
	if snippet("short\ntext", "") != "short text" {
		t.Errorf("short = %q", snippet("short\ntext", ""))
	}
}

func TestModelsAreListedForThePage(t *testing.T) {
	s := newServer(t)
	if got := decodeAs[ModelList](t, call(s.Handler(), "GET", "/v1/models", "secret", ""), http.StatusOK).Models; got == nil || len(got) != 0 {
		t.Errorf("models with no lister = %+v", got)
	}
	s = newServer(t)
	s.Models = func(context.Context) []Model { return []Model{{ID: "groq:x", Label: "X", Hint: "no API key"}} }
	got := decodeAs[ModelList](t, call(s.Handler(), "GET", "/v1/models", "secret", ""), http.StatusOK).Models
	if len(got) != 1 || got[0].Ready || got[0].Hint != "no API key" {
		t.Errorf("models = %+v", got)
	}
}

func TestListsTakeALimit(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	ag := decodeAs[Agent](t, call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`), http.StatusCreated)
	for _, m := range []string{"one", "two", "three"} {
		call(h, "POST", "/v1/chats", "secret", `{"agent_id":"`+ag.ID+`","message":"`+m+`"}`)
		call(h, "POST", "/v1/agents/"+ag.ID+"/executions", "secret", `{"input":"`+m+`"}`)
	}
	if got := decodeAs[ChatList](t, call(h, "GET", "/v1/chats?limit=2", "secret", ""), http.StatusOK).Chats; len(got) != 2 {
		t.Errorf("chats with limit 2 = %d", len(got))
	}
	if got := decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?scope=direct&limit=1", "secret", ""), http.StatusOK).Executions; len(got) != 1 {
		t.Errorf("direct runs with limit 1 = %d", len(got))
	}
	if got := decodeAs[ExecutionList](t, call(h, "GET", "/v1/executions?scope=direct", "secret", ""), http.StatusOK).Executions; len(got) != 3 {
		t.Errorf("direct runs = %d", len(got))
	}
	for _, path := range []string{"/v1/chats?limit=0", "/v1/executions?limit=x", "/v1/workflow-runs?limit=-1"} {
		if rec := call(h, "GET", path, "secret", ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
}
