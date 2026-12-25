package search

import (
	"bufio"
	"container/heap"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
)

// HNSW settings (Malkov and Yashunin): M neighbours a node on the upper
// layers, twice that on layer 0, a candidate list of efConstruction while
// building.
const (
	hnswM   = 16
	hnswM0  = 2 * hnswM
	hnswEfC = 200
	// minEf is the smallest candidate list of a search.
	minEf = 64
)

// graph is an HNSW graph over int8 vectors. Nodes keep their number for life:
// a removed one is marked dead, skipped in results but still used to find the
// way, until the graph is built again.
type graph struct {
	dims   int
	ids    []int64
	paths  []string
	mtimes []int64
	scales []float32
	sums   []uint64
	data   []int8
	levels []uint8
	// base holds each node's layer-0 neighbours, hnswM0 slots a node, and
	// baseN how many are used; upper holds the few nodes on higher layers.
	base   []uint32
	baseN  []uint8
	upper  []map[uint32][]uint32
	dead   []bool
	gone   int
	entry  int
	top    int
	at     map[int64]uint32
	byPath map[string][]uint32
	rng    *rand.Rand
}

func newGraph(dims int) *graph {
	return &graph{dims: dims, entry: -1, at: map[int64]uint32{}, byPath: map[string][]uint32{}, rng: rand.New(rand.NewPCG(1, uint64(dims)))}
}

func (g *graph) vec(i uint32) []int8 { return g.data[int(i)*g.dims : (int(i)+1)*g.dims] }

// sim is how close two nodes are: a higher number is closer.
func (g *graph) sim(a, b uint32) float32 {
	return float32(dot8(g.vec(a), g.vec(b))) * g.scales[a] * g.scales[b]
}

func (g *graph) simTo(q []int8, qs float32, b uint32) float32 {
	return float32(dot8(q, g.vec(b))) * qs * g.scales[b]
}

func (g *graph) neighbours(i uint32, level int) []uint32 {
	if level == 0 {
		return g.base[int(i)*hnswM0 : int(i)*hnswM0+int(g.baseN[i])]
	}
	return g.upper[level-1][i]
}

func (g *graph) setNeighbours(i uint32, level int, ns []uint32) {
	if level == 0 {
		copy(g.base[int(i)*hnswM0:], ns)
		g.baseN[i] = uint8(len(ns))
		return
	}
	g.upper[level-1][i] = append(g.upper[level-1][i][:0], ns...)
}

// live counts the nodes not removed.
func (g *graph) live() int { return len(g.ids) - g.gone }

// visited marks nodes seen in one search; a generation number means it is
// never cleared, only reused.
type visited struct {
	marks []uint32
	gen   uint32
}

var visitedPool = sync.Pool{New: func() any { return &visited{} }}

func (v *visited) reset(n int) {
	if len(v.marks) < n {
		v.marks = make([]uint32, n+n/2)
		v.gen = 0
	}
	v.gen++
	if v.gen == 0 {
		clear(v.marks)
		v.gen = 1
	}
}

func (v *visited) see(i uint32) bool {
	if v.marks[i] == v.gen {
		return false
	}
	v.marks[i] = v.gen
	return true
}

// cand is a node and how close it is.
type cand struct {
	n uint32
	s float32
}

type nearFirst []cand // a max-heap by closeness

func (h nearFirst) Len() int           { return len(h) }
func (h nearFirst) Less(i, j int) bool { return h[i].s > h[j].s }
func (h nearFirst) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *nearFirst) Push(x any)        { *h = append(*h, x.(cand)) }
func (h *nearFirst) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

type farFirst []cand // a min-heap by closeness

func (h farFirst) Len() int           { return len(h) }
func (h farFirst) Less(i, j int) bool { return h[i].s < h[j].s }
func (h farFirst) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *farFirst) Push(x any)        { *h = append(*h, x.(cand)) }
func (h *farFirst) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// searchLayer is a beam search on one layer from the entry points, keeping
// the ef closest nodes for which keep holds. Every node guides the way.
func (g *graph) searchLayer(sim func(uint32) float32, entries []cand, ef, level int, keep func(uint32) bool) []cand {
	v := visitedPool.Get().(*visited)
	defer visitedPool.Put(v)
	v.reset(len(g.ids))
	todo := nearFirst{}
	found := farFirst{}
	for _, e := range entries {
		v.see(e.n)
		heap.Push(&todo, e)
		if keep(e.n) {
			heap.Push(&found, e)
		}
	}
	for todo.Len() > 0 {
		c := heap.Pop(&todo).(cand)
		if found.Len() >= ef && c.s < found[0].s {
			break
		}
		for _, n := range g.neighbours(c.n, level) {
			if !v.see(n) {
				continue
			}
			s := sim(n)
			if found.Len() < ef || s > found[0].s {
				heap.Push(&todo, cand{n, s})
				if keep(n) {
					heap.Push(&found, cand{n, s})
					if found.Len() > ef {
						heap.Pop(&found)
					}
				}
			}
		}
	}
	out := []cand(found)
	slices.SortFunc(out, func(a, b cand) int {
		if a.s > b.s {
			return -1
		}
		if a.s < b.s {
			return 1
		}
		return 0
	})
	return out
}

// choose picks up to m neighbours by the heuristic: a candidate is kept only
// if it is closer to the node than to any kept, so the graph reaches across
// clusters rather than only within them.
func (g *graph) choose(cands []cand, m int) []uint32 {
	var out []uint32
	for _, c := range cands {
		if len(out) >= m {
			break
		}
		ok := true
		for _, o := range out {
			if g.sim(c.n, o) > c.s {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, c.n)
		}
	}
	// Fill up from the rest, so a node is never short of neighbours.
	for _, c := range cands {
		if len(out) >= m {
			break
		}
		if !slices.Contains(out, c.n) {
			out = append(out, c.n)
		}
	}
	return out
}

func (g *graph) add(id int64, path string, mtime int64, v []float32, sum uint64) {
	if old, ok := g.at[id]; ok && !g.dead[old] {
		g.markDead(old)
	}
	n := uint32(len(g.ids))
	g.ids, g.paths, g.mtimes, g.sums = append(g.ids, id), append(g.paths, path), append(g.mtimes, mtime), append(g.sums, sum)
	g.data = append(g.data, make([]int8, g.dims)...)
	g.scales = append(g.scales, quantize(v, g.vec(n)))
	g.insert(n)
	g.at[id] = n
	g.byPath[path] = append(g.byPath[path], n)
}

// addQuantized adds a node already in int8, as when building again.
func (g *graph) addQuantized(id int64, path string, mtime int64, data []int8, scale float32, sum uint64) {
	if old, ok := g.at[id]; ok && !g.dead[old] {
		g.markDead(old)
	}
	n := uint32(len(g.ids))
	g.ids, g.paths, g.mtimes, g.sums = append(g.ids, id), append(g.paths, path), append(g.mtimes, mtime), append(g.sums, sum)
	g.data = append(g.data, data...)
	g.scales = append(g.scales, scale)
	g.insert(n)
	g.at[id] = n
	g.byPath[path] = append(g.byPath[path], n)
}

func (g *graph) insert(n uint32) {
	level := int(math.Floor(-math.Log(g.rng.Float64()+1e-12) / math.Log(hnswM)))
	level = min(level, 15)
	g.levels = append(g.levels, uint8(level))
	g.base = append(g.base, make([]uint32, hnswM0)...)
	g.baseN = append(g.baseN, 0)
	g.dead = append(g.dead, false)
	for len(g.upper) < level {
		g.upper = append(g.upper, map[uint32][]uint32{})
	}
	if g.entry < 0 {
		g.entry, g.top = int(n), level
		return
	}
	sim := func(o uint32) float32 { return g.sim(n, o) }
	all := func(uint32) bool { return true }
	ep := []cand{{uint32(g.entry), sim(uint32(g.entry))}}
	for l := g.top; l > level; l-- {
		ep = g.searchLayer(sim, ep, 1, l, all)[:1]
	}
	for l := min(level, g.top); l >= 0; l-- {
		found := g.searchLayer(sim, ep, hnswEfC, l, all)
		m := hnswM
		if l == 0 {
			m = hnswM0
		}
		chosen := g.choose(found, m)
		g.setNeighbours(n, l, chosen)
		for _, o := range chosen {
			ns := g.neighbours(o, l)
			if len(ns) < m {
				g.setNeighbours(o, l, append(slices.Clone(ns), n))
				continue
			}
			// Full: keep the best m of its neighbours and the new node.
			cs := make([]cand, 0, len(ns)+1)
			for _, x := range append(slices.Clone(ns), n) {
				cs = append(cs, cand{x, g.sim(o, x)})
			}
			slices.SortFunc(cs, func(a, b cand) int {
				if a.s > b.s {
					return -1
				}
				return 1
			})
			g.setNeighbours(o, l, g.choose(cs, m))
		}
		ep = found
	}
	if level > g.top {
		g.entry, g.top = int(n), level
	}
}

func (g *graph) markDead(n uint32) {
	if !g.dead[n] {
		g.dead[n] = true
		g.gone++
		delete(g.at, g.ids[n])
	}
}

// removeFile marks a file's nodes dead.
func (g *graph) removeFile(path string) {
	for _, n := range g.byPath[path] {
		g.markDead(n)
	}
	delete(g.byPath, path)
}

func (g *graph) removeUnder(folder string) {
	for path, nodes := range g.byPath {
		if len(path) > len(folder) && path[:len(folder)+1] == folder+"/" {
			for _, n := range nodes {
				g.markDead(n)
			}
			delete(g.byPath, path)
		}
	}
}

// search returns the k closest live nodes that keep passes, closest first.
// The candidate list grows when the filter keeps few, so that a narrow
// filter still finds enough.
func (g *graph) search(q []float32, k int, keep func(path string, mtime int64) bool, share float64) []scored {
	if g.entry < 0 || len(q) != g.dims || k <= 0 {
		return nil
	}
	q8 := make([]int8, g.dims)
	qs := quantize(q, q8)
	sim := func(o uint32) float32 { return g.simTo(q8, qs, o) }
	ef := max(minEf, 4*k)
	if share > 0 && share < 1 {
		ef = min(int(float64(ef)/share), 2000)
	}
	ep := []cand{{uint32(g.entry), sim(uint32(g.entry))}}
	all := func(uint32) bool { return true }
	for l := g.top; l > 0; l-- {
		ep = g.searchLayer(sim, ep, 1, l, all)[:1]
	}
	found := g.searchLayer(sim, ep, ef, 0, func(n uint32) bool { return !g.dead[n] && keep(g.paths[n], g.mtimes[n]) })
	out := make([]scored, 0, k)
	for _, c := range found[:min(k, len(found))] {
		out = append(out, scored{g.ids[c.n], c.s})
	}
	return out
}

// rebuilt is the graph built again from its live nodes, dropping the dead.
func (g *graph) rebuilt() *graph {
	out := newGraph(g.dims)
	for i := range g.ids {
		if !g.dead[i] {
			out.addQuantized(g.ids[i], g.paths[i], g.mtimes[i], g.vec(uint32(i)), g.scales[i], g.sums[i])
		}
	}
	return out
}

// bytes estimates the graph's memory.
func (g *graph) bytes() int {
	return len(g.data) + 4*len(g.base) + 8*len(g.ids) + 16*len(g.ids)
}

// checksum identifies a stored vector, so a saved graph can tell whether a
// node still holds what the database holds.
func checksum(vec []byte) uint64 {
	h := uint64(14695981039346656037)
	for _, b := range vec {
		h ^= uint64(b)
		h *= 1099511628211
	}
	return h
}

var errNoSense = errors.New("a saved graph that makes no sense")

// graphMagic starts a saved graph; a file of another version is not read.
const graphMagic = "AETHER-HNSW-1\n"

// save writes the graph, with each node's checksum.
func (g *graph) save(w io.Writer) error {
	bw := bufio.NewWriter(w)
	put := func(v any) error { return binary.Write(bw, binary.LittleEndian, v) }
	if _, err := bw.WriteString(graphMagic); err != nil {
		return err
	}
	n := len(g.ids)
	for _, v := range []any{int64(g.dims), int64(n), int64(g.entry), int64(g.top), int64(len(g.upper))} {
		if err := put(v); err != nil {
			return err
		}
	}
	for _, v := range []any{g.ids, g.mtimes, g.scales, g.data, g.levels, g.base, g.baseN, g.dead, g.sums} {
		if err := put(v); err != nil {
			return err
		}
	}
	for _, p := range g.paths {
		if err := put(int32(len(p))); err != nil {
			return err
		}
		if _, err := bw.WriteString(p); err != nil {
			return err
		}
	}
	for _, layer := range g.upper {
		if err := put(int64(len(layer))); err != nil {
			return err
		}
		for node, ns := range layer {
			if err := put(node); err != nil {
				return err
			}
			if err := put(uint8(len(ns))); err != nil {
				return err
			}
			if err := put(ns); err != nil {
				return err
			}
		}
	}
	return bw.Flush()
}

// loadGraph reads a saved graph of size bytes and its nodes' checksums. What
// it gives is safe to search: every link leads to a node.
func loadGraph(r io.Reader, size int64) (*graph, error) {
	br := bufio.NewReader(r)
	get := func(v any) error { return binary.Read(br, binary.LittleEndian, v) }
	magic := make([]byte, len(graphMagic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != graphMagic {
		return nil, errors.New("not a saved graph of this version")
	}
	var dims, n, entry, top, layers int64
	for _, v := range []*int64{&dims, &n, &entry, &top, &layers} {
		if err := get(v); err != nil {
			return nil, err
		}
	}
	if dims <= 0 || dims > MaxDims || n < 0 || n > size/(dims+4*hnswM0) || layers < 0 || layers > 16 ||
		entry < -1 || entry >= n || (entry < 0) != (n == 0) || top < 0 || top > layers {
		return nil, errNoSense
	}
	g := newGraph(int(dims))
	g.entry, g.top = int(entry), int(top)
	g.ids, g.mtimes, g.scales = make([]int64, n), make([]int64, n), make([]float32, n)
	g.data, g.levels = make([]int8, n*dims), make([]uint8, n)
	g.base, g.baseN, g.dead = make([]uint32, n*hnswM0), make([]uint8, n), make([]bool, n)
	g.sums = make([]uint64, n)
	for _, v := range []any{g.ids, g.mtimes, g.scales, g.data, g.levels, g.base, g.baseN, g.dead, g.sums} {
		if err := get(v); err != nil {
			return nil, err
		}
	}
	lead := func(ns []uint32) bool {
		return !slices.ContainsFunc(ns, func(to uint32) bool { return int64(to) >= n })
	}
	for i, b := range g.baseN {
		if b > hnswM0 || !lead(g.neighbours(uint32(i), 0)) {
			return nil, errNoSense
		}
	}
	g.paths = make([]string, n)
	for i := range g.paths {
		var l int32
		if err := get(&l); err != nil || l < 0 || l > 4096 {
			return nil, errNoSense
		}
		b := make([]byte, l)
		if _, err := io.ReadFull(br, b); err != nil {
			return nil, err
		}
		g.paths[i] = string(b)
	}
	for range layers {
		var count int64
		if err := get(&count); err != nil || count < 0 || count > n {
			return nil, errNoSense
		}
		layer := map[uint32][]uint32{}
		for range count {
			var node uint32
			var l uint8
			if err := get(&node); err != nil {
				return nil, err
			}
			if err := get(&l); err != nil {
				return nil, err
			}
			ns := make([]uint32, l)
			if err := get(ns); err != nil {
				return nil, err
			}
			if int64(node) >= n || l > hnswM || !lead(ns) {
				return nil, errNoSense
			}
			layer[node] = ns
		}
		g.upper = append(g.upper, layer)
	}
	for i := range g.ids {
		if g.dead[i] {
			g.gone++
			continue
		}
		g.at[g.ids[i]] = uint32(i)
		g.byPath[g.paths[i]] = append(g.byPath[g.paths[i]], uint32(i))
	}
	return g, nil
}

// scan scores the given nodes exactly, for a filter that keeps few.
func (g *graph) scan(q []float32, k int, nodes []uint32) []scored {
	if len(q) != g.dims || k <= 0 {
		return nil
	}
	q8 := make([]int8, g.dims)
	qs := quantize(q, q8)
	h := make(minHeap, 0, k+1)
	for _, n := range nodes {
		s := g.simTo(q8, qs, n)
		if len(h) < k {
			heap.Push(&h, scored{g.ids[n], s})
		} else if s > h[0].score {
			h[0] = scored{g.ids[n], s}
			heap.Fix(&h, 0)
		}
	}
	out := make([]scored, len(h))
	for i := len(h) - 1; i >= 0; i-- {
		out[i] = heap.Pop(&h).(scored)
	}
	return out
}
