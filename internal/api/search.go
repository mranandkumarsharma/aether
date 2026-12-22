package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"aether/internal/search"
)

// searchStore is the part of the store that keeps the search index.
type searchStore interface {
	search.Store
	AddSource(ctx context.Context, src search.Source) error
	RemoveSource(ctx context.Context, id string) error
}

// searchAPI manages the folders searched, and searches them.
type searchAPI struct {
	replier
	store   searchStore
	indexer interface{ Wake() }
	// grantsOf and holder say what a member may index: only inside folders
	// an admin granted.
	server *Server
}

func (h *searchAPI) routes() []route {
	return []route{
		{"GET /v1/search/sources", h.list, true},
		{"POST /v1/search/sources", h.add, false},
		{"DELETE /v1/search/sources/{id}", h.remove, false},
		{"POST /v1/search/scan", h.scan, true},
		{"POST /v1/search", h.find, true},
	}
}

// SourceList is the folders searched.
type SourceList struct {
	Sources []search.Source `json:"sources"`
}

// AddSourceRequest adds a folder to search.
type AddSourceRequest struct {
	Folder string `json:"folder"`
}

// SearchRequest searches the indexed folders by words.
type SearchRequest struct {
	Query string `json:"query"`
	// Folder, when set, keeps files under it; Since, a date or an age such as
	// 30d, files changed since.
	Folder string `json:"folder,omitempty"`
	Since  string `json:"since,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// SearchResult is what a search found.
type SearchResult struct {
	Hits []search.Hit `json:"hits"`
}

func (h *searchAPI) list(w http.ResponseWriter, r *http.Request) {
	sources, err := h.store.ListSources(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, SourceList{Sources: append([]search.Source{}, sources...)})
}

func (h *searchAPI) add(w http.ResponseWriter, r *http.Request) {
	var req AddSourceRequest
	if !h.decode(w, r, &req) {
		return
	}
	src, err := search.NewSource(expandHome(req.Folder))
	if err != nil {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// A member indexes only inside what an admin granted, whoever adds it.
	holder, err := h.server.holder(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	if isMember(holder) {
		grants, err := h.server.grantsOf(r.Context(), holder.User)
		if err == nil {
			err = grants.AllowFolder(src.Folder)
		}
		if err != nil {
			h.fail(w, http.StatusForbidden, "forbidden", err.Error())
			return
		}
	}
	switch err := h.store.AddSource(r.Context(), src); {
	case errors.Is(err, search.ErrExists):
		h.fail(w, http.StatusConflict, "conflict", err.Error())
		return
	case err != nil:
		h.error(w, err)
		return
	}
	h.wake()
	h.respond(w, http.StatusCreated, src)
}

func (h *searchAPI) remove(w http.ResponseWriter, r *http.Request) {
	switch err := h.store.RemoveSource(r.Context(), r.PathValue("id")); {
	case errors.Is(err, search.ErrNotFound):
		h.fail(w, http.StatusNotFound, "not_found", err.Error())
	case err != nil:
		h.error(w, err)
	default:
		h.respond(w, http.StatusOK, map[string]string{"status": "removed"})
	}
}

func (h *searchAPI) scan(w http.ResponseWriter, _ *http.Request) {
	h.wake()
	h.respond(w, http.StatusAccepted, map[string]string{"status": "scanning"})
}

func (h *searchAPI) wake() {
	if h.indexer != nil {
		h.indexer.Wake()
	}
}

// find searches every indexed folder of this account by words.
func (h *searchAPI) find(w http.ResponseWriter, r *http.Request) {
	var req SearchRequest
	if !h.decode(w, r, &req) {
		return
	}
	sources, err := h.store.ListSources(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	// A member's folders are checked against the grants at every search, so a
	// grant taken away hides its folder at once.
	holder, err := h.server.holder(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	allowed := func(string) error { return nil }
	if isMember(holder) {
		grants, err := h.server.grantsOf(r.Context(), holder.User)
		if err != nil {
			h.error(w, err)
			return
		}
		allowed = grants.AllowFolder
	}
	q := search.Query{Text: req.Query, Limit: req.Limit}
	for _, s := range sources {
		if allowed(s.Folder) == nil {
			q.Within = append(q.Within, s.Folder)
		}
	}
	if req.Folder != "" {
		q.Under = expandHome(req.Folder)
	}
	if req.Since != "" {
		at, err := time.Parse("2006-01-02", req.Since)
		if err != nil {
			h.fail(w, http.StatusBadRequest, "invalid_request", "since is a date such as 2026-11-01")
			return
		}
		q.Since = at
	}
	hits, err := search.Find(r.Context(), h.store, q)
	if errors.Is(err, search.ErrNoQuery) || errors.Is(err, search.ErrInvalid) {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, SearchResult{Hits: append([]search.Hit{}, hits...)})
}
