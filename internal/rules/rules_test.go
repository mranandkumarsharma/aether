package rules

import (
	"context"
	"errors"
	"testing"
	"time"
)

type memory struct {
	all  []Rule
	used map[string]int
}

func (m *memory) PutRule(_ context.Context, r Rule) (Rule, error) {
	m.all = append(m.all, r)
	return r, nil
}
func (m *memory) ListRules(context.Context) ([]Rule, error) { return m.all, nil }
func (m *memory) RemoveRule(context.Context, string) error  { return nil }
func (m *memory) RuleUsed(_ context.Context, id string, _ time.Time) error {
	m.used[id]++
	return nil
}

func own(tool string) bool { return tool != "box__note" }

func TestWhichRulesMayBeMade(t *testing.T) {
	for _, c := range []struct {
		rule Rule
		ok   bool
	}{
		{Rule{Tool: "notes_add"}, true},
		{Rule{Tool: "write_file", Agent: "helper"}, true},
		{Rule{Tool: "web_fetch", Host: "WWW.GitHub.com"}, true},
		{Rule{Tool: "web_fetch"}, false},
		{Rule{Tool: "web_fetch", Host: "github.com/trending"}, false},
		{Rule{Tool: "web_fetch", Host: "*.github.com"}, false},
		{Rule{Tool: "web_fetch", Host: "localhost"}, false},
		{Rule{Tool: "notes_add", Host: "github.com"}, false},
		{Rule{Tool: "mail_send"}, false},
		{Rule{Tool: "calendar_delete"}, false},
		{Rule{Tool: "trash_file"}, false},
		{Rule{Tool: "run_command"}, false},
		{Rule{Tool: "http_request"}, false},
		{Rule{Tool: "box__note"}, false},
		{Rule{Tool: ""}, false},
	} {
		r := c.rule
		err := Check(&r, own)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrNotAllowed)) {
			t.Errorf("%+v: %v", c.rule, err)
		}
	}
	r := Rule{Tool: "web_fetch", Host: " WWW.GitHub.com "}
	if Check(&r, own); r.Host != "github.com" {
		t.Errorf("host %q", r.Host)
	}
}

func TestARuleCoversOnlyItsToolAgentAndSite(t *testing.T) {
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	m := &memory{used: map[string]int{}, all: []Rule{
		{ID: "r1", Tool: "web_fetch", Host: "github.com", Until: now.Add(time.Hour)},
		{ID: "r2", Tool: "notes_add", Agent: "helper", Until: now.Add(time.Hour)},
		{ID: "r3", Tool: "reminders_add", Until: now.Add(-time.Second)},
		// Made by hand in the database: still never used.
		{ID: "r4", Tool: "mail_send", Until: now.Add(time.Hour)},
		{ID: "r5", Tool: "box__note", Until: now.Add(time.Hour)},
	}}
	match := &Matcher{Store: m, Builtin: own, Now: func() time.Time { return now }}
	for _, c := range []struct{ agent, tool, args, want string }{
		{"any", "web_fetch", `{"url":"https://github.com/trending"}`, "r1"},
		{"any", "web_fetch", `{"url":"https://www.github.com/x"}`, "r1"},
		{"any", "web_fetch", `{"url":"https://gist.github.com/x"}`, ""},
		{"any", "web_fetch", `{"url":"https://github.com.evil.example/x"}`, ""},
		{"any", "web_fetch", `{"url":"https://user@github.com/x"}`, ""},
		{"any", "web_fetch", `not json`, ""},
		{"helper", "notes_add", `{"title":"x"}`, "r2"},
		{"other", "notes_add", `{"title":"x"}`, ""},
		{"any", "reminders_add", `{"title":"x"}`, ""},
		{"any", "mail_send", `{"to":"a@b.c"}`, ""},
		{"any", "box__note", `{}`, ""},
	} {
		got, err := match.Allow(context.Background(), c.agent, c.tool, c.args)
		if err != nil || got != c.want {
			t.Errorf("%s %s %s: %q %v, want %q", c.agent, c.tool, c.args, got, err, c.want)
		}
	}
	if m.used["r1"] != 2 || m.used["r2"] != 1 {
		t.Errorf("used %v", m.used)
	}
}
