package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"aether/internal/agent"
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
	r, err := New(filepath.Join(base, "data"))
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
	return r.Invoke(context.Background(), a, name, args)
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
	if len(first) > maxToolOutput {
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

func TestArgumentsAndPermission(t *testing.T) {
	r, a, _ := setup(t)
	for _, args := range []string{`[]`, `{}`, `{"path":1}`, `{"path":"notes/a.txt","offset":"1"}`,
		`{"path":"notes/a.txt","offset":1.5}`, `{"path":"notes/a.txt","x":1}`, `{"path":"notes/a.txt"}{}`} {
		if err := r.Validate("read_file", args); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	if err := r.Validate("read_file", `{"path":"notes/a.txt","offset":null}`); err != nil {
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
	r.tools = []tool{{name: "list_files", timeout: 20 * time.Millisecond, maxOutput: 10,
		run: func(context.Context, agent.Agent, arguments) (string, error) {
			<-release
			return "", nil
		}}}
	if _, err := invoke(r, a, "list_files", `{}`); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("err = %v", err)
	}
}
