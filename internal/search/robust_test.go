package search_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/inference/fake"
	"aether/internal/search"
	"aether/internal/storage/sqlite"
)

type searching struct {
	store *sqlite.Store
	index *search.Index
	ix    *search.Indexer
	base  string
}

func newSearching(t *testing.T, embed search.Embed) searching {
	t.Helper()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	store, err := sqlite.Open(context.Background(), filepath.Join(base, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	s := searching{store: store, index: search.NewIndex(store, embed), base: base,
		ix: search.NewIndexer(store, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	s.ix.Index = s.index
	return s
}

func (s searching) add(t *testing.T, folder, model string) search.Source {
	t.Helper()
	src, err := search.NewSource(filepath.Join(s.base, folder))
	if err != nil {
		t.Fatal(err)
	}
	src.Embedder = model
	if err := s.store.AddSource(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	return src
}

func (s searching) source(t *testing.T, id string) search.Source {
	t.Helper()
	all, err := s.store.ListSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range all {
		if src.ID == id {
			return src
		}
	}
	t.Fatalf("no source %s", id)
	return search.Source{}
}

// The first files are indexed however often the folder is scanned, and those
// past the limit are left out, not indexed a scan later.
func TestTheFileLimitHolds(t *testing.T) {
	s := newSearching(t, nil)
	for i := range 6 {
		write(t, filepath.Join(s.base, "notes", fmt.Sprintf("n%d.md", i)), fmt.Sprintf("note number %d", i))
		// Files that are not text do not count.
		write(t, filepath.Join(s.base, "notes", fmt.Sprintf("a%d.png", i)), "not text")
	}
	src := s.add(t, "notes", "")
	s.ix.LimitFiles(4)
	for scan := range 3 {
		if err := s.ix.ScanAll(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := s.source(t, src.ID); got.Files != 4 || !strings.Contains(got.Problem, "first 4 files") {
			t.Fatalf("scan %d: %d files, problem %q", scan+1, got.Files, got.Problem)
		}
	}
	// All of them changing at once loses none.
	later := time.Now().Add(time.Hour)
	for i := range 6 {
		os.Chtimes(filepath.Join(s.base, "notes", fmt.Sprintf("n%d.md", i)), later, later)
	}
	if err := s.ix.ScanAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.source(t, src.ID); got.Files != 4 {
		t.Errorf("after a change: %d files", got.Files)
	}
}

// A model that is gone, or a passage a model cannot take, holds up nothing else.
func TestOneFailureDoesNotHoldUpTheRest(t *testing.T) {
	calls := 0
	s := newSearching(t, func(ctx context.Context, model string, texts []string, query bool) ([][]float32, error) {
		calls++
		if strings.HasPrefix(model, "gone:") {
			return nil, errors.New("connection refused")
		}
		for _, text := range texts {
			if strings.Contains(text, "indigestible") {
				return nil, errors.New("status 500: the input could not be read")
			}
		}
		return fake.Provider{}.Embed(ctx, strings.TrimPrefix(model, "fake:"), texts, query)
	})
	for i := range 200 {
		write(t, filepath.Join(s.base, "old", fmt.Sprintf("n%d.md", i)), fmt.Sprintf("old note %d", i))
	}
	old := s.add(t, "old", "gone:model")
	write(t, filepath.Join(s.base, "new", "a.md"), "an indigestible passage")
	for i := range 70 {
		write(t, filepath.Join(s.base, "new", fmt.Sprintf("n%d.md", i)), fmt.Sprintf("new note %d", i))
	}
	fresh := s.add(t, "new", "fake:embed")
	err := s.ix.ScanAll(context.Background())
	if err == nil || !strings.Contains(err.Error(), "gone:model") || !strings.Contains(err.Error(), "fake:embed") {
		t.Errorf("the failures were not both reported: %v", err)
	}
	if got := s.source(t, fresh.ID); got.Embedded != 70 {
		t.Errorf("%d of %d passages have vectors, want all but one", got.Embedded, got.Passages)
	}
	if got := s.source(t, old.ID); got.Embedded != 0 || got.Passages != 200 {
		t.Errorf("the other folder: %+v", got)
	}
	// A model that does not answer is not asked for every passage.
	if calls > 60 {
		t.Errorf("%d calls to the models", calls)
	}
}

// A passage's number may be given to another file's passage once it is gone.
// What the number says now must still be the searcher's to read.
func TestANumberUsedAgainShowsNothingFromOtherFolders(t *testing.T) {
	ctx := context.Background()
	s := newSearching(t, func(ctx context.Context, model string, texts []string, query bool) ([][]float32, error) {
		return fake.Provider{}.Embed(ctx, strings.TrimPrefix(model, "fake:"), texts, query)
	})
	write(t, filepath.Join(s.base, "shared", "a.md"), "tulips")
	write(t, filepath.Join(s.base, "shared", "b.md"), "the plan for the garden")
	write(t, filepath.Join(s.base, "shared", "other", "c.md"), "tulips again")
	write(t, filepath.Join(s.base, "private", "p.md"), "the plan for the garden is a secret of mine")
	shared := s.add(t, "shared", "fake:embed")
	if err := s.ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	// Its passages go from the store while memory still holds them.
	if err := s.store.RemoveSource(ctx, shared.ID); err != nil {
		t.Fatal(err)
	}
	s.add(t, "shared/other", "fake:embed")
	s.add(t, "private", "")
	if err := s.ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := s.index.Find(ctx, search.Query{Text: "garden plan", Within: []string{filepath.Join(s.base, "shared")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range res.Hits {
		if !strings.HasPrefix(h.Path, filepath.Join(s.base, "shared")+"/") {
			t.Errorf("found %s, outside the folder: %q", h.Path, h.Text)
		}
	}
}

// A folder inside another that is also searched keeps its own files, model and
// vectors, whichever was added first, and gives them back once it is removed.
func TestAFolderInsideAnotherIsItsOwn(t *testing.T) {
	ctx := context.Background()
	embedded := 0
	s := newSearching(t, func(ctx context.Context, model string, texts []string, query bool) ([][]float32, error) {
		if !query {
			embedded += len(texts)
		}
		return fake.Provider{}.Embed(ctx, strings.TrimPrefix(model, "fake:"), texts, query)
	})
	write(t, filepath.Join(s.base, "all", "a.md"), "the garden plan")
	write(t, filepath.Join(s.base, "all", "inside", "b.md"), "the kitchen quote")
	scan := func() {
		t.Helper()
		if err := s.ix.ScanAll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	all := s.add(t, "all", "")
	scan()
	inside := s.add(t, "all/inside", "fake:embed")
	for range 3 {
		scan()
		if a, b := s.source(t, all.ID), s.source(t, inside.ID); a.Files != 1 || b.Files != 1 || b.Embedded != 1 {
			t.Fatalf("all has %d files, inside %d with %d vectors", a.Files, b.Files, b.Embedded)
		}
	}
	if embedded != 1 {
		t.Errorf("one passage went to the model %d times", embedded)
	}
	// Forgetting the outer folder's vectors leaves the inner one's.
	s.index.ForgetUnder(all.Folder, inside.Folder)
	res, err := s.index.Find(ctx, search.Query{Text: "kitchen", Mode: "meaning", Within: []string{inside.Folder}})
	if err != nil || len(res.Hits) != 1 {
		t.Errorf("by meaning after the outer folder was forgotten: %+v %v", res, err)
	}
	if err := s.store.RemoveSource(ctx, inside.ID); err != nil {
		t.Fatal(err)
	}
	scan()
	if a := s.source(t, all.ID); a.Files != 2 {
		t.Errorf("once the inner folder is gone, all has %d files, want 2", a.Files)
	}
}
