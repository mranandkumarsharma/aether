package api

import (
	"net/http"

	"aether/internal/audit"
	"aether/internal/execution"
	"aether/internal/rules"
)

func (h *runAPI) listApprovals(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := h.store.GetExecution(r.Context(), id); err != nil {
		h.error(w, err)
		return
	}
	approvals, err := h.store.ListApprovals(r.Context(), id)
	if err != nil {
		h.error(w, err)
		return
	}
	out := ApprovalList{Approvals: make([]Approval, 0, len(approvals))}
	agentName := ""
	if x, err := h.store.GetExecution(r.Context(), id); err == nil {
		if a, err := h.store.GetAgent(r.Context(), x.AgentID); err == nil {
			agentName = a.Name
		}
	}
	for _, a := range approvals {
		item := toApproval(a)
		if a.State == execution.ApprovalPending && agentName != "" {
			if rule, ok := rules.Suggest(agentName, a.ToolName, a.Arguments, builtinOf(h.tools)); ok {
				item.Rule = &RuleRequest{Tool: rule.Tool, Agent: rule.Agent, Host: rule.Host}
			}
		}
		out.Approvals = append(out.Approvals, item)
	}
	h.respond(w, http.StatusOK, out)
}

func (h *runAPI) decide(w http.ResponseWriter, r *http.Request) {
	var req DecisionRequest
	if !h.decode(w, r, &req) {
		return
	}
	// Only the exact words count; anything else decides nothing.
	if req.Decision != "approve" && req.Decision != "deny" {
		h.fail(w, http.StatusBadRequest, "invalid_request", `decision must be "approve" or "deny"`)
		return
	}
	a, err := h.engine.Decide(r.Context(), r.PathValue("id"), req.Decision == "approve")
	if err != nil {
		h.error(w, err)
		return
	}
	h.scheduler.Wake()
	action := audit.Denied
	if req.Decision == "approve" {
		action = audit.Approved
	}
	h.note(r, audit.Event{Account: h.account, Actor: callerOf(r).User, Action: action, Detail: a.ToolName + ": " + a.Summary})
	h.respond(w, http.StatusOK, toApproval(a))
}

func (h *runAPI) reconcile(w http.ResponseWriter, r *http.Request) {
	var req ReconcileRequest
	if !h.decode(w, r, &req) {
		return
	}
	if req.Outcome != "succeeded" && req.Outcome != "failed" {
		h.fail(w, http.StatusBadRequest, "invalid_request", `outcome must be "succeeded" or "failed"`)
		return
	}
	i, err := h.engine.Reconcile(r.Context(), r.PathValue("id"), req.Outcome == "succeeded")
	if err != nil {
		h.error(w, err)
		return
	}
	h.scheduler.Wake()
	h.respond(w, http.StatusOK, toInvocation(i))
}
