package tools

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/storage/sqlite"
)

type env struct {
	r    *Runtime
	base string
}

func newEnv(t *testing.T) env {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(base, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(context.Background(), filepath.Join(data, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	r, err := New(data, store)
	if err != nil {
		t.Fatal(err)
	}
	return env{r, base}
}

// agent prepares an agent as the API would.
func (e env) agent(t *testing.T, a agent.Agent) agent.Agent {
	t.Helper()
	a.Name = "tester"
	if err := e.r.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// call approves anything that needs it, with the precondition from its preview.
func (e env) call(t *testing.T, a agent.Agent, name, args string) (string, error) {
	t.Helper()
	ctx := context.Background()
	c := execution.Call{InvocationID: "tool_" + name, Name: name, Arguments: args}
	if _, _, ask, _ := e.r.Info(a, name); ask {
		_, pre, err := e.r.Preview(ctx, a, name, args)
		if err != nil {
			return "", err
		}
		c.Precondition = pre
	}
	return e.r.Invoke(ctx, a, c)
}

func TestEditFile(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.base, "docs")
	write(t, filepath.Join(dir, "a.txt"), "one\ntwo\ntwo\nthree\n")
	a := e.agent(t, agent.Agent{Tools: []string{"edit_file"}, WritePaths: []string{dir}})

	args := `{"path":"docs/a.txt","old_text":"three","new_text":"3"}`
	summary, _, err := e.r.Preview(context.Background(), a, "edit_file", args)
	if err != nil || !strings.Contains(summary, "-three\n+3") {
		t.Fatalf("preview = %q, %v", summary, err)
	}
	if _, err := e.call(t, a, "edit_file", args); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "one\ntwo\ntwo\n3\n" {
		t.Fatalf("content = %q", got)
	}
	if got := e.r.Observe(a, "edit_file", args); !strings.Contains(got, "appears to contain the edit") {
		t.Errorf("observe = %q", got)
	}
	for _, bad := range []string{
		`{"path":"docs/a.txt","old_text":"two","new_text":"x"}`,  // Not unique.
		`{"path":"docs/a.txt","old_text":"none","new_text":"x"}`, // Absent.
		`{"path":"docs/a.txt","old_text":"","new_text":"x"}`,
		`{"path":"docs/new.txt","old_text":"a","new_text":"x"}`,
	} {
		if _, err := e.call(t, a, "edit_file", bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestMemory(t *testing.T) {
	e := newEnv(t)
	a := e.agent(t, agent.Agent{Tools: []string{"recall", "remember"}})
	if _, _, ask, _ := e.r.Info(a, "remember"); !ask {
		t.Fatal("remember must need approval")
	}
	args := `{"fact":"The release day is 100% Friday_ish"}`
	for range 2 { // Repeating one invocation saves one fact.
		if _, err := e.call(t, a, "remember", args); err != nil {
			t.Fatal(err)
		}
	}
	out, err := e.call(t, a, "recall", `{"query":"100% friday_"}`)
	if err != nil || strings.Count(out, "fact:") != 1 {
		t.Fatalf("recall = %q, %v", out, err)
	}
	// Wildcards are matched literally, and other agents see nothing.
	if out, _ := e.call(t, a, "recall", `{"query":"r%y"}`); out != "[nothing found]" {
		t.Errorf("wildcard recall = %q", out)
	}
	other := a
	other.Name = "someone-else"
	if out, _ := e.call(t, other, "recall", `{}`); out != "[nothing found]" {
		t.Errorf("another agent recalled %q", out)
	}
}

func TestWebFetch(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "192.168.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "::ffff:127.0.0.1", "fd00::1"} {
		if public(net.ParseIP(ip)) {
			t.Errorf("%s counted as public", ip)
		}
	}
	if !public(net.ParseIP("93.184.216.34")) {
		t.Error("a public address was refused")
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, "https://elsewhere.test/", http.StatusFound)
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
		default:
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html><head><title>t</title></head><script>evil()</script><p>Hello &amp; welcome</p></html>")
		}
	}))
	defer server.Close()
	e := newEnv(t)
	// Send every host to the local test server; the real dialer refuses it.
	client := server.Client()
	transport := client.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.InsecureSkipVerify = true
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	e.r.web = &http.Client{Transport: transport}

	a := e.agent(t, agent.Agent{Tools: []string{"web_fetch"}, Options: agent.Options{Hosts: []string{"Docs.Example.com"}}})
	if _, _, ask, _ := e.r.Info(a, "web_fetch"); ask {
		t.Error("an agent with only web_fetch has nothing to leak")
	}
	out, err := e.call(t, a, "web_fetch", `{"url":"https://docs.example.com/page"}`)
	if err != nil || out != "Hello & welcome" {
		t.Fatalf("fetch = %q, %v", out, err)
	}
	for _, url := range []string{
		"http://docs.example.com/", "https://other.example.com/", "https://docs.example.com:8443/",
		"https://user@docs.example.com/", "https://docs.example.com.evil.test/", "file:///etc/passwd",
		"https://docs.example.com/away", "https://docs.example.com/binary",
	} {
		if out, err := e.call(t, a, "web_fetch", `{"url":"`+url+`"}`); err == nil {
			t.Errorf("fetched %s: %q", url, out)
		}
	}

	withFiles := e.agent(t, agent.Agent{Tools: []string{"web_fetch", "recall"}, Options: agent.Options{Hosts: []string{"docs.example.com"}}})
	if _, _, ask, _ := e.r.Info(withFiles, "web_fetch"); !ask {
		t.Error("an agent that can read private data must ask before fetching")
	}

	e.r.web = webClient()
	local := e.agent(t, agent.Agent{Tools: []string{"web_fetch"}, Options: agent.Options{Hosts: []string{"localtest.me"}}})
	if _, err := e.call(t, local, "web_fetch", `{"url":"https://localtest.me/"}`); err == nil {
		t.Error("reached a loopback address through a public name")
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGit(t *testing.T) {
	e := newEnv(t)
	repo := filepath.Join(e.base, "repo")
	write(t, filepath.Join(repo, "a.txt"), "visible\n")
	write(t, filepath.Join(repo, "sub", ".env"), "TOKEN=hidden-value\n")
	git(t, repo, "init", "-q")
	// A setting in the repository must not make Aether run a program.
	marker := filepath.Join(e.base, "ran")
	git(t, repo, "config", "diff.external", "touch "+marker)
	git(t, repo, "config", "core.fsmonitor", "touch "+marker)
	git(t, repo, "add", "-A", "-f")
	git(t, repo, "commit", "-qm", "first commit")
	// The setup above ran the planted setting itself; only Aether's calls count.
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	a := e.agent(t, agent.Agent{Tools: []string{"git_log", "git_show"}, AllowedPaths: []string{repo}})

	log, err := e.call(t, a, "git_log", `{"path":"repo"}`)
	if err != nil || !strings.Contains(log, "first commit") {
		t.Fatalf("log = %q, %v", log, err)
	}
	id := strings.Fields(log)[0]
	shown, err := e.call(t, a, "git_show", `{"path":"repo","commit":"`+id+`"}`)
	if err != nil || !strings.Contains(shown, "visible") || strings.Contains(shown, "hidden-value") {
		t.Fatalf("show = %q, %v", shown, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a repository setting ran a program")
	}
	for _, commit := range []string{"--output=/tmp/x", "HEAD", "main:sub/.env", ""} {
		if _, err := e.call(t, a, "git_show", `{"path":"repo","commit":"`+commit+`"}`); err == nil {
			t.Errorf("accepted %q", commit)
		}
	}
	// A folder inside the repository must not expose the rest of it.
	inner := e.agent(t, agent.Agent{Tools: []string{"git_log"}, AllowedPaths: []string{filepath.Join(repo, "sub")}})
	if _, err := e.call(t, inner, "git_log", `{"path":"sub"}`); err == nil {
		t.Error("read the parent repository")
	}
}

func TestRunCommand(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.base, "project")
	write(t, filepath.Join(dir, "f"), "x")
	t.Setenv("GROQ_API_KEY", "secret-value")
	a := e.agent(t, agent.Agent{Tools: []string{"run_command"}, Options: agent.Options{CommandDir: dir, Commands: []agent.Command{
		{Name: "check", Argv: []string{"/bin/sh", "-c", `echo "in $(basename "$PWD") [$GROQ_API_KEY]"; exit 3`}},
		{Name: "slow", Argv: []string{"/bin/sh", "-c", "sleep 30 & sleep 30"}},
	}}})

	out, err := e.call(t, a, "run_command", `{"name":"check"}`)
	if err != nil || out != "exit status 3\nin project []\n" {
		t.Fatalf("run = %q, %v", out, err)
	}
	if _, err := e.r.Invoke(context.Background(), a, execution.Call{Name: "run_command", Arguments: `{"name":"check"}`}); err == nil {
		t.Error("ran without approval")
	}
	for _, args := range []string{`{"name":"rm"}`, `{"name":"check","args":"-rf"}`} {
		if _, err := e.call(t, a, "run_command", args); err == nil {
			t.Errorf("accepted %s", args)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, pre, err := e.r.Preview(ctx, a, "run_command", `{"name":"slow"}`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.r.Invoke(ctx, a, execution.Call{Name: "run_command", Arguments: `{"name":"slow"}`, Precondition: pre})
	if !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Fatalf("timeout = %v", err)
	}

	// Writing where commands run would let a model write code and execute it.
	writer := agent.Agent{WritePaths: []string{dir}}
	if err := Overlaps(writer.WritePaths, CodeDirs(a)); err == nil {
		t.Error("write access to the command folder was allowed")
	}
}

func TestSkillPacks(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.base, "skills")
	write(t, filepath.Join(dir, "review", "SKILL.md"), "# Review\nHow to review a change.\n\nRead it twice.\n")
	write(t, filepath.Join(e.base, "secret", "SKILL.md"), "secret")
	if err := os.Symlink(filepath.Join(e.base, "secret"), filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	a := e.agent(t, agent.Agent{Tools: []string{"load_skill"}, Options: agent.Options{SkillsDir: dir}})

	defs := e.r.Definitions(a)
	if len(defs) != 1 || !strings.Contains(defs[0].Description, "review (How to review a change.)") || strings.Contains(defs[0].Description, dir) {
		t.Fatalf("definition = %+v", defs)
	}
	out, err := e.call(t, a, "load_skill", `{"name":"review"}`)
	if err != nil || !strings.Contains(out, "Read it twice.") {
		t.Fatalf("load = %q, %v", out, err)
	}
	for _, name := range []string{"linked", "../secret", "none"} {
		if out, err := e.call(t, a, "load_skill", `{"name":"`+name+`"}`); err == nil {
			t.Errorf("loaded %q: %q", name, out)
		}
	}
}

func TestSettingsMustMatchTools(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(e.base, "d")
	write(t, filepath.Join(dir, "f"), "x")
	sh := []agent.Command{{Name: "a", Argv: []string{"/bin/sh"}}}
	cases := map[string]agent.Agent{
		"web without hosts":      {Tools: []string{"web_fetch"}},
		"hosts without web":      {Options: agent.Options{Hosts: []string{"a.com"}}},
		"ip as host":             {Tools: []string{"web_fetch"}, Options: agent.Options{Hosts: []string{"127.0.0.1"}}},
		"single label host":      {Tools: []string{"web_fetch"}, Options: agent.Options{Hosts: []string{"localhost"}}},
		"url as host":            {Tools: []string{"web_fetch"}, Options: agent.Options{Hosts: []string{"https://a.com"}}},
		"command without folder": {Tools: []string{"run_command"}, Options: agent.Options{Commands: sh}},
		"relative program":       {Tools: []string{"run_command"}, Options: agent.Options{CommandDir: dir, Commands: []agent.Command{{Name: "a", Argv: []string{"sh"}}}}},
		"empty skills":           {Tools: []string{"load_skill"}, Options: agent.Options{SkillsDir: dir}},
		"edit without folder":    {Tools: []string{"edit_file"}},
	}
	for name, a := range cases {
		if err := e.r.Prepare(&a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
