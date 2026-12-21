package api

import (
	"context"
	"net/http"
)

// Model is a model the page may offer, and whether it can answer now.
type Model struct {
	// ID is provider:model, as an agent names it.
	ID    string `json:"id"`
	Label string `json:"label"`
	// Ready is false when its provider has no API key; Hint then says how to
	// add one. Neither ever holds a key.
	Ready bool   `json:"ready"`
	Hint  string `json:"hint,omitempty"`
}

// ModelList is the models Aether knows, in the order to offer them.
type ModelList struct {
	Models []Model `json:"models"`
}

type modelAPI struct {
	replier
	models func(context.Context) []Model
}

func (h *modelAPI) routes() []route {
	return []route{{"GET /v1/models", h.list, true}}
}

func (h *modelAPI) list(w http.ResponseWriter, r *http.Request) {
	out := ModelList{Models: []Model{}}
	if h.models != nil {
		out.Models = append(out.Models, h.models(r.Context())...)
	}
	h.respond(w, http.StatusOK, out)
}
