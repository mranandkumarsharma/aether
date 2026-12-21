package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestModelsSayWhetherTheirProviderHasAKey(t *testing.T) {
	asked := map[string]int{}
	keys := map[string]func(context.Context) (string, error){
		"groq": func(context.Context) (string, error) { asked["groq"]++; return "gsk_secret", nil },
		"gemini": func(context.Context) (string, error) {
			asked["gemini"]++
			return "", errors.New("no API key; run: security add-generic-password")
		},
	}
	got := modelLister(keys, false)(context.Background())
	if len(got) != len(catalog) {
		t.Fatalf("models = %+v", got)
	}
	for _, m := range got {
		ready := strings.HasPrefix(m.ID, "groq:")
		if m.Ready != ready || (m.Hint == "") == !ready {
			t.Errorf("%s: ready %v, hint %q", m.ID, m.Ready, m.Hint)
		}
		if strings.Contains(m.Hint+m.Label+m.ID, "gsk_") {
			t.Errorf("%s shows the key", m.ID)
		}
		if strings.HasPrefix(m.ID, "fake:") {
			t.Errorf("test model offered outside tests: %s", m.ID)
		}
	}
	if asked["groq"] != 1 || asked["gemini"] != 1 {
		t.Errorf("keys looked up %v times", asked)
	}

	// Under test, the stand-in models come first and are ready.
	got = modelLister(keys, true)(context.Background())
	if len(got) != len(catalog)+len(testModels) || got[0].ID != "fake:echo" || !got[0].Ready {
		t.Errorf("test models = %+v", got)
	}
}
