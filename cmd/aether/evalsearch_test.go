package main

import (
	"strings"
	"testing"
	"time"
)

func TestSearchSuitesAndScores(t *testing.T) {
	for _, bad := range []string{`{"cases":[]}`, `{"cases":[{"query":"x"}]}`, `{"cases":[{"query":"x","expect":"a.md","extra":1}]}`} {
		if _, err := parseSearchSuite(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if rankOf([]string{"/n/a.md", "/n/notes/kitchen.md"}, "notes/kitchen.md") != 2 || rankOf([]string{"/n/a.md"}, "b.md") != 0 {
		t.Error("rankOf")
	}
	ms := time.Millisecond
	s := score("both", []int{1, 2, 7, 0}, []time.Duration{3 * ms, 1 * ms, 2 * ms, 9 * ms}, []string{"a", "b", "c", "d"})
	if s.HitAt5 != 0.5 || s.Median != 3*ms || len(s.Missed) != 1 || s.Missed[0] != "d" {
		t.Errorf("score = %+v", s)
	}
	if want := (1 + 0.5 + 1.0/7) / 4; s.MRR < want-1e-9 || s.MRR > want+1e-9 {
		t.Errorf("MRR = %f, want %f", s.MRR, want)
	}
}
