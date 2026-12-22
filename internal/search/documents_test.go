package search_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aether/internal/search"
	"aether/internal/storage/sqlite"
)

// Documents are read through Extract, as prose, and found like any text.
func TestDocumentsAreIndexedThroughTheirText(t *testing.T) {
	ctx := context.Background()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	store, err := sqlite.Open(ctx, filepath.Join(base, "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	notes := filepath.Join(base, "notes")
	write(t, filepath.Join(notes, "lease.pdf"), "%PDF binary")
	write(t, filepath.Join(notes, "plan.DOCX"), "PK binary")
	write(t, filepath.Join(notes, "scan.pdf"), "%PDF image only")
	write(t, filepath.Join(notes, "broken.rtf"), "{\\rtf")
	// A document may be larger than a text file: 3 MB is read.
	write(t, filepath.Join(notes, "big.odt"), strings.Repeat("x", 3<<20))
	big := filepath.Join(notes, "huge.pdf")
	if f, err := os.Create(big); err == nil {
		f.Truncate(search.MaxDocumentSize + 1)
		f.Close()
	}
	src, err := search.NewSource(notes)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	var asked []string
	ix := search.NewIndexer(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ix.Extract = func(_ context.Context, path string) (string, error) {
		asked = append(asked, filepath.Base(path))
		switch filepath.Base(path) {
		case "lease.pdf":
			return "Lease\n\nThe rent of the flat in Kothrud is 32,000 a month, due on the 5th.", nil
		case "plan.DOCX":
			return "Garden plan\n\nPlant tulsi and marigolds by the gate.", nil
		case "big.odt":
			return "A long report about monsoon drainage.", nil
		case "scan.pdf":
			return "  \n", nil
		}
		return "", errors.New("could not read the document: not a PDF that can be read")
	}
	if err := ix.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	sources, _ := store.ListSources(ctx)
	// Read: lease, plan, big. Skipped: the scan (no text), the broken RTF,
	// and the one over 20 MB, which is never opened.
	if sources[0].Files != 3 || sources[0].Skipped != 3 {
		t.Fatalf("source = %+v", sources[0])
	}
	for _, name := range asked {
		if name == "huge.pdf" {
			t.Error("a document over 20 MB was opened")
		}
	}
	for words, file := range map[string]string{"rent Kothrud": "lease.pdf", "marigolds": "plan.DOCX", "monsoon drainage": "big.odt"} {
		hits, err := search.Find(ctx, store, search.Query{Text: words, Within: []string{notes}})
		if err != nil || len(hits) != 1 || filepath.Base(hits[0].Path) != file {
			t.Errorf("%s: %+v %v", words, hits, err)
		}
	}

	// Without a way to read documents, they are skipped, not read as text.
	other := filepath.Join(base, "other")
	write(t, filepath.Join(other, "lease.pdf"), "%PDF rent")
	src2, _ := search.NewSource(other)
	if err := store.AddSource(ctx, src2); err != nil {
		t.Fatal(err)
	}
	plain := search.NewIndexer(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := plain.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if hits, _ := search.Find(ctx, store, search.Query{Text: "rent", Within: []string{other}}); len(hits) != 0 {
		t.Errorf("read a PDF's bytes as text: %+v", hits)
	}
}
