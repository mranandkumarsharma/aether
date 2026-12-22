package tools

import (
	"slices"
	"testing"

	"aether/internal/agent"
)

// TestEveryToolSaysWhetherItIsQuietAndWhereItsTextComesFrom keeps the lists
// deliberate: a new tool is neither quiet nor from outside until it is put
// here. Quiet tools change nothing and send nothing off this Mac, so they run
// by themselves while a run holds text from outside; every other call asks.
func TestEveryToolSaysWhetherItIsQuietAndWhereItsTextComesFrom(t *testing.T) {
	quiet := []string{"list_files", "find_files", "read_file", "search_files", "recall", "recall_runs", "git_log",
		"git_show", "load_skill", "current_time", "notify", "run_python", "search_index", "reminders_list",
		"calendar_list", "calendar_free", "mail_list", "mail_read", "speak"}
	outside := []string{"recall_runs", "web_fetch", "http_request", "mail_list", "mail_read"}
	r, a, _ := setup(t)
	var gotQuiet, gotOutside []string
	for _, tl := range r.tools {
		if tl.Quiet {
			gotQuiet = append(gotQuiet, tl.Name)
			if !tl.ReadOnly {
				t.Errorf("%s changes something, so it cannot be quiet", tl.Name)
			}
		}
		if tl.Outside {
			gotOutside = append(gotOutside, tl.Name)
		}
		if o, q := r.Guard(a, tl.Name); o != tl.Outside || q != tl.Quiet {
			t.Errorf("Guard(%s) = %v, %v", tl.Name, o, q)
		}
	}
	slices.Sort(quiet)
	slices.Sort(gotQuiet)
	slices.Sort(outside)
	slices.Sort(gotOutside)
	if !slices.Equal(quiet, gotQuiet) {
		t.Errorf("quiet tools %v, want %v", gotQuiet, quiet)
	}
	if !slices.Equal(outside, gotOutside) {
		t.Errorf("tools from outside %v, want %v", gotOutside, outside)
	}
	if o, q := r.Guard(agent.Agent{}, "no_such_tool"); o || q {
		t.Error("an unknown tool is quiet or from outside")
	}
}
