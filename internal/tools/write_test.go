package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

func writeSetup(t *testing.T) (*Runtime, agent.Agent, string) {
	t.Helper()
	r, a, base := setup(t)
	out := filepath.Join(base, "out")
	write(t, filepath.Join(out, "old.txt"), "one\ntwo\nthree\n")
	write(t, filepath.Join(out, "run.sh"), "echo")
	if err := os.Chmod(filepath.Join(out, "run.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "outside.txt"), filepath.Join(out, "link")); err != nil {
		t.Fatal(err)
	}
	a.Tools = append(a.Tools, "write_file")
	a.WritePaths = []string{out}
	if err := r.Prepare(&a); err != nil {
		t.Fatal(err)
	}
	return r, a, base
}

func writeArgs(path, content string) string {
	data, _ := json.Marshal(map[string]string{"path": path, "content": content})
	return string(data)
}

func TestWriteReplaceAndPreview(t *testing.T) {
	r, a, base := writeSetup(t)
	ctx := context.Background()
	args := writeArgs("out/old.txt", "one\n2\nthree\n")
	summary, pre, err := r.Preview(ctx, a, "write_file", args)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Replace file out/old.txt", " one\n-two\n+2\n three"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary lacks %q:\n%s", want, summary)
		}
	}
	c := execution.Call{InvocationID: "tool_1", Name: "write_file", Arguments: args, Precondition: pre}
	if _, err := r.Invoke(ctx, a, c); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(base, "out", "old.txt"))
	if err != nil || string(got) != "one\n2\nthree\n" {
		t.Fatalf("content = %q, %v", got, err)
	}
	// The same approval cannot be used again.
	if _, err := r.Invoke(ctx, a, c); err == nil {
		t.Fatal("reused an approval")
	}
	entries, err := os.ReadDir(filepath.Join(base, "out"))
	if err != nil || len(entries) != 3 {
		t.Fatalf("temporary file left behind: %v", entries)
	}
	if got := r.Observe(a, "write_file", args); !strings.Contains(got, "has the requested") {
		t.Errorf("observe = %q", got)
	}

	c.Precondition = ""
	if _, err := r.Invoke(ctx, a, c); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Errorf("ran without approval: %v", err)
	}
}

func TestCreateDoesNotOverwriteANewFile(t *testing.T) {
	r, a, base := writeSetup(t)
	ctx := context.Background()
	args := writeArgs("out/new.txt", "mine")
	_, pre, err := r.Preview(ctx, a, "write_file", args)
	if err != nil || pre != absent {
		t.Fatalf("precondition = %q, %v", pre, err)
	}
	write(t, filepath.Join(base, "out", "new.txt"), "theirs")
	_, err = r.Invoke(ctx, a, execution.Call{InvocationID: "t", Name: "write_file", Arguments: args, Precondition: pre})
	if err == nil {
		t.Fatal("overwrote a file created after approval")
	}
}

func TestWritesThatAreRefused(t *testing.T) {
	r, a, base := writeSetup(t)
	for name, args := range map[string]string{
		"read-only folder": writeArgs("notes/a.txt", "x"),
		"hidden":           writeArgs("out/.zshrc", "x"),
		"parent":           writeArgs("out/../outside.txt", "x"),
		"absolute":         writeArgs(filepath.Join(base, "outside.txt"), "x"),
		"symlink":          writeArgs("out/link", "x"),
		"executable":       writeArgs("out/run.sh", "x"),
		"missing folder":   writeArgs("out/none/f", "x"),
		"folder itself":    writeArgs("out", "x"),
		"too large":        writeArgs("out/f", strings.Repeat("a", maxWriteBytes+1)),
		"control":          writeArgs("out/f", "safe\x1b[2Kevil"),
		"carriage return":  writeArgs("out/f", "a\rb"),
		"bidi override":    writeArgs("out/f", "a\u202eb"),
		"newline in path":  writeArgs("out/a\nb", "x"),
		"no change":        writeArgs("out/old.txt", "one\ntwo\nthree\n"),
		"no content":       `{"path":"out/f"}`,
	} {
		if summary, _, err := r.Preview(context.Background(), a, "write_file", args); err == nil {
			t.Errorf("%s: accepted: %s", name, summary)
		}
	}
	// A write folder is not readable unless it is also allowed for reading.
	if _, err := invoke(r, a, "read_file", `{"path":"out/old.txt"}`); err == nil {
		t.Error("read from a write-only folder")
	}
}

func TestSlowWriteIsUnknown(t *testing.T) {
	r, a, _ := writeSetup(t)
	release := make(chan struct{})
	defer close(release)
	r.tools = []toolkit.Tool{{Name: "write_file", Timeout: 20 * time.Millisecond, MaxOutput: 10,
		Params: []toolkit.Param{{Name: "path", Kind: "string"}, {Name: "content", Kind: "string"}},
		Run: func(context.Context, agent.Agent, toolkit.Args, execution.Call) (string, error) {
			<-release
			return "", nil
		}}}
	_, err := r.Invoke(context.Background(), a, execution.Call{Name: "write_file", Arguments: `{}`, Precondition: absent})
	if !errors.Is(err, execution.ErrOutcomeUnknown) {
		t.Fatalf("err = %v", err)
	}
}
