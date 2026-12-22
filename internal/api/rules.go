package api

import (
	"net/http"
	"time"

	"aether/internal/audit"
	"aether/internal/rules"
)

// ruleStore is the part of the store that keeps rules.
type ruleStore interface {
	rules.Store
}

// RuleRequest is POST /v1/rules: a rule to make, or to renew for 30 days.
type RuleRequest struct {
	Tool  string `json:"tool"`
	Agent string `json:"agent,omitempty"`
	Host  string `json:"host,omitempty"`
}

// RuleList is GET /v1/rules.
type RuleList struct {
	Rules []rules.Rule `json:"rules"`
}

type ruleAPI struct {
	replier
	store   ruleStore
	builtin func(string) bool
	note    func(r *http.Request, e audit.Event)
	account string
}

func (h *ruleAPI) routes() []route {
	// Not browser routes: a rule grants what would otherwise be asked.
	return []route{
		{"GET /v1/rules", h.list, false},
		{"POST /v1/rules", h.put, false},
		{"DELETE /v1/rules/{id}", h.remove, false},
	}
}

func (h *ruleAPI) list(w http.ResponseWriter, r *http.Request) {
	all, err := h.store.ListRules(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	if all == nil {
		all = []rules.Rule{}
	}
	h.respond(w, http.StatusOK, RuleList{Rules: all})
}

func (h *ruleAPI) put(w http.ResponseWriter, r *http.Request) {
	var req RuleRequest
	if !h.decode(w, r, &req) {
		return
	}
	rule := rules.Rule{Tool: req.Tool, Agent: req.Agent, Host: req.Host}
	if err := rules.Check(&rule, h.builtin); err != nil {
		h.fail(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	now := time.Now().UTC()
	rule.CreatedAt, rule.Until = now, now.Add(rules.Life)
	saved, err := h.store.PutRule(r.Context(), rule)
	if err != nil {
		h.error(w, err)
		return
	}
	h.note(r, audit.Event{Account: h.account, Actor: callerOf(r).User, Action: audit.RuleMade, Detail: describeRule(saved)})
	h.respond(w, http.StatusOK, saved)
}

func (h *ruleAPI) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	all, err := h.store.ListRules(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	var gone *rules.Rule
	for i := range all {
		if all[i].ID == id {
			gone = &all[i]
		}
	}
	if gone == nil {
		h.fail(w, http.StatusNotFound, "not_found", "no such rule")
		return
	}
	if err := h.store.RemoveRule(r.Context(), id); err != nil {
		h.error(w, err)
		return
	}
	h.note(r, audit.Event{Account: h.account, Actor: callerOf(r).User, Action: audit.RuleRemoved, Detail: describeRule(*gone)})
	h.respond(w, http.StatusOK, map[string]string{"status": "removed"})
}

func describeRule(r rules.Rule) string {
	s := r.Tool
	if r.Host != "" {
		s += " on " + r.Host
	}
	if r.Agent != "" {
		s += " for " + r.Agent
	} else {
		s += " for any agent"
	}
	return s + ", until " + r.Until.Format("2 Jan 2006")
}

// builtinOf says whether a tool is one of Aether's own, for a runtime that
// can tell; otherwise no rule may be made.
func builtinOf(tools any) func(string) bool {
	if b, ok := tools.(interface{ Builtin(string) bool }); ok {
		return b.Builtin
	}
	return func(string) bool { return false }
}
