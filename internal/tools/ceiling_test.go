package tools

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"aether/internal/agent"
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
