package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"aether/internal/execution"
	"aether/internal/replay"
)

func TestARunBecomesACaseAndReplays(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	a := decodeAs[Agent](t, call(h, "POST", "/v1/agents", "secret", `{"name":"e","model":"fake:echo","instructions":"x"}`), http.StatusCreated)
	x := decodeAs[Execution](t, call(h, "POST", "/v1/agents/"+a.ID+"/executions", "secret", `{"input":"hi"}`), http.StatusAccepted)
	// Not finished yet: no case.
	if rec := call(h, "GET", "/v1/executions/"+x.ID+"/case", "secret", ""); rec.Code != http.StatusConflict {
		t.Fatalf("an unfinished run: %d %s", rec.Code, rec.Body)
	}
	if err := s.Engine.(*execution.Engine).Run(t.Context(), x.ID); err != nil {
		t.Fatal(err)
	}
	c := decodeAs[replay.Case](t, call(h, "GET", "/v1/executions/"+x.ID+"/case", "secret", ""), http.StatusOK)
	if c.Input != "hi" || len(c.Turns) != 1 || c.Result.Output != "echo: hi" {
		t.Fatalf("case = %+v", c)
	}
	body, _ := jsonText(ReplayRequest{Case: c})
	out := decodeAs[replay.Outcome](t, call(h, "POST", "/v1/replay", "secret", body), http.StatusOK)
	if !out.Same {
		t.Fatalf("replay = %+v", out)
	}
	body, _ = jsonText(ReplayRequest{Case: c, Model: "fake:recall"})
	out = decodeAs[replay.Outcome](t, call(h, "POST", "/v1/replay", "secret", body), http.StatusOK)
	if out.Result.Output != "heard: hi" {
		t.Fatalf("what if = %+v", out)
	}
	if rec := call(h, "POST", "/v1/replay", "secret", `{"case":{"version":9}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("a case of another format: %d", rec.Code)
	}
}

func jsonText(v any) (string, error) {
	data, err := json.Marshal(v)
	return string(data), err
}
