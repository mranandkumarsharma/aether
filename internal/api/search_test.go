package api

import (
	"context"
	"errors"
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
	if found := decodeAs[SearchResult](t, call(h, "POST", "/v1/search", "secret", `{"query":"kitchen","folder":"`+notes+`/"}`), http.StatusOK); len(found.Hits) != 1 {
		t.Errorf("in the folder, written with a slash at the end: %+v", found.Hits)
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

func TestChoosingAFoldersModel(t *testing.T) {
	_, ana, h, anaSession := twoAccounts(t)
	owner := newServer(t)
	check := func(model string) (bool, error) {
		switch model {
		case "fake:embed":
			return false, nil
		case "gemini:gemini-embedding-001":
			return true, nil
		}
		return false, errors.New("cannot make vectors")
	}
	owner.Embedders, ana.Embedders = check, check
	oh := owner.Handler()
	folder, _ := filepath.EvalSymlinks(t.TempDir())
	src := decodeAs[search.Source](t, call(oh, "POST", "/v1/search/sources", "secret", `{"folder":"`+folder+`","embedder":"fake:embed"}`), http.StatusCreated)
	if src.Embedder != "fake:embed" {
		t.Fatalf("source = %+v", src)
	}
	if rec := call(oh, "PATCH", "/v1/search/sources/"+src.ID, "secret", `{"embedder":"groq:llama"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a model that cannot make vectors: %d", rec.Code)
	}
	// An admin may choose a cloud model; it is recorded.
	changed := decodeAs[search.Source](t, call(oh, "PATCH", "/v1/search/sources/"+src.ID, "secret", `{"embedder":"gemini:gemini-embedding-001"}`), http.StatusOK)
	if changed.Embedder != "gemini:gemini-embedding-001" {
		t.Errorf("changed = %+v", changed)
	}
	decodeAs[search.Source](t, call(oh, "PATCH", "/v1/search/sources/"+src.ID, "secret", `{"embedder":""}`), http.StatusOK)
	if rec := call(oh, "PATCH", "/v1/search/sources/src_none", "secret", `{"embedder":""}`); rec.Code != http.StatusNotFound {
		t.Errorf("no such folder: %d", rec.Code)
	}
	// A member may not send a folder's text to the cloud.
	if rec := fromPage(h, "POST", "/v1/search/sources", anaSession, `{"folder":"`+folder+`","embedder":"gemini:gemini-embedding-001"}`); rec.Code != http.StatusForbidden {
		t.Errorf("a member chose a cloud model: %d %s", rec.Code, rec.Body)
	}
}
