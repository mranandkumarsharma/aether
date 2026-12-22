package api

import (
	"context"
	"errors"

	"aether/internal/accounts"
	"aether/internal/ui"
	"aether/internal/workflow"
)

// What a member's agents and workflows may reach. Every agent acts with this
// Mac account's permissions, whoever made it, so a member's agents reach only
// what an admin granted: the daemon sets each member's tool runtime a ceiling
// that checks every agent when it is registered and before every tool call
// (accounts.Grants.Allow). Some things are never a member's.

// isMember says whether a caller is a member rather than the owner or an admin.
func isMember(who ui.Session) bool { return who.User != "" && who.User != accounts.Owner && !who.Admin }

// memberMayHave refuses, for a member, what no grant gives: Python tools,
// which are code, and MCP servers, which are programs only admins add.
func memberMayHave(who ui.Session, req CreateAgentRequest) error {
	if !isMember(who) {
		return nil
	}
	if len(req.PythonTools) > 0 || len(req.MCPTools) > 0 || len(req.MCP) > 0 {
		return errors.New("Python tools and MCP servers are for admins")
	}
	return nil
}

// memberMayTrigger refuses, for a member, a folder trigger outside the folders
// an admin granted: it would list the names of files on this Mac; and a mail
// trigger, which would read this Mac's mail.
func (h *workflowAPI) memberMayTrigger(ctx context.Context, who ui.Session, triggers []workflow.Trigger) error {
	if !isMember(who) {
		return nil
	}
	var grants accounts.Grants
	if h.grantsOf != nil {
		g, err := h.grantsOf(ctx, who.User)
		if err != nil {
			return err
		}
		grants = g
	}
	for _, t := range triggers {
		if t.Type == workflow.TriggerMail {
			return errors.New("mail triggers are for admins: they read this Mac's mail")
		}
		if t.Type == workflow.TriggerFolder {
			if err := grants.AllowFolder(t.Folder); err != nil {
				return err
			}
		}
	}
	return nil
}
