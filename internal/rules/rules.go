// Package rules lets routine calls run without asking: a person allows a tool
// (for one agent or any, and for web_fetch and open_link one site) for 30
// days, and a call it covers is approved as if they had said yes.
//
// Sending and deleting never have a rule, nor tools Aether does not vouch
// for (MCP servers', agents' own Python tools): those ask every time. The
// engine does not use a rule for an agent's call in a run that holds text
// from outside; that is its decision, not this package's.
package rules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Life is how long a rule lasts; making it again renews it.
const Life = 30 * 24 * time.Hour

// Rule allows one tool without asking.
type Rule struct {
	ID string `json:"id"`
	// Tool is the tool allowed; Agent, when set, the only agent it is
	// allowed for; Host, for web_fetch and open_link, the only site.
	Tool      string    `json:"tool"`
	Agent     string    `json:"agent,omitempty"`
	Host      string    `json:"host,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Until     time.Time `json:"until"`
	Uses      int       `json:"uses"`
	LastUsed  time.Time `json:"last_used,omitzero"`
}

// Store keeps rules.
type Store interface {
	// PutRule adds a rule, or renews the one with the same tool, agent and
	// host, and gives it.
	PutRule(ctx context.Context, r Rule) (Rule, error)
	ListRules(ctx context.Context) ([]Rule, error)
	RemoveRule(ctx context.Context, id string) error
	RuleUsed(ctx context.Context, id string, at time.Time) error
}

// ErrNotAllowed is why a rule may not be made.
var ErrNotAllowed = errors.New("no rule may be made for this")

// never are the tools that send something away or delete something.
var never = map[string]bool{
	"mail_send": true, "calendar_delete": true, "trash_file": true, "run_command": true, "http_request": true,
}

// bySite are the tools whose rules name a site.
var bySite = map[string]bool{"web_fetch": true, "open_link": true}

// Check says whether a rule may be made, and tidies it. builtin says whether
// a tool is one of Aether's own.
func Check(r *Rule, builtin func(string) bool) error {
	r.Tool, r.Agent = strings.TrimSpace(r.Tool), strings.TrimSpace(r.Agent)
	r.Host = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(r.Host)), "www.")
	switch {
	case r.Tool == "" || !builtin(r.Tool):
		return fmt.Errorf("%w: %q is not one of Aether's own tools", ErrNotAllowed, r.Tool)
	case never[r.Tool]:
		return fmt.Errorf("%w: %s sends something away or deletes something, so it asks every time", ErrNotAllowed, r.Tool)
	case bySite[r.Tool] && r.Host == "":
		return fmt.Errorf("%w: a rule for %s names one site, such as github.com", ErrNotAllowed, r.Tool)
	case !bySite[r.Tool] && r.Host != "":
		return fmt.Errorf("%w: only web_fetch and open_link rules name a site", ErrNotAllowed)
	case r.Host != "" && (strings.ContainsAny(r.Host, "/:@ *") || !strings.Contains(r.Host, ".")):
		return fmt.Errorf("%w: %q is not a site's name, such as github.com", ErrNotAllowed, r.Host)
	case len(r.Agent) > 64 || len(r.Host) > 253:
		return fmt.Errorf("%w: too long", ErrNotAllowed)
	}
	return nil
}

// Matcher finds the rule that covers a call.
type Matcher struct {
	Store   Store
	Builtin func(string) bool
	// Now is the time; tests replace it.
	Now func() time.Time
}

// Allow gives the ID of a live rule that covers an agent's call of a tool
// with these arguments, and counts its use; "" if none does.
func (m *Matcher) Allow(ctx context.Context, agent, tool, arguments string) (string, error) {
	if never[tool] || !m.Builtin(tool) {
		return "", nil
	}
	host := ""
	if bySite[tool] {
		if host = siteOf(arguments); host == "" {
			return "", nil
		}
	}
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	all, err := m.Store.ListRules(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range all {
		if r.Tool != tool || (r.Agent != "" && r.Agent != agent) || !now.Before(r.Until) || r.Host != host {
			continue
		}
		return r.ID, m.Store.RuleUsed(ctx, r.ID, now)
	}
	return "", nil
}

// Suggest is the rule that would cover a call of tool with these arguments
// for one agent, if one may be made: for web_fetch and open_link, the site
// called.
func Suggest(agent, tool, arguments string, builtin func(string) bool) (Rule, bool) {
	r := Rule{Tool: tool, Agent: agent}
	if bySite[tool] {
		r.Host = siteOf(arguments)
	}
	return r, Check(&r, builtin) == nil
}

// siteOf is the site a call's url names, without www., or "".
func siteOf(arguments string) string {
	var args struct {
		URL string `json:"url"`
	}
	if json.Unmarshal([]byte(arguments), &args) != nil || args.URL == "" {
		return ""
	}
	u, err := url.Parse(args.URL)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
