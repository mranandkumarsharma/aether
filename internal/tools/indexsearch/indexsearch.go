// Package indexsearch is the search_index tool: it finds passages in the
// folders an account chose to index, limited at every call to the folders the
// agent may read.
package indexsearch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/search"
	"aether/internal/tools/toolkit"
)

// Finder searches an account's index.
type Finder interface {
	Find(ctx context.Context, q search.Query) (search.Result, error)
}

// Tools returns search_index. index gives the account's index when called,
// or nil where there is none.
func Tools(index func() Finder) []toolkit.Tool {
	t := tool{index: index}
	return []toolkit.Tool{{
		Name: "search_index", Version: "1", ReadOnly: true, Quiet: true, Needs: toolkit.NeedsRead,
		Description: "Search the user's indexed files by meaning and by words. Returns passages with their file, lines and byte offset; read more around one with read_file.",
		Params: []toolkit.Param{
			{Name: "query", Kind: "string", Required: true, Description: `What to find, in plain words, or exact terms such as INV-2291; "quotes" for a phrase.`},
			{Name: "folder", Kind: "string", Description: "Only under this folder, such as notes/2026."},
			{Name: "since", Kind: "string", Description: "Only files changed since, such as 2026-11-01 or 30d."},
			{Name: "limit", Kind: "integer", Description: "1 to 10; default 5."},
		},
		Timeout: 15 * time.Second, MaxOutput: toolkit.MaxOutput, Run: t.run,
	}}
}

type tool struct{ index func() Finder }

func (t tool) run(ctx context.Context, a agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	index := t.index()
	if index == nil {
		return "", errors.New("no folders are indexed here")
	}
	q := search.Query{Within: a.AllowedPaths}
	q.Text, _ = args["query"].(string)
	// Checked arguments give a whole number as int64.
	switch n := args["limit"].(type) {
	case int64:
		q.Limit = int(n)
	case float64:
		q.Limit = int(n)
	}
	if folder, _ := args["folder"].(string); folder != "" {
		under, err := resolve(a.AllowedPaths, folder)
		if err != nil {
			return "", err
		}
		q.Under = under
	}
	if since, _ := args["since"].(string); since != "" {
		at, err := parseSince(since, time.Now())
		if err != nil {
			return "", err
		}
		q.Since = at
	}
	res, err := index.Find(ctx, q)
	if err != nil {
		return "", err
	}
	hits := res.Hits
	var b strings.Builder
	if res.Note != "" {
		b.WriteString(res.Note + "\n\n")
	}
	if len(hits) == 0 {
		return b.String() + "No indexed passage matches. The folders may not be indexed, or try other words.", nil
	}
	for i, h := range hits {
		fmt.Fprintf(&b, "%d. %s lines %d-%d (read_file offset %d)", i+1, shown(a.AllowedPaths, h.Path), h.StartLine, h.EndLine, h.StartByte)
		if h.Heading != "" {
			fmt.Fprintf(&b, " · %s", h.Heading)
		}
		fmt.Fprintf(&b, " · changed %s · found by %s\n%s\n\n", h.Modified.Format("2006-01-02"), h.Found, h.Text)
	}
	return strings.TrimSpace(b.String()), nil
}

// shown names a file as the file tools do: by its allowed folder's name, not
// where that folder is on this machine.
func shown(roots []string, path string) string {
	for _, root := range roots {
		if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join(filepath.Base(root), rel)
		}
	}
	return filepath.Base(path)
}

// resolve turns a folder as a model names it (an allowed folder's name, then
// a path inside it) into the folder on disk.
func resolve(roots []string, folder string) (string, error) {
	folder = strings.Trim(filepath.ToSlash(folder), "/")
	name, rest, _ := strings.Cut(folder, "/")
	for _, root := range roots {
		if filepath.Base(root) != name {
			continue
		}
		for _, part := range strings.Split(rest, "/") {
			if part == ".." || strings.HasPrefix(part, ".") {
				return "", errors.New("folder must be inside an available folder, without hidden names or ..")
			}
		}
		return filepath.Join(root, filepath.FromSlash(rest)), nil
	}
	return "", errors.New("folder must start with an available folder's name")
}

// parseSince reads a date (2026-11-01) or an age (30d, 12h).
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	if strings.HasSuffix(s, "d") {
		var days int
		if _, err := fmt.Sscanf(strings.TrimSuffix(s, "d"), "%d", &days); err == nil && days > 0 && days <= 3650 {
			return now.AddDate(0, 0, -days), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, errors.New("since is a date such as 2026-11-01, or an age such as 30d or 12h")
}
