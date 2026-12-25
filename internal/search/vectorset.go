package search

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// When a model's vectors move to an HNSW graph, and back: an exact scan is
// fast enough below about 20,000 (2 to 4 ms), and the gap keeps it from
// flapping.
const (
	graphAbove  = 20000
	graphBelow  = 15000
	deadRebuild = 0.2
	// DefaultMaxBytes is how much memory an account's vectors may take.
	DefaultMaxBytes = 512 << 20
	// narrowFilter is how few passages a filter may keep before they are
	// scanned exactly, where a graph finds them poorly.
	narrowFilter = 2000
)

// op is a change made while a graph is being built, to replay on it.
type op struct {
	add    bool
	id     int64
	path   string
	mtime  int64
	data   []int8
	scale  float32
	sum    uint64
	folder bool // remove everything under path, but for what is kept
	kept   []string
}

// modelIndex is one model's vectors: an exact scan, or a graph.
type modelIndex struct {
	dims     int
	flat     *flat
	graph    *graph
	building bool
	log      []op
	dirty    bool
}

func (m *modelIndex) size() int {
	if m.graph != nil {
		return m.graph.live()
	}
	return len(m.flat.ids)
}

func (m *modelIndex) bytes() int {
	if m.graph != nil {
		return m.graph.bytes()
	}
	return len(m.flat.data) + 32*len(m.flat.ids)
}

// Vectors are every model's vectors of an account, in memory.
type Vectors struct {
	mu     sync.RWMutex
	models map[string]*modelIndex
	builds sync.WaitGroup
	// Dir, when set, is where graphs are saved, so a restart need not build
	// them again. MaxBytes bounds the memory of all of them (default 512 MB);
	// vectors beyond it are not kept, and their passages are found by words.
	Dir      string
	MaxBytes int
	overCap  map[string]int
	loading  bool
	// onBuilt, when set, hears that a graph was built; above and below,
	// when set, replace graphAbove and graphBelow (tests).
	onBuilt      func(model string)
	above, below int
}

func (vs *Vectors) graphSizes() (int, int) {
	if vs.above > 0 {
		return vs.above, vs.below
	}
	return graphAbove, graphBelow
}

func (vs *Vectors) model(name string, dims int) *modelIndex {
	if vs.models == nil {
		vs.models = map[string]*modelIndex{}
	}
	m := vs.models[name]
	if m == nil || m.dims != dims {
		// A model whose size changed starts again.
		m = &modelIndex{dims: dims, flat: &flat{dims: dims}}
		vs.models[name] = m
	}
	return m
}

func (vs *Vectors) total() int {
	n := 0
	for _, m := range vs.models {
		n += m.bytes()
	}
	return n
}

// Add keeps a passage's vector, of unit length, with the checksum of what is
// stored, unless memory is full.
func (vs *Vectors) Add(model string, id int64, path string, mtime int64, v []float32, sum uint64) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	m := vs.model(model, len(v))
	most := vs.MaxBytes
	if most == 0 {
		most = DefaultMaxBytes
	}
	if vs.total()+len(v)+32 > most {
		if vs.overCap == nil {
			vs.overCap = map[string]int{}
		}
		vs.overCap[model]++
		return
	}
	data := make([]int8, len(v))
	scale := quantize(v, data)
	if m.graph != nil {
		m.graph.addQuantized(id, path, mtime, data, scale, sum)
		m.dirty = true
	} else {
		if i, ok := m.flat.at[id]; ok {
			copy(m.flat.data[i*m.dims:(i+1)*m.dims], data)
			m.flat.scales[i], m.flat.paths[i], m.flat.mtimes[i], m.flat.sums[i] = scale, path, mtime, sum
		} else {
			m.flat.addQuantized(id, path, mtime, data, scale, sum)
		}
	}
	if m.building {
		m.log = append(m.log, op{add: true, id: id, path: path, mtime: mtime, data: data, scale: scale, sum: sum})
	}
	vs.reshape(model, m)
}

// RemoveFile drops a file's vectors, of every model.
func (vs *Vectors) RemoveFile(path string) { vs.remove(path, false, nil) }

// RemoveUnder drops the vectors of every file under a folder, but for those
// under the folders kept.
func (vs *Vectors) RemoveUnder(folder string, kept ...string) { vs.remove(folder, true, kept) }

func (vs *Vectors) remove(path string, folder bool, kept []string) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	for name, m := range vs.models {
		switch {
		case m.graph != nil && folder:
			m.graph.removeUnder(path, kept)
			m.dirty = true
		case m.graph != nil:
			m.graph.removeFile(path)
			m.dirty = true
		case folder:
			m.flat.removeWhere(func(p string) bool { return under(p, path, kept) })
		default:
			m.flat.removeWhere(func(p string) bool { return p == path })
		}
		if m.building {
			m.log = append(m.log, op{path: path, folder: folder, kept: kept})
		}
		vs.reshape(name, m)
	}
}

// Len is how many vectors a model has in memory.
func (vs *Vectors) Len(model string) int {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	if m := vs.models[model]; m != nil {
		return m.size()
	}
	return 0
}

// OverCap is how many vectors were not kept for want of memory.
func (vs *Vectors) OverCap() int {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	n := 0
	for _, c := range vs.overCap {
		n += c
	}
	return n
}

// Settle waits for graphs being built.
func (vs *Vectors) Settle() { vs.builds.Wait() }

// reshape moves a model between an exact scan and a graph as its size
// changes, and builds a graph again when a fifth of it is dead. Called with
// the lock held.
func (vs *Vectors) reshape(name string, m *modelIndex) {
	if m.building || vs.loading {
		return
	}
	above, below := vs.graphSizes()
	switch {
	case m.graph == nil && len(m.flat.ids) > above:
		vs.build(name, m, func() *graph {
			g := newGraph(m.dims)
			return g
		}, m.flat)
	case m.graph != nil && m.graph.live() < below:
		// Small again: an exact scan of the live nodes.
		f := &flat{dims: m.dims}
		g := m.graph
		for i := range g.ids {
			if !g.dead[i] {
				f.addQuantized(g.ids[i], g.paths[i], g.mtimes[i], g.vec(uint32(i)), g.scales[i], g.sums[i])
			}
		}
		m.flat, m.graph = f, nil
		vs.forget(name)
	case m.graph != nil && float64(m.graph.gone) > deadRebuild*float64(len(m.graph.ids)):
		vs.build(name, m, func() *graph { return newGraph(m.dims) }, nil)
	}
}

// build makes a graph in the background from a snapshot, while searches go
// on with what there is; changes made meanwhile are logged and replayed on it
// before it takes over. Called with the lock held.
func (vs *Vectors) build(name string, m *modelIndex, fresh func() *graph, from *flat) {
	// The snapshot: the exact scan's vectors, or the old graph's live nodes.
	type node struct {
		id    int64
		path  string
		mtime int64
		data  []int8
		scale float32
		sum   uint64
	}
	var snap []node
	if from != nil {
		for i := range from.ids {
			snap = append(snap, node{from.ids[i], from.paths[i], from.mtimes[i], append([]int8(nil), from.data[i*m.dims:(i+1)*m.dims]...), from.scales[i], from.sums[i]})
		}
	} else {
		g := m.graph
		for i := range g.ids {
			if !g.dead[i] {
				snap = append(snap, node{g.ids[i], g.paths[i], g.mtimes[i], append([]int8(nil), g.vec(uint32(i))...), g.scales[i], g.sums[i]})
			}
		}
	}
	m.building, m.log = true, nil
	vs.builds.Add(1)
	go func() {
		defer vs.builds.Done()
		g := fresh()
		for _, n := range snap {
			g.addQuantized(n.id, n.path, n.mtime, n.data, n.scale, n.sum)
		}
		vs.mu.Lock()
		for _, o := range m.log {
			switch {
			case o.add:
				g.addQuantized(o.id, o.path, o.mtime, o.data, o.scale, o.sum)
			case o.folder:
				g.removeUnder(o.path, o.kept)
			default:
				g.removeFile(o.path)
			}
		}
		// Only if this model is still the one being built for.
		if vs.models[name] == m {
			m.graph, m.flat, m.building, m.log, m.dirty = g, &flat{dims: m.dims}, false, nil, true
			// What changed meanwhile may call for another move: back to a
			// scan, or another rebuild.
			vs.reshape(name, m)
		}
		hook := vs.onBuilt
		vs.mu.Unlock()
		vs.Save(name)
		if hook != nil {
			hook(name)
		}
	}()
}

// search returns the k closest passages that keep passes.
func (vs *Vectors) search(model string, q []float32, k int, keep func(string, int64) bool) []scored {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	m := vs.models[model]
	if m == nil {
		return nil
	}
	if m.graph == nil {
		return m.flat.search(q, k, keep)
	}
	g := m.graph
	// How many a filter keeps: few are scanned exactly; more search the graph
	// with a longer candidate list, in proportion.
	kept := 0
	var few []uint32
	for i := range g.ids {
		if !g.dead[i] && keep(g.paths[i], g.mtimes[i]) {
			kept++
			if len(few) <= narrowFilter {
				few = append(few, uint32(i))
			}
		}
	}
	if kept <= narrowFilter {
		return g.scan(q, k, few)
	}
	return g.search(q, k, keep, float64(kept)/float64(g.live()))
}

// graphFile is where a model's graph is saved.
func (vs *Vectors) graphFile(model string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, model)
	return filepath.Join(vs.Dir, "search-"+safe+".hnsw")
}

// forget removes a model's saved graph.
func (vs *Vectors) forget(model string) {
	if vs.Dir != "" {
		os.Remove(vs.graphFile(model))
	}
}

// Save writes a model's graph, if it changed, to a new file put in place in
// one step, so a crash leaves the old one or the new one.
func (vs *Vectors) Save(model string) error {
	if vs.Dir == "" {
		return nil
	}
	vs.mu.Lock()
	defer vs.mu.Unlock()
	m := vs.models[model]
	if m == nil || m.graph == nil || !m.dirty {
		return nil
	}
	path := vs.graphFile(model)
	tmp, err := os.CreateTemp(vs.Dir, ".search-*.hnsw")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := m.graph.save(tmp); err != nil {
		tmp.Close()
		return fmt.Errorf("save the search graph: %w", err)
	}
	// On the disk before it takes the old one's place.
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	m.dirty = false
	return nil
}

// SaveAll saves every graph that changed.
func (vs *Vectors) SaveAll() error {
	vs.mu.RLock()
	var names []string
	for name := range vs.models {
		names = append(names, name)
	}
	vs.mu.RUnlock()
	for _, name := range names {
		if err := vs.Save(name); err != nil {
			return err
		}
	}
	return nil
}

// beginLoad holds back moving between scans and graphs while memory is
// filled from the store.
func (vs *Vectors) beginLoad() {
	vs.mu.Lock()
	vs.loading = true
	vs.overCap = nil
	vs.mu.Unlock()
}

// endLoad takes up each big model's saved graph, if there is one, after
// checking it against what was loaded: nodes the store no longer holds, or
// holds otherwise, are marked dead, and vectors the graph lacks are added.
// Without a usable file, a graph is built in the background.
func (vs *Vectors) endLoad() {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.loading = false
	above, _ := vs.graphSizes()
	for name, m := range vs.models {
		if len(m.flat.ids) <= above {
			continue
		}
		if g := vs.readGraph(name, m.dims); g != nil {
			f := m.flat
			for i := range g.ids {
				if g.dead[i] {
					continue
				}
				if j, ok := f.at[g.ids[i]]; !ok || f.sums[j] != g.sums[i] {
					g.markDead(uint32(i))
				}
			}
			for j, id := range f.ids {
				if _, ok := g.at[id]; !ok {
					g.addQuantized(id, f.paths[j], f.mtimes[j], f.data[j*m.dims:(j+1)*m.dims], f.scales[j], f.sums[j])
				}
			}
			m.graph, m.flat = g, &flat{dims: m.dims}
		}
		vs.reshape(name, m)
	}
}

func (vs *Vectors) readGraph(model string, dims int) *graph {
	if vs.Dir == "" {
		return nil
	}
	f, err := os.Open(vs.graphFile(model))
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	g, err := loadGraph(f, info.Size())
	if err != nil || g.dims != dims {
		return nil
	}
	return g
}
