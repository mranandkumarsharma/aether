package main

import (
	"context"
	"strings"

	"aether/internal/api"
)

// catalog is the models the page offers, in order. An agent may name any
// other model of these providers from the command line or the API.
var catalog = []api.Model{
	{ID: "groq:openai/gpt-oss-120b", Label: "Groq · gpt-oss-120b"},
	{ID: "gemini:gemini-3.5-flash-lite", Label: "Gemini · 3.5 flash-lite"},
}

// testModels are offered only with AETHER_TEST_MODELS=1.
var testModels = []api.Model{
	{ID: "fake:echo", Label: "Test · echo"},
	{ID: "fake:instructions", Label: "Test · instructions"},
}

// modelLister says, each time it is asked, which models have a key: a key
// added to the Keychain counts at once, with no restart. The keys themselves
// are read only to see that they are there.
func modelLister(keys map[string]func(context.Context) (string, error), test bool) func(context.Context) []api.Model {
	return func(ctx context.Context) []api.Model {
		out := []api.Model{}
		if test {
			for _, m := range testModels {
				m.Ready = true
				out = append(out, m)
			}
		}
		known := map[string]error{}
		for _, m := range catalog {
			provider, _, _ := strings.Cut(m.ID, ":")
			err, seen := known[provider]
			if !seen {
				if key := keys[provider]; key != nil {
					_, err = key(ctx)
				}
				known[provider] = err
			}
			m.Ready = err == nil
			if err != nil {
				m.Hint = err.Error()
			}
			out = append(out, m)
		}
		return out
	}
}
