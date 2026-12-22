package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"aether/internal/api"
)

// searchSuite is a set of questions about indexed folders, each with the file
// that answers it.
type searchSuite struct {
	Name  string       `json:"name"`
	Cases []searchCase `json:"cases"`
}

type searchCase struct {
	Query string `json:"query"`
	// Expect is the end of the path of the file that answers it, such as
	// "notes/kitchen.md".
	Expect string `json:"expect"`
}

func parseSearchSuite(r io.Reader) (searchSuite, error) {
	var s searchSuite
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return s, fmt.Errorf("read the suite: %w", err)
	}
	if len(s.Cases) == 0 || len(s.Cases) > 500 {
		return s, errors.New("a search suite has 1 to 500 cases")
	}
	for i, c := range s.Cases {
		if strings.TrimSpace(c.Query) == "" || strings.TrimSpace(c.Expect) == "" {
			return s, fmt.Errorf("case %d needs query and expect", i+1)
		}
	}
	return s, nil
}

// rankOf is where the expected file first comes, from 1, or 0 if not at all.
func rankOf(paths []string, expect string) int {
	for i, p := range paths {
		if strings.HasSuffix(p, expect) {
			return i + 1
		}
	}
	return 0
}

// searchScore is how well one way of searching did: the share of questions
// answered in the first five (hit@5), and the mean of 1/rank within ten
// (MRR@10), with how long a search took.
type searchScore struct {
	Mode   string        `json:"mode"`
	HitAt5 float64       `json:"hit_at_5"`
	MRR    float64       `json:"mrr_at_10"`
	Median time.Duration `json:"median_ns"`
	Missed []string      `json:"missed,omitempty"`
}

func score(mode string, ranks []int, took []time.Duration, queries []string) searchScore {
	s := searchScore{Mode: mode}
	for i, r := range ranks {
		if r >= 1 && r <= 5 {
			s.HitAt5++
		}
		if r >= 1 && r <= 10 {
			s.MRR += 1 / float64(r)
		}
		if r == 0 || r > 10 {
			s.Missed = append(s.Missed, queries[i])
		}
	}
	if n := float64(len(ranks)); n > 0 {
		s.HitAt5 /= n
		s.MRR /= n
	}
	if len(took) > 0 {
		sorted := slices.Clone(took)
		slices.Sort(sorted)
		s.Median = sorted[len(sorted)/2]
	}
	return s
}

// runEvalSearch asks each question by words, by meaning, and both, and
// reports each way's scores. Searching both ways should beat either.
func runEvalSearch(ctx context.Context, args []string) error {
	var report string
	if len(args) == 3 && args[0] == "-json" {
		report, args = args[1], args[2:]
	}
	if len(args) != 1 {
		return errors.New(usage)
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	suite, err := parseSearchSuite(f)
	f.Close()
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	var queries []string
	for _, cs := range suite.Cases {
		queries = append(queries, cs.Query)
	}
	var scores []searchScore
	for _, mode := range []string{"words", "meaning", ""} {
		var ranks []int
		var took []time.Duration
		note := ""
		for _, cs := range suite.Cases {
			began := time.Now()
			var out api.SearchResult
			if err := c.do(ctx, http.MethodPost, "/v1/search", api.SearchRequest{Query: cs.Query, Mode: mode, Limit: 10}, &out); err != nil {
				return fmt.Errorf("%q: %w", cs.Query, err)
			}
			took = append(took, time.Since(began))
			var paths []string
			for _, h := range out.Hits {
				paths = append(paths, h.Path)
			}
			ranks = append(ranks, rankOf(paths, cs.Expect))
			if out.Note != "" {
				note = out.Note
			}
		}
		name := mode
		if name == "" {
			name = "both"
		}
		s := score(name, ranks, took, queries)
		scores = append(scores, s)
		fmt.Printf("%-8s hit@5 %3.0f%%   MRR@10 %.3f   median %s\n", name, 100*s.HitAt5, s.MRR, s.Median.Round(time.Millisecond))
		if note != "" {
			fmt.Printf("         %s\n", printable(note))
		}
	}
	both := scores[2]
	for _, s := range scores[2].Missed {
		fmt.Printf("  missed by both: %s\n", printable(s))
	}
	if both.MRR < max(scores[0].MRR, scores[1].MRR) {
		fmt.Println("Searching both ways did not beat the better single way on this suite.")
	}
	if report != "" {
		data, err := json.MarshalIndent(map[string]any{"suite": suite.Name, "scores": scores}, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(report, append(data, '\n'), 0o600)
	}
	return nil
}
