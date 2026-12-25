package search

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func exactTop(all map[int64][]float32, q []float32, k int) []int64 {
	var ids []int64
	for id := range all {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b int64) int {
		if dot(q, all[a]) > dot(q, all[b]) {
			return -1
		}
		return 1
	})
	return ids[:min(k, len(ids))]
}

func TestVectorsMoveToAGraphAndBack(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	dir := t.TempDir()
	vs := &Vectors{Dir: dir, above: 300, below: 200}
	built := make(chan string, 4)
	vs.onBuilt = func(m string) { built <- m }
	all := map[int64][]float32{}
	path := func(id int64) string { return fmt.Sprintf("/notes/f%d.md", id%50) }
	for id := range int64(400) {
		v := randomUnit(r, 64)
		all[id] = v
		vs.Add("m", id, path(id), id, v, uint64(id))
	}
	<-built
	vs.Settle()
	vs.mu.RLock()
	m := vs.models["m"]
	if m.graph == nil || m.graph.live() != 400 || len(m.flat.ids) != 0 {
		t.Fatalf("after 400: graph %v, %d in the scan", m.graph != nil, len(m.flat.ids))
	}
	vs.mu.RUnlock()
	everything := func(string, int64) bool { return true }
	q := randomUnit(r, 64)
	got := vs.search("m", q, 10, everything)
	if len(got) != 10 {
		t.Fatalf("search found %d", len(got))
	}
	want := exactTop(all, q, 10)
	hit := 0
	for _, g := range got {
		if slices.Contains(want, g.id) {
			hit++
		}
	}
	if hit < 9 {
		t.Errorf("the graph found %d of the top 10", hit)
	}
	// A narrow filter is scanned exactly.
	narrow := vs.search("m", q, 3, func(p string, _ int64) bool { return p == "/notes/f7.md" })
	for _, g := range narrow {
		if path(g.id) != "/notes/f7.md" {
			t.Errorf("%d passed the filter", g.id)
		}
	}
	if len(narrow) != 3 {
		t.Errorf("narrow: %d", len(narrow))
	}

	// Saved, then a restart checks the file against the store: 10 passages
	// gone and 5 changed since.
	if err := vs.Save("m"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "search-m.hnsw")); err != nil {
		t.Fatal(err)
	}
	again := &Vectors{Dir: dir, above: 300, below: 200}
	again.onBuilt = func(string) { t.Error("a graph was built again although one was saved") }
	again.beginLoad()
	for id := range int64(400) {
		if id < 10 {
			continue // gone
		}
		v, sum := all[id], uint64(id)
		if id < 15 {
			v, sum = randomUnit(r, 64), uint64(1000+id) // changed
			all[id] = v
		}
		again.Add("m", id, path(id), id, v, sum)
	}
	again.endLoad()
	again.Settle()
	if again.Len("m") != 390 {
		t.Fatalf("after the restart: %d", again.Len("m"))
	}
	for _, g := range again.search("m", all[12], 1, everything) {
		if g.id != 12 {
			t.Errorf("a changed passage's new vector finds %d, not itself", g.id)
		}
	}
	for _, g := range again.search("m", q, 50, everything) {
		if g.id < 10 {
			t.Errorf("a gone passage %d came back", g.id)
		}
	}

	// A fifth dead: built again, in the background.
	built = make(chan string, 4)
	again.onBuilt = func(m string) { built <- m }
	for f := range 10 {
		again.RemoveFile(fmt.Sprintf("/notes/f%d.md", f+10))
	}
	<-built
	again.Settle()
	again.mu.RLock()
	// Removals made while it was built are replayed on it, so a few may be
	// dead, but far fewer than the fifth that brought the rebuild.
	if g := again.models["m"].graph; g == nil || float64(g.gone) > deadRebuild*float64(len(g.ids)) {
		t.Fatalf("after the rebuild: %v", g != nil)
	}
	again.mu.RUnlock()
	// Small again: back to an exact scan, and the saved graph goes.
	for f := range 50 {
		again.RemoveFile(fmt.Sprintf("/notes/f%d.md", f))
		if again.Len("m") < 200 {
			break
		}
	}
	again.Settle()
	again.mu.RLock()
	if again.models["m"].graph != nil {
		t.Error("still a graph below 200")
	}
	again.mu.RUnlock()
	if _, err := os.Stat(filepath.Join(dir, "search-m.hnsw")); err == nil {
		t.Error("the saved graph stayed")
	}
}

func TestVectorsKeepToTheirMemory(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	vs := &Vectors{MaxBytes: 50 * (64 + 32)}
	for id := range int64(80) {
		vs.Add("m", id, "/f/a", 0, randomUnit(r, 64), 0)
	}
	if vs.Len("m") >= 80 || vs.OverCap() == 0 || vs.Len("m")+vs.OverCap() != 80 {
		t.Errorf("kept %d, over the cap %d", vs.Len("m"), vs.OverCap())
	}
}

func TestASavedGraphOfAnotherKindIsNotRead(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "search-m.hnsw"), []byte("not a graph"), 0o600)
	vs := &Vectors{Dir: dir}
	if g := vs.readGraph("m", 64); g != nil {
		t.Fatal("a broken file was read")
	}
}

// A saved graph that was damaged is not read: one whose links lead nowhere
// would stop the daemon at every start.
func TestADamagedGraphIsNotRead(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	g := newGraph(16)
	for id := range int64(300) {
		v := randomUnit(r, 16)
		data := make([]int8, 16)
		scale := quantize(v, data)
		g.addQuantized(id, "/f/a", 0, data, scale, 1)
	}
	var whole bytes.Buffer
	if err := g.save(&whole); err != nil {
		t.Fatal(err)
	}
	if _, err := loadGraph(bytes.NewReader(whole.Bytes()), int64(whole.Len())); err != nil {
		t.Fatalf("a good graph: %v", err)
	}
	read := 0
	for at := 0; at < whole.Len(); at += 7 {
		broken := bytes.Clone(whole.Bytes())
		for i := at; i < min(at+4, len(broken)); i++ {
			broken[i] = 0xff
		}
		got, err := loadGraph(bytes.NewReader(broken), int64(len(broken)))
		if err != nil {
			continue
		}
		// What is still read must be safe to use.
		read++
		got.search(randomUnit(r, 16), 5, func(string, int64) bool { return true }, 1)
		got.addQuantized(1000, "/f/b", 0, make([]int8, 16), 1, 1)
	}
	if read == 0 {
		t.Error("damage to a vector alone should not lose the graph")
	}
	if _, err := loadGraph(bytes.NewReader(whole.Bytes()[:whole.Len()/2]), int64(whole.Len()/2)); err == nil {
		t.Error("half a graph was read")
	}
}
