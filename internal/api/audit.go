package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"aether/internal/accounts"
	"aether/internal/audit"
)

// Auditor keeps the record of what people and agents did. One is shared by
// every account's server.
type Auditor interface {
	Record(ctx context.Context, e audit.Event) error
	List(ctx context.Context, q audit.Query) ([]audit.Event, error)
	Verify(ctx context.Context) (audit.Check, error)
}

// AuditList is a page of the audit log, newest first.
type AuditList struct {
	Events []audit.Event `json:"events"`
	// Before, when set, asks for the next, older page.
	Before  int64    `json:"before,omitempty"`
	Actions []string `json:"actions"`
}

// note adds an entry, with the client's address. The record is kept beside
// the work, never in its way: a failure to write is logged, not returned.
func (s *Server) note(r *http.Request, e audit.Event) {
	if s.Audit == nil {
		return
	}
	if e.From == "" && r != nil {
		e.From = s.clientAddress(r)
	}
	ctx := context.Background()
	if r != nil {
		ctx = context.WithoutCancel(r.Context())
	}
	if err := s.Audit.Record(ctx, e); err != nil && s.Log != nil {
		s.Log.Error("audit entry not recorded", "action", e.Action, "error", err)
	}
}

// accountName is whose data this server holds.
func (s *Server) accountName() string {
	if s.Account == "" {
		return accounts.Owner
	}
	return s.Account
}

type auditAPI struct {
	replier
	log Auditor
}

func (h *auditAPI) routes() []route {
	if h.log == nil {
		return nil
	}
	return []route{
		{"GET /v1/audit", h.list, false},
		{"GET /v1/audit/verify", h.verify, false},
	}
}

// list shows entries, to admins only: the routes of members and of the
// owner's plain browser session leave it out.
func (h *auditAPI) list(w http.ResponseWriter, r *http.Request) {
	q := audit.Query{Account: r.URL.Query().Get("account"), Action: r.URL.Query().Get("action")}
	var err error
	if v := r.URL.Query().Get("before"); v != "" {
		if q.Before, err = strconv.ParseInt(v, 10, 64); err != nil || q.Before < 1 {
			h.fail(w, http.StatusBadRequest, "invalid_request", "before must be an entry's id")
			return
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if q.Limit, err = strconv.Atoi(v); err != nil || q.Limit < 1 {
			h.fail(w, http.StatusBadRequest, "invalid_request", "limit must be a positive number")
			return
		}
	}
	if !callerOf(r).Admin {
		h.fail(w, http.StatusForbidden, "forbidden", "the audit log is for admins")
		return
	}
	q.Limit = min(max(q.Limit, 0), 200)
	if q.Limit == 0 {
		q.Limit = 100
	}
	events, err := h.log.List(r.Context(), q)
	if err != nil {
		h.error(w, err)
		return
	}
	out := AuditList{Events: events, Actions: audit.Actions}
	if len(events) == q.Limit {
		out.Before = events[len(events)-1].ID
	}
	h.respond(w, http.StatusOK, out)
}

// verify checks the chain of hashes, for admins.
func (h *auditAPI) verify(w http.ResponseWriter, r *http.Request) {
	c, err := h.log.Verify(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, c)
}

// grantSummary says in a few words what grants allow, for the record.
func grantSummary(g accounts.Grants) string {
	notify := "off"
	if g.Notify {
		notify = "on"
	}
	return fmt.Sprintf("read %s; write %s; hosts %s; %d commands; notifications %s",
		listOrNone(g.Read), listOrNone(g.Write), listOrNone(g.Hosts), len(g.Commands), notify)
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
