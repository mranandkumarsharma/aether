package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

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
func modelLister(keys map[string]func(context.Context) (string, error), test bool, local func(context.Context) []api.Model) func(context.Context) []api.Model {
	return func(ctx context.Context) []api.Model {
		out := []api.Model{}
		if local != nil {
			out = append(out, local(ctx)...)
		}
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

// defaultLocal is where a model server on this Mac is looked for: Ollama's
// address, or AETHER_LOCAL_URL. Under test, nowhere unless a test says, so
// that no test ever reaches a real model.
func defaultLocal() string {
	if url, ok := os.LookupEnv("AETHER_LOCAL_URL"); ok {
		return url
	}
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		return ""
	}
	return "http://127.0.0.1:11434/v1"
}

// localLister asks the model server on this Mac which models it has, at most
// every 15 seconds, waiting at most 2 seconds. A server that is not running
// offers none: it is optional.
func localLister(baseURL string) func(context.Context) []api.Model {
	var mu sync.Mutex
	var cached []api.Model
	var at time.Time
	client := &http.Client{Timeout: 2 * time.Second}
	return func(ctx context.Context) []api.Model {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(at) < 15*time.Second {
			return cached
		}
		at, cached = time.Now(), nil
		// The answer is kept for others: whoever asked may leave meanwhile.
		req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, strings.TrimSuffix(baseURL, "/")+"/models", nil)
		if err != nil {
			return nil
		}
		res, err := client.Do(req)
		if err != nil {
			return nil
		}
		defer res.Body.Close()
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&list) != nil {
			return nil
		}
		for _, m := range list.Data {
			if m.ID == "" || len(m.ID) > 200 {
				continue
			}
			cached = append(cached, api.Model{ID: "local:" + m.ID, Label: "Local · " + m.ID, Ready: true})
		}
		sort.Slice(cached, func(i, j int) bool { return cached[i].ID < cached[j].ID })
		return cached
	}
}
