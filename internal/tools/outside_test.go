package tools

import (
	"os"
	"slices"
	"strings"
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
	outside := []string{"recall_runs", "web_fetch", "http_request", "mail_list", "mail_read", "calendar_list"}
	r, _, _ := setup(t)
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
	if o, q := r.Guard(agent.Agent{}, "no_such_tool", `{}`); o || q {
		t.Error("an unknown tool is quiet or from outside")
	}
}

// A notification is quiet, unless it is also sent to the phone: then it
// leaves the Mac, and a run holding text from outside asks first.
func TestANotificationToThePhoneIsNotQuiet(t *testing.T) {
	r, a, _ := setup(t)
	a.Tools = append(a.Tools, "notify", "read_file")
	for args, want := range map[string]bool{
		`{"message":"hi"}`:               true,
		`{"message":"hi","phone":false}`: true,
		`{"message":"hi","phone":true}`:  false,
		`{"phone":true}`:                 false,
	} {
		if _, quiet := r.Guard(a, "notify", args); quiet != want {
			t.Errorf("%s: quiet %v", args, quiet)
		}
	}
	if outside, quiet := r.Guard(a, "read_file", `{"path":"notes/a.txt"}`); outside || !quiet {
		t.Errorf("read_file: outside %v, quiet %v", outside, quiet)
	}
}

// The Python SDK refuses a name it does not know, so it must know them all.
func TestThePythonSDKKnowsEveryBuiltInTool(t *testing.T) {
	source, err := os.ReadFile("../../sdk/python/aether/agent.py")
	if err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(string(source), "BUILTIN_TOOLS = (")
	list, _, _ = strings.Cut(list, ")")
	var known, have []string
	for _, line := range strings.Fields(list) {
		known = append(known, strings.Trim(line, `",`))
	}
	r, _, _ := setup(t)
	for _, tl := range r.tools {
		have = append(have, tl.Name)
	}
	slices.Sort(known)
	slices.Sort(have)
	if !slices.Equal(known, have) {
		t.Errorf("the SDK knows %v\nAether has %v", known, have)
	}
}
