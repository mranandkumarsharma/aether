package search_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"aether/internal/inference/fake"
	"aether/internal/search"
	"aether/internal/storage/sqlite"
)

// embedder is fake:embed, counting the texts it is asked for, and failing
// when told to.
type embedder struct {
	texts atomic.Int32
	down  atomic.Bool
}

func (e *embedder) embed(ctx context.Context, model string, texts []string, query bool) ([][]float32, error) {
	if e.down.Load() {
		return nil, errors.New("connection refused")
	}
	if !query {
		e.texts.Add(int32(len(texts)))
	}
	return fake.Provider{}.Embed(ctx, strings.TrimPrefix(model, "fake:"), texts, query)
}

func TestSearchingByMeaningToo(t *testing.T) {
	ctx := context.Background()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	store, err := sqlite.Open(ctx, filepath.Join(base, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	notes := filepath.Join(base, "notes")
	write(t, filepath.Join(notes, "house.md"), "# House\n\n## Kitchen\n\nThe carpenter sent an estimate for new cabinets.\n\n## Garden\n\nPlant tulsi in March.")
	write(t, filepath.Join(notes, "work.md"), "Invoice INV-2291 for Acme is due Friday.")

	e := &embedder{}
	index := search.NewIndex(store, e.embed)
	ix := search.NewIndexer(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ix.Index = index
	src, _ := search.NewSource(notes)
	src.Embedder = "fake:embed"
	if err := store.AddSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	sources, _ := store.ListSources(ctx)
	if sources[0].Embedded != sources[0].Passages || sources[0].Passages != 4 || e.texts.Load() != 4 {
		t.Fatalf("embedded %d of %d passages, %d texts sent", sources[0].Embedded, sources[0].Passages, e.texts.Load())
	}

	find := func(text string) search.Result {
		t.Helper()
		res, err := index.Find(ctx, search.Query{Text: text, Within: []string{notes}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := find("carpenter estimate")
	if len(res.Hits) == 0 || res.Hits[0].Heading != "House > Kitchen" || res.Hits[0].Found != "both" || res.Note != "" {
		t.Fatalf("carpenter estimate: %+v %q", res.Hits, res.Note)
	}
	// An exact term still wins.
	if res := find("INV-2291"); res.Hits[0].Path != filepath.Join(notes, "work.md") {
		t.Errorf("INV-2291: %+v", res.Hits)
	}

	// A copy of a file costs no new embedding: its passages are cached.
	data, _ := os.ReadFile(filepath.Join(notes, "house.md"))
	write(t, filepath.Join(notes, "copy/house.md"), string(data))
	before := e.texts.Load()
	if err := ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := e.texts.Load() - before; sent != 0 {
		t.Errorf("a copied file sent %d texts to the model", sent)
	}
	if sources, _ := store.ListSources(ctx); sources[0].Embedded != 7 {
		t.Errorf("after the copy: %d embedded", sources[0].Embedded)
	}

	// The model is down: words still work, and the search says so.
	e.down.Store(true)
	res = find("tulsi plants")
	if len(res.Hits) == 0 || res.Hits[0].Found != "words" || !strings.Contains(res.Note, "words only") {
		t.Errorf("with the model down: %+v %q", res.Hits, res.Note)
	}
	// New passages wait for it, and are given vectors when it is back.
	write(t, filepath.Join(notes, "new.md"), "Buy a ladder.")
	if err := ix.ScanAll(ctx); err == nil {
		t.Error("the model being down was not reported")
	}
	e.down.Store(false)
	if err := ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if sources, _ := store.ListSources(ctx); sources[0].Embedded != sources[0].Passages {
		t.Errorf("after the model came back: %d of %d", sources[0].Embedded, sources[0].Passages)
	}

	// Words only for the folder: its vectors are dropped, searching still works.
	if _, err := store.SetEmbedder(ctx, src.ID, ""); err != nil {
		t.Fatal(err)
	}
	index.ForgetUnder(notes)
	if sources, _ := store.ListSources(ctx); sources[0].Embedded != 0 {
		t.Errorf("after turning it off: %d embedded", sources[0].Embedded)
	}
	if res := find("carpenter"); len(res.Hits) == 0 || res.Hits[0].Found != "words" {
		t.Errorf("words only: %+v", res.Hits)
	}
	// Back on, the cache gives every vector again for nothing.
	if _, err := store.SetEmbedder(ctx, src.ID, "fake:embed"); err != nil {
		t.Fatal(err)
	}
	before = e.texts.Load()
	if _, err := index.EmbedPending(ctx); err != nil {
		t.Fatal(err)
	}
	if sent := e.texts.Load() - before; sent != 0 {
		t.Errorf("back on, %d texts sent", sent)
	}
	// A restart fills memory from what was kept.
	again := search.NewIndex(store, e.embed)
	if res, err := again.Find(ctx, search.Query{Text: "carpenter estimate", Within: []string{notes}}); err != nil || res.Hits[0].Found != "both" {
		t.Errorf("after a restart: %+v %v", res.Hits, err)
	}
}
