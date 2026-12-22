package search_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aether/internal/search"
	"aether/internal/storage/sqlite"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIndexAndFindByWords(t *testing.T) {
	ctx := context.Background()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	store, err := sqlite.Open(ctx, filepath.Join(base, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	notes := filepath.Join(base, "notes")
	write(t, filepath.Join(notes, "house.md"), "# House\n\n## Kitchen\n\nThe carpenter's quote for the kitchen is 1,20,000, oak shelves.\n\n## Garden\n\nPlant tulsi in March.")
	write(t, filepath.Join(notes, "work/invoices.csv"), "invoice,amount,client\nINV-2291,4500,Acme\nINV-2292,900,Bose")
	write(t, filepath.Join(notes, "trip.txt"), "Pune trip: leave Friday, take the kitchen keys to Asha.")
	write(t, filepath.Join(notes, ".env"), "KITCHEN_TOKEN=secret")
	write(t, filepath.Join(notes, "node_modules/x/readme.md"), "kitchen kitchen kitchen")
	write(t, filepath.Join(notes, "photo.md"), "kitchen\x00binary")
	write(t, filepath.Join(base, "elsewhere/other.md"), "kitchen quote elsewhere")

	src, err := search.NewSource(notes)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSource(ctx, src); err != search.ErrExists {
		t.Errorf("added twice: %v", err)
	}
	ix := search.NewIndexer(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	sources, _ := store.ListSources(ctx)
	if len(sources) != 1 || sources[0].Files != 3 || sources[0].Skipped != 2 || sources[0].ScannedAt.IsZero() {
		// .env and the binary file are skipped, with a reason (only .env's name
		// is kept); node_modules is never walked into.
		t.Fatalf("source = %+v", sources[0])
	}
	find := func(text string, within ...string) []search.Hit {
		t.Helper()
		hits, err := search.Find(ctx, store, search.Query{Text: text, Within: within})
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}
	hits := find("kitchen quote", notes)
	if len(hits) == 0 || !strings.HasSuffix(hits[0].Path, "house.md") || hits[0].Heading != "House > Kitchen" || hits[0].StartLine != 3 {
		t.Fatalf("kitchen quote: %+v", hits)
	}
	// With every word first, then any: the trip note mentions only "kitchen".
	if len(hits) != 2 || !strings.HasSuffix(hits[1].Path, "trip.txt") {
		t.Fatalf("both words, then one: %+v", hits)
	}
	// Words are stemmed: "carpenters" finds "carpenter's".
	if hits := find("carpenters", notes); len(hits) != 1 {
		t.Errorf("stemming: %+v", hits)
	}
	// An identifier is found as written; the table passage keeps its header.
	if hits := find("INV-2291", notes); len(hits) != 1 || !strings.HasPrefix(hits[0].Text, "invoice,amount,client") {
		t.Errorf("INV-2291: %+v", hits)
	}
	// Only what the searcher may read: another folder finds nothing here, and
	// a folder that only starts with the same name is not inside it.
	if hits := find("kitchen", filepath.Join(base, "elsewhere")); len(hits) != 0 {
		t.Errorf("outside: %+v", hits)
	}
	if hits := find("kitchen", notes+"-not"); len(hits) != 0 {
		t.Errorf("a look-alike folder: %+v", hits)
	}
	if hits, _ := search.Find(ctx, store, search.Query{Text: "kitchen", Within: []string{notes}, Under: filepath.Join(notes, "work")}); len(hits) != 0 {
		t.Errorf("under work/: %+v", hits)
	}
	if hits := find("secret token", notes); len(hits) != 0 {
		t.Errorf("a secret was indexed: %+v", hits)
	}

	// A changed file is read again; a gone one is forgotten.
	later := time.Now().Add(time.Minute)
	write(t, filepath.Join(notes, "trip.txt"), "Goa trip instead.")
	os.Chtimes(filepath.Join(notes, "trip.txt"), later, later)
	os.Remove(filepath.Join(notes, "house.md"))
	if err := ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if hits := find("kitchen", notes); len(hits) != 0 {
		t.Errorf("after the changes: %+v", hits)
	}
	if hits := find("goa", notes); len(hits) != 1 {
		t.Errorf("the changed file: %+v", hits)
	}
	// Removing the folder forgets it all.
	if err := store.RemoveSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if hits := find("goa", notes); len(hits) != 0 {
		t.Errorf("after removing: %+v", hits)
	}
	if err := store.RemoveSource(ctx, src.ID); err != search.ErrNotFound {
		t.Errorf("removed twice: %v", err)
	}
}
