package execution_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"aether/internal/execution"
	"aether/internal/rules"
)

func ownTools(string) bool { return true }

func TestARuleLetsARoutineCallRunWithoutAsking(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		rule rules.Rule
		asks bool
	}{
		"for this agent":    {rules.Rule{Tool: "write_file", Agent: "writer"}, false},
		"for any agent":     {rules.Rule{Tool: "write_file"}, false},
		"for another agent": {rules.Rule{Tool: "write_file", Agent: "someone"}, true},
		"for another tool":  {rules.Rule{Tool: "make_folder"}, true},
		"ended":             {rules.Rule{Tool: "write_file", Until: time.Now().Add(-time.Minute)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWriter(t)
			r := c.rule
			r.CreatedAt = time.Now()
			if r.Until.IsZero() {
				r.Until = time.Now().Add(rules.Life)
			}
			saved, err := w.store.PutRule(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			w.engine.UseRules(&rules.Matcher{Store: w.store, Builtin: ownTools})
			got := w.run(t).State
			if c.asks {
				if got != execution.StateWaitingForApproval || w.writes.Load() != 0 {
					t.Fatalf("state %s, writes %d", got, w.writes.Load())
				}
				return
			}
			if got != execution.StateCompleted || w.content() != "hello\n" || w.writes.Load() != 1 {
				t.Fatalf("state %s, content %q", got, w.content())
			}
			// It is recorded as approved, by the rule, and the rule counts it.
			a := w.approval(t)
			if a.State != execution.ApprovalApproved || !strings.HasPrefix(a.Summary, "Allowed by your rule "+saved.ID) {
				t.Fatalf("approval %s %q", a.State, a.Summary)
			}
			all, _ := w.store.ListRules(ctx)
			if all[0].Uses != 1 {
				t.Fatalf("uses %d", all[0].Uses)
			}
		})
	}
}

// In a run that has read text from outside, an agent's call asks even when a
// rule covers it.
func TestNoRuleIsUsedInARunHoldingTextFromOutside(t *testing.T) {
	ctx := context.Background()
	f := withFiles(t, inTurn(call("read_file", `{"path":"notes/a.txt"}`), call("list_files", `{"path":"notes"}`)),
		func(inner execution.Tools) execution.Tools { return mailLike{inner} },
		execution.DefaultLimits(), "read_file", "list_files")
	if _, err := f.store.PutRule(ctx, rules.Rule{Tool: "list_files", CreatedAt: time.Now(), Until: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	f.engine.UseRules(&rules.Matcher{Store: f.store, Builtin: ownTools})
	if err := f.engine.Run(ctx, f.x.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, f.store, f.x.ID).State; got != execution.StateWaitingForApproval {
		t.Fatalf("state = %s", got)
	}
	if all, _ := f.store.ListRules(ctx); all[0].Uses != 0 {
		t.Fatal("the rule was used")
	}
}
