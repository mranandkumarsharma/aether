package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"aether/internal/accounts"
	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/mcp"
	"aether/internal/memory"
	"aether/internal/workflow"
)

// replier reads requests and writes responses the same way for every feature.
type replier struct{ log *slog.Logger }

// decode reads exactly one JSON object with only known fields.
func (h replier) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, extra := dec.Token(); extra != io.EOF {
			err = errors.Join(errors.New("unexpected data after JSON object"), extra)
		}
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		h.fail(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large")
	case err != nil:
		h.fail(w, http.StatusBadRequest, "invalid_request", "request body is not valid JSON for this endpoint")
	}
	return err == nil
}

func (h replier) error(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, inference.ErrUnknownProvider), errors.Is(err, execution.ErrInvalidChat),
		errors.Is(err, workflow.ErrInvalid), errors.Is(err, accounts.ErrInvalid):
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, agent.ErrNotFound), errors.Is(err, execution.ErrNotFound),
		errors.Is(err, execution.ErrApprovalNotFound), errors.Is(err, execution.ErrToolNotFound),
		errors.Is(err, memory.ErrNotFound), errors.Is(err, workflow.ErrNotFound),
		errors.Is(err, mcp.ErrServerNotFound), errors.Is(err, accounts.ErrNotFound):
		h.fail(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, agent.ErrExists), errors.Is(err, execution.ErrConflict),
		errors.Is(err, workflow.ErrConflict), errors.Is(err, accounts.ErrExists):
		h.fail(w, http.StatusConflict, "conflict", err.Error())
	default:
		h.log.Error("request failed", "error", err)
		h.fail(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func (h replier) fail(w http.ResponseWriter, status int, code, message string) {
	h.respond(w, status, Error{Error: ErrorDetail{Code: code, Message: message}})
}

func (h replier) respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		h.log.Debug("write response", "error", err)
	}
}

// summaryLength is how much of a long text a summarized list keeps.
const summaryLength = 200

// wantsSummary reports whether a list was asked to leave out long texts, for a
// client that only shows titles.
func wantsSummary(r *http.Request) bool { return r.URL.Query().Get("summary") == "true" }

// brief is the start of s, cut between characters.
func brief(s string) string {
	count := 0
	for i := range s {
		if count == summaryLength {
			return s[:i]
		}
		count++
	}
	return s
}

// listLimit reads ?limit for a list: def when absent, at most maxListLimit.
// ok is false, with the answer written, when it is not a positive number.
func (h replier) listLimit(w http.ResponseWriter, r *http.Request, def int) (int, bool) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		h.fail(w, http.StatusBadRequest, "invalid_request", "limit must be a positive number")
		return 0, false
	}
	return min(n, maxListLimit), true
}
