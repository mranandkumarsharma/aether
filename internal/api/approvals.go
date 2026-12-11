package api

import (
	"net/http"
)

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.Store.GetExecution(r.Context(), id); err != nil {
		s.error(w, err)
		return
	}
	approvals, err := s.Store.ListApprovals(r.Context(), id)
	if err != nil {
		s.error(w, err)
		return
	}
	out := ApprovalList{Approvals: make([]Approval, 0, len(approvals))}
	for _, a := range approvals {
		out.Approvals = append(out.Approvals, toApproval(a))
	}
	s.respond(w, http.StatusOK, out)
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var req DecisionRequest
	if !s.decode(w, r, &req) {
		return
	}
	// Only the exact words count; anything else decides nothing.
	if req.Decision != "approve" && req.Decision != "deny" {
		s.fail(w, http.StatusBadRequest, "invalid_request", `decision must be "approve" or "deny"`)
		return
	}
	a, err := s.Engine.Decide(r.Context(), r.PathValue("id"), req.Decision == "approve")
	if err != nil {
		s.error(w, err)
		return
	}
	s.Scheduler.Wake()
	s.respond(w, http.StatusOK, toApproval(a))
}

func (s *Server) reconcile(w http.ResponseWriter, r *http.Request) {
	var req ReconcileRequest
	if !s.decode(w, r, &req) {
		return
	}
	if req.Outcome != "succeeded" && req.Outcome != "failed" {
		s.fail(w, http.StatusBadRequest, "invalid_request", `outcome must be "succeeded" or "failed"`)
		return
	}
	i, err := s.Engine.Reconcile(r.Context(), r.PathValue("id"), req.Outcome == "succeeded")
	if err != nil {
		s.error(w, err)
		return
	}
	s.Scheduler.Wake()
	s.respond(w, http.StatusOK, toInvocation(i))
}
