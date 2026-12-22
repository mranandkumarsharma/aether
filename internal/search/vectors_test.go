package search

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

func randomUnit(r *rand.Rand, dims int) []float32 {
	v := make([]float32, dims)
	for i := range v {
		v[i] = float32(r.NormFloat64())
	}
	Normalize(v)
	return v
}

func dot(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func TestHalfPrecisionKeepsVectors(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	v := randomUnit(r, 768)
	back := DecodeHalf(EncodeHalf(v))
	if d := dot(v, back); d < 0.9999 {
		t.Errorf("cosine after float16 = %f", d)
	}
	for _, x := range []float32{0, 1, -1, 0.5, 1e-5, -65504, 3.14159} {
		got := fromHalf(toHalf(x))
		if math.Abs(float64(got-x)) > math.Abs(float64(x))*1e-3+1e-7 {
			t.Errorf("%g became %g", x, got)
		}
	}
	if Normalize([]float32{0, 0}) == nil || Normalize([]float32{float32(math.NaN())}) == nil || Normalize(nil) == nil {
		t.Error("a vector that cannot be used was accepted")
	}
}

func TestInt8IsCloseAndFlatSearchFindsTheNearest(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	const n, dims = 3000, 384
	var f flat
	f.dims = dims
	all := make([][]float32, n)
	for i := range all {
		all[i] = randomUnit(r, dims)
		f.add(int64(i), "/f/"+string(rune('a'+i%26)), int64(i), all[i])
	}
	q := randomUnit(r, dims)
	// Exact top 10.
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
	got := f.search(q, 10, func(string, int64) bool { return true })
	hit := 0
	for _, g := range got {
		if slices.Contains(ids[:10], int(g.id)) {
			hit++
		}
		if math.Abs(float64(g.score-dot(q, all[g.id]))) > 0.02 {
			t.Errorf("int8 score %f, exact %f", g.score, dot(q, all[g.id]))
		}
	}
	if hit < 8 {
		t.Errorf("recall@10 of int8 = %d/10", hit)
	}
	if got[0].score < got[len(got)-1].score {
		t.Error("not closest first")
	}
	// A filter is honoured, and removal leaves the rest intact.
	only := f.search(q, 5, func(_ string, mtime int64) bool { return mtime%2 == 0 })
	for _, g := range only {
		if g.id%2 != 0 {
			t.Errorf("filtered out %d came back", g.id)
		}
	}
	f.removeWhere(func(p string) bool { return p == "/f/a" })
	if len(f.ids) != n-(n+25)/26 || len(f.data) != len(f.ids)*dims || len(f.at) != len(f.ids) {
		t.Fatalf("after removing: %d ids, %d bytes", len(f.ids), len(f.data))
	}
	for i, id := range f.ids {
		if f.at[id] != i || f.paths[i] == "/f/a" {
			t.Fatalf("index broken at %d", i)
		}
	}
}

func TestQueriesThatAreExactTerms(t *testing.T) {
	for text, want := range map[string]bool{"INV-2291": true, `"oak shelves"`: true, "room 12": true, "kitchen quote": false, "what did I decide": false} {
		if identifierLike(text) != want {
			t.Errorf("%q", text)
		}
	}
	if taskText("local:nomic-embed-text", "x", true) != "search_query: x" || taskText("gemini:gemini-embedding-001", "x", true) != "x" {
		t.Error("task prefixes")
	}
}
