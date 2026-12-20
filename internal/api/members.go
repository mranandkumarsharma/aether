package api

import (
	"errors"
	"slices"

	"aether/internal/accounts"
	"aether/internal/ui"
	"aether/internal/workflow"
)

// What a member's agents and workflows may do. Every agent acts with this
// Mac account's permissions, whoever made it, so a member starts with nothing
// that reaches outside Aether: no folders, web sites, commands, skills, MCP
// servers, notifications, or Python tools, and no folder triggers. An admin
// grants more.

// memberTools are the tools that touch nothing outside the member's own data.
var memberTools = []string{"current_time", "recall", "recall_runs", "remember"}

// isMember says whether a caller is a member rather than the owner or an admin.
func isMember(who ui.Session) bool { return who.User != "" && who.User != accounts.Owner && !who.Admin }

var errMemberReach = errors.New("a member's agents may not use folders, web sites, commands, skills, MCP servers, " +
	"notifications, or Python tools until an admin allows them; they may remember things and tell the time")

// memberMayHave refuses, for a member, an agent that reaches outside Aether.
func memberMayHave(who ui.Session, req CreateAgentRequest) error {
	if !isMember(who) {
		return nil
	}
	reaches := len(req.AllowedPaths) > 0 || len(req.WritePaths) > 0 || len(req.PythonTools) > 0 || len(req.MCPTools) > 0 ||
		len(req.Hosts) > 0 || len(req.Commands) > 0 || req.CommandDir != "" || req.SkillsDir != "" || len(req.MCP) > 0
	for _, t := range req.Tools {
		if !slices.Contains(memberTools, t) {
			reaches = true
		}
	}
	if reaches {
		return errMemberReach
	}
	return nil
}

// memberMayTrigger refuses, for a member, a folder trigger: it would list the
// names of files on this Mac.
func memberMayTrigger(who ui.Session, triggers []workflow.Trigger) error {
	if !isMember(who) {
		return nil
	}
	for _, t := range triggers {
		if t.Type == workflow.TriggerFolder {
			return errors.New("a member's workflows may not watch folders until an admin allows it")
		}
	}
	return nil
}
