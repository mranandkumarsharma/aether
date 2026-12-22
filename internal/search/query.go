package search

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
)

// Limits of a search.
const (
	DefaultLimit = 5
	MaxLimit     = 10
	// candidates is how many passages each query asks the store for.
	candidates = 50
	// maxPerFile keeps one file from filling the results.
	maxPerFile = 2
	// MaxResultBytes bounds what a search returns, so that it fits an agent's
	// context.
	MaxResultBytes = 8000
	maxQuery       = 500
)

// ErrNoQuery is returned for a query with no words.
var ErrNoQuery = errors.New("say what to look for, in words")

// terms splits text as FTS5's unicode61 tokenizer does: letters and digits.
// A run of words joined by punctuation, such as INV-2291 or parse_config, is
// kept together as a phrase, so that it is matched as written.
func terms(text string) [][]string {
	var out [][]string
	for _, field := range strings.Fields(text) {
		var words []string
		var b strings.Builder
		for _, r := range field {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(unicode.ToLower(r))
				continue
			}
			if b.Len() > 0 {
				words = append(words, b.String())
				b.Reset()
			}
		}
		if b.Len() > 0 {
			words = append(words, b.String())
		}
		if len(words) > 0 {
			out = append(out, words)
		}
	}
	return out
}

// phrases reads "quoted phrases" as one term each, and the rest word by word.
func phrases(text string) [][]string {
	var out [][]string
	parts := strings.Split(text, `"`)
	for i, part := range parts {
		if i%2 == 1 {
			// Inside quotes: one phrase of all its words.
			var words []string
			for _, t := range terms(part) {
				words = append(words, t...)
			}
			if len(words) > 0 {
				out = append(out, words)
			}
			continue
		}
		out = append(out, terms(part)...)
	}
	return out
}

// Match builds an FTS5 query from what a person or a model typed: every term
// quoted, so FTS5's own syntax is never passed through, joined with AND (all)
// or OR (any). The last single word also matches as a prefix.
func Match(text string, all bool) (string, error) {
	if len(text) > maxQuery {
		text = text[:maxQuery]
	}
	ts := phrases(text)
	if len(ts) == 0 {
		return "", ErrNoQuery
	}
	parts := make([]string, 0, len(ts))
	for i, t := range ts {
		q := `"` + strings.Join(t, " ") + `"`
		if i == len(ts)-1 && len(t) == 1 && len([]rune(t[0])) >= 3 {
			q += "*"
		}
		parts = append(parts, q)
	}
	join := " OR "
	if all {
		join = " AND "
	}
	return strings.Join(parts, join), nil
}

// Find searches by words: passages with every term first, then those with
// some, best first. At most two passages come from one file, neighbours from
// one file are joined, and all of it fits in MaxResultBytes.
func Find(ctx context.Context, store Store, q Query) ([]Hit, error) {
	if len(q.Within) == 0 {
		return nil, nil
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	q.Limit = min(q.Limit, MaxLimit)
	found, err := keywordList(ctx, store, q)
	if err != nil {
		return nil, err
	}
	for i := range found {
		found[i].Found = "words"
	}
	return shape(found, q.Limit), nil
}

// keywordList ranks passages by words: every term, then some.
func keywordList(ctx context.Context, store Store, q Query) ([]Hit, error) {
	var found []Hit
	seen := map[int64]bool{}
	for _, all := range []bool{true, false} {
		match, err := Match(q.Text, all)
		if err != nil {
			return nil, err
		}
		hits, err := store.Keyword(ctx, match, q, candidates)
		if err != nil {
			return nil, err
		}
		for _, h := range hits {
			if !seen[h.ID] {
				seen[h.ID] = true
				h.Found = "words"
				found = append(found, h)
			}
		}
		if len(found) >= max(q.Limit, DefaultLimit)*maxPerFile {
			break
		}
	}
	return found, nil
}

// shape keeps the order found, at most maxPerFile a file, joins neighbouring
// passages of a file, scores from 1 down, and stops at limit or the size cap.
func shape(found []Hit, limit int) []Hit {
	perFile := map[string]int{}
	var out []Hit
	size := 0
	for i, h := range found {
		// A passage next to one already kept, of the same file, joins it.
		joined := false
		for j := range out {
			o := &out[j]
			if o.Path != h.Path || (h.Ord != o.Ord+1 && h.Ord != o.Ord-1) {
				continue
			}
			if size+len(h.Text) > MaxResultBytes {
				break
			}
			if h.Ord > o.Ord {
				o.Text, o.EndLine = o.Text+"\n"+h.Text, max(o.EndLine, h.EndLine)
			} else {
				// The heading stays the best match's.
				o.Text, o.StartLine, o.StartByte = h.Text+"\n"+o.Text, h.StartLine, h.StartByte
			}
			o.Ord = h.Ord
			size += len(h.Text)
			joined = true
			break
		}
		if joined || perFile[h.Path] >= maxPerFile {
			continue
		}
		if len(out) >= limit || size+len(h.Text) > MaxResultBytes {
			if len(out) > 0 {
				break
			}
			h.Text = h.Text[:min(len(h.Text), MaxResultBytes)]
		}
		h.Score = 1 - float64(i)/float64(len(found))
		perFile[h.Path]++
		size += len(h.Text)
		out = append(out, h)
	}
	slices.SortStableFunc(out, func(a, b Hit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return 0
	})
	return out
}
