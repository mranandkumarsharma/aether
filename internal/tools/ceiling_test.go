package tools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
)

// A ceiling limits agents beyond their own definition: it refuses one that
// asks for too much when it is registered, and stops calls the moment it
// changes, for agents made before.
func TestTheCeilingLimitsAgentsNowAndLater(t *testing.T) {
	r, a, base := setup(t)
	var mu sync.Mutex
	allowed := true
	r.Ceiling = func(agent.Agent) error {
		mu.Lock()
		defer mu.Unlock()
		if !allowed {
			return errors.New("an admin has not allowed the folder")
		}
		return nil
	}
	if out, err := invoke(r, a, "read_file", `{"path":"notes/a.txt"}`); err != nil || out != "alpha" {
		t.Fatalf("read = %q, %v", out, err)
	}

	mu.Lock()
	allowed = false
	mu.Unlock()
	if _, err := invoke(r, a, "read_file", `{"path":"notes/a.txt"}`); err == nil || !strings.Contains(err.Error(), "not allowed now") {
		t.Fatalf("a call after the grant was taken away: %v", err)
	}
	if err := r.Validate(a, "read_file", `{"path":"notes/a.txt"}`); err == nil {
		t.Error("a call was validated after the grant was taken away")
	}
	other := agent.Agent{Tools: []string{"read_file"}, AllowedPaths: []string{base + "/notes"}}
	if err := r.Prepare(&other); !errors.Is(err, agent.ErrInvalid) {
		t.Fatalf("registered an agent above the ceiling: %v", err)
	}
}

// Every call Invoke is asked to make is reported, with whether a rule refused
// it, so that the audit log holds what each agent did.
func TestEveryCallIsReported(t *testing.T) {
	r, a, _ := setup(t)
	type report struct {
		tool    string
		refused bool
		failed  bool
	}
	var got []report
	r.Report = func(_ agent.Agent, tool string, refused bool, err error) {
		got = append(got, report{tool, refused, err != nil})
	}
	invoke(r, a, "read_file", `{"path":"notes/a.txt"}`)
	invoke(r, a, "read_file", `{"path":"notes/missing.txt"}`)
	invoke(r, a, "read_file", `{"path":"notes/../../secret.txt"}`)
	r.Ceiling = func(agent.Agent) error { return errors.New("taken away") }
	invoke(r, a, "read_file", `{"path":"notes/a.txt"}`)
	want := []report{{"read_file", false, false}, {"read_file", false, true}, {"read_file", true, true}, {"read_file", true, true}}
	if len(got) != len(want) {
		t.Fatalf("reports = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("report %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A command runs in the sandbox: even a program the user chose cannot read
// Aether's data.
func TestCommandsRunInTheSandbox(t *testing.T) {
	_, _, base := setup(t)
	r, err := New(filepath.Join(base, "data"), nil)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Tools: []string{"run_command"}, Options: agent.Options{CommandDir: filepath.Join(base, "notes"),
		Commands: []agent.Command{{Name: "peek", Argv: []string{"/bin/cat", filepath.Join(base, "data", "token")}}}}}
	if err := r.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	_, precondition, err := r.Preview(context.Background(), a, "run_command", `{"name":"peek"}`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Invoke(context.Background(), a, execution.Call{Name: "run_command", Arguments: `{"name":"peek"}`, Precondition: precondition})
	if err != nil || strings.HasPrefix(out, "exit status 0") || !strings.Contains(out, "not permitted") {
		t.Fatalf("a command read Aether's data: %q, %v", out, err)
	}
}
