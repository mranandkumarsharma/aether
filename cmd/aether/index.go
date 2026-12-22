package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"aether/internal/api"
	"aether/internal/search"
)

// runIndex handles "aether index": the folders agents may search.
func runIndex(ctx context.Context, args []string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	switch {
	case (len(args) == 2 || len(args) == 4 && args[2] == "-embedder") && args[0] == "add":
		folder, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		req := api.AddSourceRequest{Folder: folder}
		if len(args) == 4 {
			req.Embedder = args[3]
		}
		var src search.Source
		if err := c.do(ctx, http.MethodPost, "/v1/search/sources", req, &src); err != nil {
			return err
		}
		fmt.Printf("indexing %s (%s); see aether index list\n", src.Folder, src.ID)
		return nil
	case len(args) == 3 && args[0] == "model":
		model := args[2]
		if model == "off" {
			model = ""
		}
		var src search.Source
		if err := c.do(ctx, http.MethodPatch, "/v1/search/sources/"+args[1], api.ChangeSourceRequest{Embedder: model}, &src); err != nil {
			return err
		}
		if src.Embedder == "" {
			fmt.Printf("%s is searched by words only\n", src.Folder)
		} else {
			fmt.Printf("%s is searched by meaning with %s too; vectors are being made\n", src.Folder, src.Embedder)
		}
		return nil
	case len(args) == 1 && args[0] == "list":
		var list api.SourceList
		if err := c.do(ctx, http.MethodGet, "/v1/search/sources", nil, &list); err != nil {
			return err
		}
		if len(list.Sources) == 0 {
			fmt.Println("no folders are indexed; add one with aether index add FOLDER")
		}
		for _, s := range list.Sources {
			state := "not scanned yet"
			if !s.ScannedAt.IsZero() {
				state = "scanned " + s.ScannedAt.Local().Format("2 Jan 15:04")
			}
			how := "by words"
			if s.Embedder != "" {
				how = fmt.Sprintf("by words and meaning (%s, %d of %d passages ready)", s.Embedder, s.Embedded, s.Passages)
			}
			fmt.Printf("%s  %s\n  %d files, %d passages, %d skipped, %d failed; searched %s; %s\n", s.ID, s.Folder, s.Files, s.Passages, s.Skipped, s.Failed, how, state)
			if s.Problem != "" {
				fmt.Printf("  %s\n", printable(s.Problem))
			}
		}
		return nil
	case len(args) == 2 && args[0] == "remove":
		return c.do(ctx, http.MethodDelete, "/v1/search/sources/"+args[1], nil, nil)
	case len(args) == 1 && args[0] == "scan":
		return c.do(ctx, http.MethodPost, "/v1/search/scan", nil, nil)
	}
	return errors.New(usage)
}

// runSearch searches the indexed folders by words.
func runSearch(ctx context.Context, query string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var out api.SearchResult
	if err := c.do(ctx, http.MethodPost, "/v1/search", api.SearchRequest{Query: query}, &out); err != nil {
		return err
	}
	if out.Note != "" {
		fmt.Println(printable(out.Note))
	}
	if len(out.Hits) == 0 {
		fmt.Println("nothing found")
		return nil
	}
	for _, h := range out.Hits {
		where := fmt.Sprintf("%s:%d-%d", h.Path, h.StartLine, h.EndLine)
		if h.Heading != "" {
			where += "  " + h.Heading
		}
		if h.Found != "" {
			where += "  (" + h.Found + ")"
		}
		fmt.Println(printable(where))
		for _, line := range strings.Split(h.Text, "\n") {
			fmt.Fprintln(os.Stdout, "    "+printable(line))
		}
		fmt.Println()
	}
	return nil
}
