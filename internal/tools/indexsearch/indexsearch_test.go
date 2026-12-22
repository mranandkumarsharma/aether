package indexsearch

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/search"
	"aether/internal/storage/sqlite"
	"aether/internal/tools/toolkit"
)

func TestAnAgentFindsOnlyWhatItMayRead(t *testing.T) {
	ctx := context.Background()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	store, err := sqlite.Open(ctx, filepath.Join(base, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	notes, private := filepath.Join(base, "notes"), filepath.Join(base, "private")
	for path, text := range map[string]string{
		filepath.Join(notes, "house.md"):     "# House\n\nThe kitchen quote is 1,20,000.",
		filepath.Join(notes, "2026/plan.md"): "Kitchen work starts in January.",
		filepath.Join(private, "diary.md"):   "My kitchen thoughts.",
	} {
		os.MkdirAll(filepath.Dir(path), 0o700)
		os.WriteFile(path, []byte(text), 0o600)
	}
	for _, folder := range []string{notes, private} {
		src, _ := search.NewSource(folder)
		if err := store.AddSource(ctx, src); err != nil {
			t.Fatal(err)
		}
	}
	if err := search.NewIndexer(store, slog.New(slog.NewTextHandler(io.Discard, nil))).ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	tool := Tools(func() Finder { return search.NewIndex(store, nil) })[0]
	a := agent.Agent{Name: "helper", Tools: []string{"search_index"}, AllowedPaths: []string{notes}}
	call := func(args toolkit.Args) (string, error) { return tool.Run(ctx, a, args, execution.Call{}) }

	out, err := call(toolkit.Args{"query": "kitchen"})
	if err != nil {
		t.Fatal(err)
	}
	// Files are named as the file tools name them, by the folder's name.
	if !strings.Contains(out, "notes/house.md lines 1-3 (read_file offset 0) · House") || !strings.Contains(out, "notes/2026/plan.md") {
		t.Fatalf("out:\n%s", out)
	}
	if strings.Contains(out, "diary") || strings.Contains(out, base) {
		t.Fatalf("it showed what it may not read, or where the folder is:\n%s", out)
	}
	if out, _ := call(toolkit.Args{"query": "kitchen", "folder": "notes/2026"}); strings.Contains(out, "house.md") || !strings.Contains(out, "plan.md") {
		t.Errorf("folder: %s", out)
	}
	for _, folder := range []string{"private", "notes/../private", "notes/.hidden"} {
		if _, err := call(toolkit.Args{"query": "kitchen", "folder": folder}); err == nil {
			t.Errorf("folder %q was allowed", folder)
		}
	}
	if out, _ := call(toolkit.Args{"query": "kitchen", "since": "1d"}); !strings.Contains(out, "house.md") {
		t.Errorf("since 1d: %s", out)
	}
	future := time.Now().AddDate(0, 0, 2).Format("2006-01-02")
	if out, _ := call(toolkit.Args{"query": "kitchen", "since": future}); !strings.HasPrefix(out, "No indexed passage") {
		t.Errorf("since a later date: %s", out)
	}
	if _, err := call(toolkit.Args{"query": "kitchen", "since": "soon"}); err == nil {
		t.Error("a since that is not a time")
	}
	none := Tools(func() Finder { return nil })[0]
	if _, err := none.Run(ctx, a, toolkit.Args{"query": "x"}, execution.Call{}); err == nil {
		t.Error("no index")
	}
}
