package api

import (
	"context"
	"net/http"
	"path/filepath"
	"time"
)

// maintenanceStore looks after the database as a whole.
type maintenanceStore interface {
	Backup(ctx context.Context, path string) error
	DeleteHistory(ctx context.Context, before time.Time, dryRun bool) (executions, workflowRuns int, err error)
}

// maintenanceAPI serves backups and the removal of old runs. Neither is open to
// an ordinary browser session.
type maintenanceAPI struct {
	replier
	store maintenanceStore
}

func (h *maintenanceAPI) routes() []route {
	return []route{
		{"POST /v1/backups", h.backup, false},
		{"POST /v1/history/delete", h.deleteHistory, false},
	}
}

type BackupRequest struct {
	// Path is where to write the copy: absolute, and not yet a file.
	Path string `json:"path"`
}

type DeleteHistoryRequest struct {
	// OlderThanDays selects runs that finished at least this long ago.
	OlderThanDays *int `json:"older_than_days"`
	// DryRun counts without deleting.
	DryRun bool `json:"dry_run,omitempty"`
}

type DeletedHistory struct {
	Executions   int `json:"executions"`
	WorkflowRuns int `json:"workflow_runs"`
}

// maxDays is about a hundred years.
const maxDays = 36500

func (h *maintenanceAPI) backup(w http.ResponseWriter, r *http.Request) {
	var req BackupRequest
	if !h.decode(w, r, &req) {
		return
	}
	if !filepath.IsAbs(req.Path) {
		h.fail(w, http.StatusBadRequest, "invalid_request", "path must be absolute")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(slowDeadline())
	if err := h.store.Backup(r.Context(), filepath.Clean(req.Path)); err != nil {
		h.fail(w, http.StatusBadRequest, "backup_failed", err.Error())
		return
	}
	h.respond(w, http.StatusCreated, req)
}

func (h *maintenanceAPI) deleteHistory(w http.ResponseWriter, r *http.Request) {
	var req DeleteHistoryRequest
	if !h.decode(w, r, &req) {
		return
	}
	// A missing age must not mean "everything".
	if req.OlderThanDays == nil || *req.OlderThanDays < 0 || *req.OlderThanDays > maxDays {
		h.fail(w, http.StatusBadRequest, "invalid_request", "older_than_days must be 0 or more")
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(slowDeadline())
	before := time.Now().Add(-time.Duration(*req.OlderThanDays) * 24 * time.Hour)
	executions, workflowRuns, err := h.store.DeleteHistory(r.Context(), before, req.DryRun)
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, DeletedHistory{Executions: executions, WorkflowRuns: workflowRuns})
}
