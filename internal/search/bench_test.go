package search

import (
	"math/rand/v2"
	"testing"
)

// BenchmarkScan20k is an exact scan of 20,000 int8 vectors of 768
// dimensions, where search moves to a graph:
//
//	go test ./internal/search -run x -bench Scan20k
func BenchmarkScan20k(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 1))
	f := flat{dims: 768}
	for i := range 20000 {
		f.add(int64(i), "/f/a", 0, randomUnit(r, 768))
	}
	q := randomUnit(r, 768)
	keep := func(string, int64) bool { return true }
	b.ResetTimer()
	for b.Loop() {
		f.search(q, candidates, keep)
	}
}
