package search

import (
	"flag"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

var hnswSize = flag.Int("hnsw-size", 5000, "vectors in the HNSW recall test; try 100000")

// topics makes unit vectors around a few hundred centres, as notes about a
// few hundred topics would be, rather than uniform noise; spread is how far a
// note strays from its topic.
type topics struct {
	r       *rand.Rand
	centres [][]float32
	spread  float32
}

func newTopics(r *rand.Rand, dims int, spread float32) *topics {
	t := &topics{r: r, spread: spread}
	for range 300 {
		t.centres = append(t.centres, randomUnit(r, dims))
	}
	return t
}

func (t *topics) make(n int) [][]float32 {
	dims := len(t.centres[0])
	out := make([][]float32, n)
	for i := range out {
		c := t.centres[t.r.IntN(len(t.centres))]
		v := make([]float32, dims)
		for j := range v {
			v[j] = c[j] + t.spread*float32(t.r.NormFloat64())*8/float32(dims)
		}
		Normalize(v)
		out[i] = v
	}
	return out
}

// TestHNSWRecallAgainstAnExactScan measures what a search returns: the
// graph's 50 candidates, scored again exactly (as Index does from float16),
// against the exact top 10. Against an exact scan of the same int8 vectors the
// graph alone measured 1.000 at 100,000; what int8 loses, rescoring gets back.
func TestHNSWRecallAgainstAnExactScan(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	const dims, k = 128, 10
	n, queries := *hnswSize, 200
	if raceOn && n == 5000 {
		n, queries = 1000, 40
	}
	for _, spread := range []float32{1, 0.35} {
		tp := newTopics(r, dims, spread)
		all := tp.make(n)
		g := newGraph(dims)
		began := time.Now()
		for i, v := range all {
			g.add(int64(i), "/f/x", 0, v, 0)
		}
		built := time.Since(began)
		everything := func(string, int64) bool { return true }
		hit := 0
		var took time.Duration
		for range queries {
			q := tp.make(1)[0]
			ids := make([]int, n)
			for i := range ids {
				ids[i] = i
			}
			slices.SortFunc(ids, func(a, b int) int {
				if dot(q, all[a]) > dot(q, all[b]) {
					return -1
				}
				return 1
			})
			began := time.Now()
			got := g.search(q, candidates, everything, 1)
			took += time.Since(began)
			slices.SortFunc(got, func(a, b scored) int {
				if dot(q, all[a.id]) > dot(q, all[b.id]) {
					return -1
				}
				return 1
			})
			for _, s := range got[:k] {
				if slices.Contains(ids[:k], int(s.id)) {
					hit++
				}
			}
		}
		recall := float64(hit) / float64(queries*k)
		t.Logf("%d vectors of %d, spread %.2f: built in %s; recall@10 %.3f; a search for 50 %s",
			n, dims, spread, built.Round(time.Millisecond), recall, (took / time.Duration(queries)).Round(time.Microsecond))
		if recall < 0.95 {
			t.Errorf("spread %.2f: recall@10 = %.3f, below 0.95", spread, recall)
		}
	}
}

func TestHNSWRemovesAndRebuilds(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	g := newGraph(32)
	size := 2000
	if raceOn {
		size = 600
	}
	for i := range size {
		path := "/f/a"
		if i%2 == 1 {
			path = "/f/b"
		}
		g.add(int64(i), path, int64(i), randomUnit(r, 32), 0)
	}
	g.removeFile("/f/a")
	q := randomUnit(r, 32)
	for _, s := range g.search(q, 20, func(string, int64) bool { return true }, 1) {
		if s.id%2 == 0 {
			t.Fatalf("a removed node %d came back", s.id)
		}
	}
	if g.live() != size/2 {
		t.Fatalf("live = %d", g.live())
	}
	again := g.rebuilt()
	if len(again.ids) != size/2 || again.gone != 0 {
		t.Fatalf("rebuilt: %d nodes, %d dead", len(again.ids), again.gone)
	}
	if got := again.search(q, 5, func(string, int64) bool { return true }, 1); len(got) != 5 {
		t.Fatalf("after rebuilding: %d", len(got))
	}
	// A filter that keeps few still finds them.
	few := again.search(q, 5, func(_ string, mtime int64) bool { return mtime%100 == 1 }, 0.01)
	if len(few) != 5 {
		t.Errorf("a narrow filter found %d of 5", len(few))
	}
	for _, s := range few {
		if s.id%100 != 1 {
			t.Errorf("%d does not pass the filter", s.id)
		}
	}
}
