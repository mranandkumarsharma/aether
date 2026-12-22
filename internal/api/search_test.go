package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"aether/internal/search"
)

func TestSearchingIndexedFolders(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	notes, _ := filepath.EvalSymlinks(t.TempDir())
	os.WriteFile(filepath.Join(notes, "a.md"), []byte("The kitchen quote is ready."), 0o600)

	src := decodeAs[search.Source](t, call(h, "POST", "/v1/search/sources", "secret", `{"folder":"`+notes+`"}`), http.StatusCreated)
	if rec := call(h, "POST", "/v1/search/sources", "secret", `{"folder":"`+notes+`"}`); rec.Code != http.StatusConflict {
		t.Errorf("twice: %d", rec.Code)
	}
	for _, body := range []string{`{"folder":"relative/path"}`, `{"folder":"/no/such/folder"}`} {
		if rec := call(h, "POST", "/v1/search/sources", "secret", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, rec.Code)
		}
	}
	if err := search.NewIndexer(s.Store.(search.Store), slog.New(slog.NewTextHandler(io.Discard, nil))).ScanAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	list := decodeAs[SourceList](t, call(h, "GET", "/v1/search/sources", "secret", ""), http.StatusOK)
	if len(list.Sources) != 1 || list.Sources[0].Files != 1 || list.Sources[0].Passages != 1 {
		t.Fatalf("sources = %+v", list.Sources)
	}
	found := decodeAs[SearchResult](t, call(h, "POST", "/v1/search", "secret", `{"query":"kitchen"}`), http.StatusOK)
	if len(found.Hits) != 1 || found.Hits[0].Path != filepath.Join(notes, "a.md") {
		t.Fatalf("hits = %+v", found.Hits)
	}
	if rec := call(h, "POST", "/v1/search", "secret", `{"query":"!!"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("no words: %d", rec.Code)
	}
	call(h, "DELETE", "/v1/search/sources/"+src.ID, "secret", "")
	if found := decodeAs[SearchResult](t, call(h, "POST", "/v1/search", "secret", `{"query":"kitchen"}`), http.StatusOK); len(found.Hits) != 0 {
		t.Errorf("after removing: %+v", found.Hits)
	}
}

func TestAMemberIndexesOnlyGrantedFolders(t *testing.T) {
	_, _, h, ana := twoAccounts(t)
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	if rec := fromPage(h, "POST", "/v1/search/sources", ana, `{"folder":"`+folder+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("an ungranted folder: %d %s", rec.Code, rec.Body)
	}
}
