package execution_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/storage/sqlite"
)

func chatEngine(t *testing.T) (*sqlite.Store, *execution.Engine, agent.Agent) {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	a, err := agent.New("helper", "be brief", "fake:recall")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	return store, execution.NewEngine(store, inference.Registry{"fake": fake.Provider{}}, noTools{}, execution.DefaultLimits()), a
}

func TestAChatRemembersItsEarlierTurns(t *testing.T) {
	ctx := context.Background()
	store, engine, a := chatEngine(t)
	s, first, err := engine.StartChat(ctx, a.ID, "my name is Ana\nand more", execution.ChatSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "my name is Ana" || !s.Chat {
		t.Errorf("chat = %+v", s)
	}
	// A turn waits for the one before to finish.
	if _, err := engine.Reply(ctx, s.ID, "too soon"); !errors.Is(err, execution.ErrConflict) {
		t.Fatalf("a turn while the last was unfinished: %v", err)
	}
	if err := engine.Run(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	second, err := engine.Reply(ctx, s.ID, "what is my name?")
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Run(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, second.ID).Output; got != "heard: my name is Ana\nand more | what is my name?" {
		t.Errorf("second answer = %q", got)
	}
	// A run outside a chat stays on its own.
	alone, _ := engine.Create(ctx, a.ID, "hello")
	engine.Run(ctx, alone.ID)
	if got := get(t, store, alone.ID).Output; got != "heard: hello" {
		t.Errorf("a plain run saw = %q", got)
	}
	if _, err := engine.Reply(ctx, alone.SessionID, "more"); !errors.Is(err, execution.ErrNotFound) {
		t.Errorf("replied to a plain run: %v", err)
	}
}

func TestAChatHasSettingsOfItsOwn(t *testing.T) {
	ctx := context.Background()
	store, engine, a := chatEngine(t)
	_, x, err := engine.StartChat(ctx, a.ID, "hi", execution.ChatSettings{Model: "fake:instructions", Notes: "Answer in French."})
	if err != nil {
		t.Fatal(err)
	}
	engine.Run(ctx, x.ID)
	if got := get(t, store, x.ID).Output; got != "be brief\n\nFor this conversation:\nAnswer in French." {
		t.Errorf("instructions = %q", got)
	}
	// The agent is unchanged.
	if saved, _ := store.GetAgent(ctx, a.ID); saved.Model != "fake:recall" || saved.Instructions != "be brief" {
		t.Errorf("the agent changed: %+v", saved)
	}
	for _, bad := range []execution.ChatSettings{{Model: "nope"}, {Model: "missing:model"}, {Notes: string(make([]byte, 5000))}} {
		if _, _, err := engine.StartChat(ctx, a.ID, "hi", bad); !errors.Is(err, execution.ErrInvalidChat) {
			t.Errorf("%+v: %v", bad.Model, err)
		}
	}
}
