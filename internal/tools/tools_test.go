package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

// The limits these tests expect, as a model would experience them.
const (
	readChunk     = 6 << 10
	maxMatches    = 20
	maxWriteBytes = 12 << 10
	absent        = "absent"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (*Runtime, agent.Agent, string) {
	t.Helper()
	base := t.TempDir()
	notes := filepath.Join(base, "notes")
	write(t, filepath.Join(notes, "a.txt"), "alpha")
	write(t, filepath.Join(notes, "sub", "b.txt"), "beta")
	write(t, filepath.Join(notes, ".env"), "TOKEN=hidden")
	write(t, filepath.Join(notes, "binary"), "a\x00b")
	write(t, filepath.Join(base, "outside.txt"), "outside")
	write(t, filepath.Join(base, "data", "token"), "t")
	for link, target := range map[string]string{
		"out-link": filepath.Join(base, "outside.txt"),
		"env-link": ".env",
		"dir-link": "sub",
	} {
		if err := os.Symlink(target, filepath.Join(notes, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := syscall.Mkfifo(filepath.Join(notes, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := New(filepath.Join(base, "data"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Tools: []string{"list_files", "read_file"}, AllowedPaths: []string{notes}}
	if err := r.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	return r, a, base
}

func invoke(r *Runtime, a agent.Agent, name, args string) (string, error) {
	return r.Invoke(context.Background(), a, execution.Call{Name: name, Arguments: args})
}

func TestReadAndList(t *testing.T) {
	r, a, _ := setup(t)
	if out, err := invoke(r, a, "read_file", `{"path":"notes/sub/b.txt"}`); err != nil || out != "beta" {
		t.Fatalf("read = %q, %v", out, err)
	}
	out, err := invoke(r, a, "list_files", `{"path":"notes"}`)
	if err != nil {
		t.Fatal(err)
	}
	if want := "a.txt (5 bytes)\nbinary (3 bytes)\nsub/"; out != want {
		t.Fatalf("list = %q, want %q", out, want)
	}
	if out, err := invoke(r, a, "list_files", ``); err != nil || out != "notes/" {
		t.Fatalf("list roots = %q, %v", out, err)
	}
}

func TestPathsThatAreRefused(t *testing.T) {
	r, a, base := setup(t)
	for _, p := range []string{
		"notes/.env", "notes/../outside.txt", "../outside.txt", filepath.Join(base, "outside.txt"),
		"notes/out-link", "notes/env-link", "notes/dir-link/b.txt", "notes/pipe",
		"notes/binary", "notes/sub", "other/a.txt", "notes//a.txt", "data/token", "",
	} {
		args := `{"path":"` + p + `"}`
		if out, err := invoke(r, a, "read_file", args); err == nil {
			t.Errorf("read %q returned %q", p, out)
		} else if strings.Contains(err.Error(), base) {
			t.Errorf("error for %q reveals a local path: %v", p, err)
		}
	}
}

func TestRootReplacedByLink(t *testing.T) {
	r, a, base := setup(t)
	notes := a.AllowedPaths[0]
	if err := os.Rename(notes, notes+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "data"), notes); err != nil {
		t.Fatal(err)
	}
	if out, err := invoke(r, a, "read_file", `{"path":"notes/token"}`); err == nil {
		t.Fatalf("read %q through a replaced folder", out)
	}
}

func TestLargeFileIsReadInChunks(t *testing.T) {
	r, a, _ := setup(t)
	// Two-byte characters, offset by one, force a mid-character chunk edge.
	content := "x" + strings.Repeat("é", readChunk)
	write(t, filepath.Join(a.AllowedPaths[0], "big.txt"), content)
	first, err := invoke(r, a, "read_file", `{"path":"notes/big.txt"}`)
	if err != nil {
		t.Fatal(err)
	}
	body, note, found := strings.Cut(first, "\n[")
	if !found || !utf8.ValidString(body) || !strings.HasPrefix(content, body) || len(body) > readChunk {
		t.Fatalf("bad first chunk: %d bytes, note %q", len(body), note)
	}
	if len(first) > toolkit.MaxOutput {
		t.Fatalf("output is %d bytes", len(first))
	}
	if _, err := invoke(r, a, "read_file", `{"path":"notes/big.txt","offset":-1}`); err == nil {
		t.Error("accepted a negative offset")
	}
	rest, err := invoke(r, a, "read_file", `{"path":"notes/big.txt","offset":12000}`)
	if err != nil || !utf8.ValidString(rest) {
		t.Fatalf("offset read: %v", err)
	}
}

func TestSearch(t *testing.T) {
	r, a, base := setup(t)
	a.Tools = append(a.Tools, "search_files")
	write(t, filepath.Join(a.AllowedPaths[0], "sub", "long.txt"),
		"first line\n"+strings.Repeat("é", 500)+" Needle here\n")

	out, err := invoke(r, a, "search_files", `{"query":"needle"}`)
	if err != nil || !strings.HasPrefix(out, "notes/sub/long.txt (offset 11): ") || !strings.Contains(out, "Needle here") {
		t.Fatalf("search = %q, %v", out, err)
	}
	if out, err := invoke(r, a, "search_files", `{"query":"BETA","path":"notes/sub/b.txt"}`); err != nil ||
		out != "notes/sub/b.txt (offset 0): beta" {
		t.Fatalf("single file = %q, %v", out, err)
	}
	// Hidden files and link targets outside the folder are never searched.
	for _, q := range []string{"hidden", "outside"} {
		if out, err := invoke(r, a, "search_files", `{"query":"`+q+`"}`); err != nil || out != "[no matches]" {
			t.Errorf("search %q = %q, %v", q, out, err)
		}
	}
	for _, args := range []string{`{"query":""}`, `{"query":"a","path":"notes/.env"}`,
		`{"query":"a","path":"` + base + `"}`, `{"query":"a","path":"notes/dir-link"}`} {
		if out, err := invoke(r, a, "search_files", args); err == nil {
			t.Errorf("search %s returned %q", args, out)
		}
	}

	write(t, filepath.Join(a.AllowedPaths[0], "many.txt"), strings.Repeat("repeat me\n", 100))
	out, err = invoke(r, a, "search_files", `{"query":"repeat"}`)
	if err != nil || strings.Count(out, "(offset ") != maxMatches ||
		!strings.HasSuffix(out, "\n[the first 20 of 100 lines; use a narrower query or path to see others]") {
		t.Fatalf("capped search = %q, %v", out, err)
	}
}

// A model often searches for several words that stand apart in a line. "No
// matches" would tell it that they are not there.
func TestSearchForWordsThatStandApart(t *testing.T) {
	r, a, _ := setup(t)
	a.Tools = append(a.Tools, "search_files")
	log := filepath.Join(a.AllowedPaths[0], "app.log")
	write(t, log, "14 Nov 09:12 ERROR E42 upload\n14 Nov 09:13 INFO saved\n15 Nov 10:00 ERROR E42 upload\n")
	search := func(query string) string {
		t.Helper()
		out, err := invoke(r, a, "search_files", `{"query":"`+query+`","path":"notes/app.log"}`)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const apart = "[no line has exactly this text; these have all of its words]\n"
	if got := search("e42  14 nov"); got != apart+"notes/app.log (offset 0): 14 Nov 09:12 ERROR E42 upload" {
		t.Errorf("words apart = %q", got)
	}
	// Lines with the whole text win over lines that have its words.
	if got := search("ERROR E42"); strings.Contains(got, "[") || strings.Count(got, "\n") != 1 {
		t.Errorf("exact text = %q", got)
	}
	if got := search("E42 saved"); got != "[no matches: no line has all of these words. Lines with each: e42 2, saved 1]" {
		t.Errorf("words never together = %q", got)
	}
	if got := search("otter heron"); got != "[no matches]" {
		t.Errorf("words that are nowhere = %q", got)
	}
	write(t, log, strings.Repeat("14 Nov ERROR E42\n", 37))
	if got := search("nov e42"); !strings.HasPrefix(got, apart) || strings.Count(got, "(offset ") != maxMatches ||
		!strings.HasSuffix(got, "\n[the first 20 of 37 lines; use a narrower query or path to see others]") {
		t.Errorf("many lines with the words = %q", got)
	}
}

func TestArgumentsAndPermission(t *testing.T) {
	r, a, _ := setup(t)
	for _, args := range []string{`[]`, `{}`, `{"path":1}`, `{"path":"notes/a.txt","offset":"1"}`,
		`{"path":"notes/a.txt","offset":1.5}`, `{"path":"notes/a.txt","x":1}`, `{"path":"notes/a.txt"}{}`} {
		if err := r.Validate(a, "read_file", args); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	if err := r.Validate(a, "read_file", `{"path":"notes/a.txt","offset":null}`); err != nil {
		t.Error(err)
	}
	a.Tools = []string{"list_files"}
	if _, err := invoke(r, a, "read_file", `{"path":"notes/a.txt"}`); err == nil {
		t.Error("ran a tool the agent is not allowed to use")
	}
}

func TestAllowedPathRules(t *testing.T) {
	r, _, base := setup(t)
	write(t, filepath.Join(base, "x", "notes", "f"), "f")
	write(t, filepath.Join(base, ".hidden", "f"), "f")
	cases := map[string][]string{
		"relative":          {"notes"},
		"filesystem root":   {"/"},
		"contains data":     {base},
		"the data":          {filepath.Join(base, "data")},
		"hidden":            {filepath.Join(base, ".hidden")},
		"a file":            {filepath.Join(base, "outside.txt")},
		"same folder names": {filepath.Join(base, "notes"), filepath.Join(base, "x", "notes")},
	}
	for name, paths := range cases {
		a := agent.Agent{Tools: []string{"read_file"}, AllowedPaths: paths}
		if err := r.Prepare(&a); err == nil {
			t.Errorf("%s: accepted %v", name, paths)
		}
	}
}

func TestToolTimeout(t *testing.T) {
	r, a, _ := setup(t)
	release := make(chan struct{})
	defer close(release)
	r.tools = []toolkit.Tool{{Name: "list_files", Timeout: 20 * time.Millisecond, MaxOutput: 10,
		ReadOnly: true,
		Run: func(context.Context, agent.Agent, toolkit.Args, execution.Call) (string, error) {
			<-release
			return "", nil
		}}}
	if _, err := invoke(r, a, "list_files", `{}`); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("err = %v", err)
	}
}

// A mistake in one tool must not stop Aether and every other run.
func TestAToolThatPanicsFailsItsCallOnly(t *testing.T) {
	r, a, _ := setup(t)
	broken := func(name string, readOnly bool) toolkit.Tool {
		return toolkit.Tool{
			Name: name, Version: "1", Description: "x", ReadOnly: readOnly, Timeout: time.Second, MaxOutput: 100,
			Run: func(context.Context, agent.Agent, toolkit.Args, execution.Call) (string, error) {
				var none []string
				return none[1], nil
			},
			Preview: func(agent.Agent, toolkit.Args) (string, string, error) { panic("no summary") },
		}
	}
	r.tools = append(r.tools, broken("reads", true), broken("changes", false))
	a.Tools = append(a.Tools, "reads", "changes")
	if _, err := invoke(r, a, "reads", "{}"); err == nil || errors.Is(err, execution.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "index out of range") {
		t.Errorf("a tool that reads: %v", err)
	}
	// It may have changed something before it stopped: a person is asked.
	if _, err := r.Invoke(context.Background(), a, execution.Call{Name: "changes", Arguments: "{}", Precondition: "seen"}); !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Errorf("a tool that changes: %v", err)
	}
	if _, _, err := r.Preview(context.Background(), a, "changes", "{}"); err == nil {
		t.Error("a summary that failed was given")
	}
}
