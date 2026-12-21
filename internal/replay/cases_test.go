package replay_test

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"aether/internal/replay"
)

var makeCases = flag.Bool("make-cases", false, "record the saved test cases again, from runs with test models")

// TestSavedCasesStillReplay replays every saved case: a change to the agent
// loop that changes what a recorded run did shows here. Cases saved with
// "aether case save" can be added to testdata/cases.
func TestSavedCasesStillReplay(t *testing.T) {
	dir := filepath.Join("testdata", "cases")
	if *makeCases {
		recordCases(t, dir)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no saved cases in %s: %v", dir, err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var c replay.Case
			if err := json.Unmarshal(data, &c); err != nil {
				t.Fatal(err)
			}
			out, err := replay.Run(context.Background(), c, replay.Options{Open: openSQLite})
			if err != nil {
				t.Fatal(err)
			}
			if !out.Same {
				t.Errorf("replays differently: %v", out.Differences)
			}
		})
	}
}

// recordCases runs each kind of run once and saves it.
func recordCases(t *testing.T, dir string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	read, _ := json.Marshal(map[string]string{"path": "work/note.txt"})
	write, _ := json.Marshal(map[string]string{"path": "work/out.txt", "content": "hello"})
	missing, _ := json.Marshal(map[string]string{"path": "work/missing.txt"})
	runs := []struct {
		name, model, input string
		approve            bool
		tools              []string
	}{
		{"answer", "fake:echo", "hello", true, nil},
		{"read-a-file", "fake:call-read_file", string(read), true, []string{"read_file"}},
		{"write-approved", "fake:call-write_file", string(write), true, []string{"write_file"}},
		{"write-denied", "fake:call-write_file", string(write), false, []string{"write_file"}},
		{"tool-fails", "fake:call-read_file", string(missing), true, []string{"read_file"}},
		{"model-fails", "fake:fail", "x", true, nil},
	}
	for _, r := range runs {
		l := newLive(t)
		os.WriteFile(filepath.Join(l.dir, "note.txt"), []byte("buy milk"), 0o600)
		c := l.capture(t, l.run(t, r.model, r.input, r.approve, r.tools...))
		c.Name, c.From = r.name, ""
		data, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, r.name+".json"), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
