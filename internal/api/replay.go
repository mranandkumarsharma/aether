package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"aether/internal/execution"
	"aether/internal/replay"
)

// replayAPI makes test cases of finished runs, and replays them.
type replayAPI struct {
	replier
	store     replay.Source
	tools     ToolRuntime
	providers replay.Providers
	limits    execution.Limits
	open      replay.Opener
}

func (h *replayAPI) routes() []route {
	return []route{
		{"GET /v1/executions/{id}/case", h.capture, true},
		{"POST /v1/replay", h.replay, true},
	}
}

// replayTime is the most a replay may take: with a model, it answers afresh.
const replayTime = 2 * time.Minute

// ReplayRequest replays a case: with its recorded answers, or, with model,
// trying another model with the recorded tool results.
type ReplayRequest struct {
	Case  replay.Case `json:"case"`
	Model string      `json:"model,omitempty"`
}

func (h *replayAPI) capture(w http.ResponseWriter, r *http.Request) {
	tools, ok := h.tools.(replay.Describer)
	if !ok {
		h.fail(w, http.StatusNotImplemented, "unavailable", "test cases cannot be made here")
		return
	}
	c, err := replay.Capture(r.Context(), h.store, tools, r.PathValue("id"))
	if errors.Is(err, replay.ErrNotFinished) {
		h.fail(w, http.StatusConflict, "conflict", err.Error())
		return
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, c)
}

func (h *replayAPI) replay(w http.ResponseWriter, r *http.Request) {
	var req ReplayRequest
	if !h.decode(w, r, &req) {
		return
	}
	if h.open == nil {
		h.fail(w, http.StatusNotImplemented, "unavailable", "runs cannot be replayed here")
		return
	}
	if len(req.Case.Turns) > 100 {
		h.fail(w, http.StatusBadRequest, "invalid_request", "a case has at most 100 model answers")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), replayTime)
	defer cancel()
	// Longer than the server gives other answers.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(replayTime + streamWrite))
	out, err := replay.Run(ctx, req.Case, replay.Options{Open: h.open, Model: req.Model, Providers: h.providers, Limits: h.limits})
	if err != nil {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	h.respond(w, http.StatusOK, out)
}
