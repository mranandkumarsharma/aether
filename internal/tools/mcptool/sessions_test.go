package mcptool

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"aether/internal/mcp"
)

// The test binary doubles as a server that answers every request with an empty
// result, which is all a handshake needs.
func TestHelperServer(*testing.T) {
	if !slices.Contains(os.Args, "--") {
		return
	}
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		var m struct {
			ID any `json:"id"`
		}
		if json.Unmarshal(lines.Bytes(), &m) == nil && m.ID != nil {
			data, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
			fmt.Println(string(data))
		}
	}
	os.Exit(0)
}

func start(t *testing.T) *mcp.Client {
	t.Helper()
	c, err := mcp.Start(context.Background(),
		mcp.Server{Argv: []string{os.Args[0], "-test.run=^TestHelperServer$", "--"}}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestNothingIsKeptWithoutAShelfOrKey(t *testing.T) {
	var none *Sessions
	if none.take("a") != nil {
		t.Error("a missing shelf kept something")
	}
	none.give("a", start(t)) // Stops the server rather than keep it.
	none.Close()

	var s Sessions
	s.give("", start(t))
	if s.take("") != nil || len(s.shelf) != 0 {
		t.Error("kept a server with no run to belong to")
	}
}

func TestKeptServerBelongsToOneKey(t *testing.T) {
	var s Sessions
	defer s.Close()
	a := start(t)
	s.give("a", a)
	if s.take("b") != nil {
		t.Fatal("another run was given the server")
	}
	if s.take("a") != a {
		t.Fatal("the run did not get its server back")
	}
	if s.take("a") != nil {
		t.Fatal("one server was handed out twice")
	}
	// A newer server replaces an older one of the same run.
	s.give("a", a)
	newer := start(t)
	s.give("a", newer)
	if got := s.take("a"); got != newer || len(s.shelf) != 0 {
		t.Fatalf("got %v, %d left", got, len(s.shelf))
	}
}

func TestShelfHoldsAFew(t *testing.T) {
	var s Sessions
	defer s.Close()
	for i := range maxIdle + 2 {
		s.give(fmt.Sprint(i), start(t))
	}
	if len(s.shelf) != maxIdle {
		t.Fatalf("%d servers kept, at most %d allowed", len(s.shelf), maxIdle)
	}
	// The oldest went first.
	if s.take("0") != nil || s.take("1") != nil || s.take("6") == nil {
		t.Error("the wrong servers were dropped")
	}
}

func TestIdleServerIsLetGo(t *testing.T) {
	var s Sessions
	s.idle = 50 * time.Millisecond
	defer s.Close()
	s.give("a", start(t))
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		left := len(s.shelf)
		s.mu.Unlock()
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the server was never let go")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClosedShelfKeepsNothing(t *testing.T) {
	var s Sessions
	s.give("a", start(t))
	s.Close()
	if s.take("a") != nil {
		t.Error("a server survived Close")
	}
	s.give("a", start(t))
	if s.take("a") != nil || len(s.shelf) != 0 {
		t.Error("a server was kept after Close")
	}
}
