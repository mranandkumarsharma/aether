package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"aether/internal/audit"
	"aether/internal/search"
)

// searchStore is the part of the store that keeps the search index.
type searchStore interface {
	search.VectorStore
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
		{"PATCH /v1/search/sources/{id}", h.change, false},
		{"POST /v1/search/scan", h.scan, true},
		{"POST /v1/search", h.find, true},
	}
}

// SourceList is the folders searched.
type SourceList struct {
	Sources []search.Source `json:"sources"`
}

// AddSourceRequest adds a folder to search. Embedder, such as
// local:nomic-embed-text, also searches it by meaning; empty is words only.
type AddSourceRequest struct {
	Folder   string `json:"folder"`
	Embedder string `json:"embedder,omitempty"`
}

// ChangeSourceRequest sets the model a folder is searched by meaning with,
// or "" for words only.
type ChangeSourceRequest struct {
	Embedder string `json:"embedder"`
}

// SearchResult is what a search found, and anything the searcher should
// know, such as that it searched by words only.
type SearchResult = search.Result

// SearchRequest searches the indexed folders by words.
type SearchRequest struct {
	Query string `json:"query"`
	// Folder, when set, keeps files under it; Since, a date or an age such as
	// 30d, files changed since.
	Folder string `json:"folder,omitempty"`
	Since  string `json:"since,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	// Mode is "words" or "meaning" to search one way only; empty is both.
	Mode string `json:"mode,omitempty"`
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
	if !h.mayUseEmbedder(w, r, req.Embedder) {
		return
	}
	src.Embedder = req.Embedder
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
	h.noteEmbedder(r, src)
	h.wake()
	h.respond(w, http.StatusCreated, src)
}

func (h *searchAPI) change(w http.ResponseWriter, r *http.Request) {
	var req ChangeSourceRequest
	if !h.decode(w, r, &req) || !h.mayUseEmbedder(w, r, req.Embedder) {
		return
	}
	src, err := h.store.SetEmbedder(r.Context(), r.PathValue("id"), req.Embedder)
	if errors.Is(err, search.ErrNotFound) {
		h.fail(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.forget(r.Context(), src.Folder)
	h.noteEmbedder(r, src)
	h.wake()
	h.respond(w, http.StatusOK, src)
}

// mayUseEmbedder refuses a model that cannot make vectors here, and a cloud
// model chosen by anyone but an admin: the folder's text would leave the Mac.
func (h *searchAPI) mayUseEmbedder(w http.ResponseWriter, r *http.Request, model string) bool {
	if model == "" {
		return true
	}
	if h.server.Embedders == nil {
		h.fail(w, http.StatusBadRequest, "invalid_request", "no model can make vectors here")
		return false
	}
	cloud, err := h.server.Embedders(model)
	if err != nil {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return false
	}
	if cloud && !callerOf(r).Admin {
		h.fail(w, http.StatusForbidden, "forbidden", "only an admin may send a folder's text to a cloud model; use a model on this Mac")
		return false
	}
	return true
}

// noteEmbedder records a folder's model in the audit log: with a cloud model,
// its text leaves the Mac.
func (h *searchAPI) noteEmbedder(r *http.Request, src search.Source) {
	if src.Embedder == "" {
		return
	}
	h.server.note(r, audit.Event{Account: h.server.accountName(), Actor: callerOf(r).User,
		Action: audit.SearchModelChanged, Detail: src.Folder + " is searched by meaning with " + src.Embedder})
}

// forget drops a folder's vectors from memory, but for those of folders inside
// it that are searched on their own.
func (h *searchAPI) forget(ctx context.Context, folder string) {
	if h.server.SearchIndex == nil {
		return
	}
	sources, err := h.store.ListSources(ctx)
	if err != nil {
		h.log.Error("read the folders searched", "error", err)
	}
	var others []string
	for _, s := range sources {
		if s.Folder != folder {
			others = append(others, s.Folder)
		}
	}
	h.server.SearchIndex.ForgetUnder(folder, others...)
}

func (h *searchAPI) remove(w http.ResponseWriter, r *http.Request) {
	sources, err := h.store.ListSources(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	switch err := h.store.RemoveSource(r.Context(), r.PathValue("id")); {
	case errors.Is(err, search.ErrNotFound):
		h.fail(w, http.StatusNotFound, "not_found", err.Error())
	case err != nil:
		h.error(w, err)
	default:
		for _, s := range sources {
			if s.ID == r.PathValue("id") {
				h.forget(r.Context(), s.Folder)
			}
		}
		// A folder around it may take its files over.
		h.wake()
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
	if req.Mode != "" && req.Mode != "words" && req.Mode != "meaning" {
		h.fail(w, http.StatusBadRequest, "invalid_request", `mode is "words", "meaning", or empty for both`)
		return
	}
	q := search.Query{Text: req.Query, Limit: req.Limit, Mode: req.Mode}
	for _, s := range sources {
		if allowed(s.Folder) == nil {
			q.Within = append(q.Within, s.Folder)
		}
	}
	if req.Folder != "" {
		q.Under = filepath.Clean(expandHome(req.Folder))
	}
	if req.Since != "" {
		at, err := time.Parse("2006-01-02", req.Since)
		if err != nil {
			h.fail(w, http.StatusBadRequest, "invalid_request", "since is a date such as 2026-11-01")
			return
		}
		q.Since = at
	}
	index := h.server.SearchIndex
	if index == nil {
		index = search.NewIndex(h.store, nil)
	}
	res, err := index.Find(r.Context(), q)
	if errors.Is(err, search.ErrNoQuery) || errors.Is(err, search.ErrInvalid) {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if err != nil {
		h.error(w, err)
		return
	}
	res.Hits = append([]search.Hit{}, res.Hits...)
	h.respond(w, http.StatusOK, res)
}
