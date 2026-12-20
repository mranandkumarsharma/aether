package api

import (
	"context"
	"net/http"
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
	if started.Chat.Title != "my name is Ana" || started.Chat.Notes != "be kind" {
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
	// The chat's own settings change; the agent's do not.
	changed := decodeAs[Chat](t, call(h, "PATCH", "/v1/chats/"+id, "secret", `{"model":"fake:echo","title":"Names"}`), http.StatusOK)
	if changed.Model != "fake:echo" || changed.Title != "Names" || changed.Notes != "be kind" {
		t.Errorf("changed = %+v", changed)
	}
	if rec := call(h, "PATCH", "/v1/chats/"+id, "secret", `{"model":"nobody:model"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown model: %d", rec.Code)
	}
	list := decodeAs[ChatList](t, call(h, "GET", "/v1/chats", "secret", ""), http.StatusOK)
	if len(list.Chats) != 1 || list.Chats[0].Title != "Names" {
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
