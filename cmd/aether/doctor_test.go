package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aether/internal/agent"
	"aether/internal/api"
	"aether/internal/mcp"
)

func TestDoctorSaysWhatToFix(t *testing.T) {
	// Stand-in keys, so that the real Keychain is never read.
	t.Setenv("GROQ_API_KEY", "gsk_not_a_real_key")
	t.Setenv("GEMINI_API_KEY", "not-a-real-key")

	missing := filepath.Join(t.TempDir(), "nothing-here")
	t.Setenv("AETHER_HOME", missing)
	var out bytes.Buffer
	if err := doctor(context.Background(), &out); err == nil || !strings.Contains(out.String(), "./scripts/start.sh") {
		t.Errorf("no data folder: %v\n%s", err, out.String())
	}

	// A private folder with no daemon: it says so, and still looks at the keys.
	home, err := os.MkdirTemp("/tmp", "ae-doc.")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("AETHER_HOME", home)
	out.Reset()
	err = doctor(context.Background(), &out)
	text := out.String()
	if err == nil || !strings.Contains(text, "Aether is not answering") || !strings.Contains(text, "Groq has a key") {
		t.Errorf("no daemon: %v\n%s", err, text)
	}
	if strings.Contains(text, "gsk_not_a_real_key") {
		t.Error("a key was printed")
	}
}

func TestDoctorLooksAtAgentsAndServers(t *testing.T) {
	dir := t.TempDir()
	good := api.Agent{Name: "fine", AllowedPaths: []string{dir}}
	if f := checkAgent(good); len(f) != 1 || !f[0].ok {
		t.Errorf("a sound agent: %+v", f)
	}
	file := filepath.Join(dir, "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := api.Agent{Name: "broken", AllowedPaths: []string{filepath.Join(dir, "gone")}, WritePaths: []string{file},
		PythonTools: []agent.CustomTool{{Name: "py", Python: "/no/such/python3"}}}
	f := checkAgent(broken)
	if len(f) != 3 || f[0].ok || f[1].ok || f[2].ok {
		t.Fatalf("a broken agent: %+v", f)
	}
	if !strings.Contains(f[0].what, "is missing") || !strings.Contains(f[1].what, "not a folder") || !strings.Contains(f[2].what, "cannot be found") {
		t.Errorf("findings: %+v", f)
	}
	if s := checkServer(mcp.Server{Name: "ok", Argv: []string{"/bin/sh"}}); !s.ok {
		t.Errorf("a server that is there: %+v", s)
	}
	if s := checkServer(mcp.Server{Name: "gone", Argv: []string{"/no/such/server"}}); s.ok || s.fix == "" {
		t.Errorf("a missing server: %+v", s)
	}
	if s := checkServer(mcp.Server{Name: "npx", Argv: []string{"surely-not-a-program-here"}}); s.ok || !strings.Contains(s.fix, "Node") {
		t.Errorf("a program not on PATH: %+v", s)
	}
	if err := problems([]finding{{ok: true}, {ok: false}, {ok: false}}); err == nil || err.Error() != "2 things to fix" {
		t.Errorf("problems = %v", err)
	}
}
