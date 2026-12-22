package search

import (
	"container/heap"
	"encoding/binary"
	"errors"
	"math"
)

// MaxDims is the most dimensions a vector may have.
const MaxDims = 4096

// ErrBadVector is returned for a vector that cannot be used.
var ErrBadVector = errors.New("the embedding model gave a vector that cannot be used")

// Normalize scales v to unit length in place, so that cosine similarity is a
// dot product.
func Normalize(v []float32) error {
	if len(v) == 0 || len(v) > MaxDims {
		return ErrBadVector
	}
	var sum float64
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return ErrBadVector
		}
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return ErrBadVector
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return nil
}

// EncodeHalf stores a vector at half precision (float16, little-endian): half
// the size of float32, with no loss that matters for ranking.
func EncodeHalf(v []float32) []byte {
	out := make([]byte, 2*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint16(out[2*i:], toHalf(x))
	}
	return out
}

// DecodeHalf reads a vector stored by EncodeHalf.
func DecodeHalf(b []byte) []float32 {
	out := make([]float32, len(b)/2)
	for i := range out {
		out[i] = fromHalf(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

func toHalf(f float32) uint16 {
	bits := math.Float32bits(f)
	sign := uint16(bits>>16) & 0x8000
	exp := int((bits>>23)&0xff) - 127 + 15
	mant := bits & 0x7fffff
	switch {
	case exp <= 0:
		if exp < -10 {
			return sign
		}
		mant |= 0x800000
		return sign | uint16(mant>>uint(14-exp))
	case exp >= 31:
		return sign | 0x7c00
	}
	// Round to nearest.
	half := sign | uint16(exp<<10) | uint16(mant>>13)
	if mant&0x1000 != 0 {
		half++
	}
	return half
}

func fromHalf(h uint16) float32 {
	sign := uint32(h&0x8000) << 16
	exp := uint32(h>>10) & 0x1f
	mant := uint32(h & 0x3ff)
	switch {
	case exp == 0:
		if mant == 0 {
			return math.Float32frombits(sign)
		}
		// Subnormal: normalise it.
		e := uint32(127 - 15 + 1)
		for mant&0x400 == 0 {
			mant <<= 1
			e--
		}
		mant &= 0x3ff
		return math.Float32frombits(sign | e<<23 | mant<<13)
	case exp == 31:
		return math.Float32frombits(sign | 0x7f800000 | mant<<13)
	}
	return math.Float32frombits(sign | (exp+127-15)<<23 | mant<<13)
}

// quantize turns a unit vector into int8, with the scale that undoes it.
func quantize(v []float32, into []int8) float32 {
	var most float32
	for _, x := range v {
		most = max(most, float32(math.Abs(float64(x))))
	}
	if most == 0 {
		return 0
	}
	scale := most / 127
	for i, x := range v {
		into[i] = int8(math.Round(float64(x / scale)))
	}
	return scale
}

// dot8 is the dot product of two int8 vectors, in int32.
func dot8(a, b []int8) int32 {
	var s0, s1, s2, s3 int32
	n := len(a) &^ 3
	for i := 0; i < n; i += 4 {
		s0 += int32(a[i]) * int32(b[i])
		s1 += int32(a[i+1]) * int32(b[i+1])
		s2 += int32(a[i+2]) * int32(b[i+2])
		s3 += int32(a[i+3]) * int32(b[i+3])
	}
	for i := n; i < len(a); i++ {
		s0 += int32(a[i]) * int32(b[i])
	}
	return s0 + s1 + s2 + s3
}

// flat holds one model's vectors in memory as int8, in one slab, and scans
// them all: exact, and fast enough up to tens of thousands of passages.
type flat struct {
	dims   int
	ids    []int64
	paths  []string
	mtimes []int64
	scales []float32
	sums   []uint64
	data   []int8
	at     map[int64]int
}

func (f *flat) add(id int64, path string, mtime int64, v []float32) {
	f.addSum(id, path, mtime, v, 0)
}

func (f *flat) addSum(id int64, path string, mtime int64, v []float32, sum uint64) {
	if f.at == nil {
		f.at = map[int64]int{}
	}
	if i, ok := f.at[id]; ok {
		f.scales[i] = quantize(v, f.data[i*f.dims:(i+1)*f.dims])
		f.paths[i], f.mtimes[i], f.sums[i] = path, mtime, sum
		return
	}
	f.at[id] = len(f.ids)
	f.ids, f.paths, f.mtimes, f.sums = append(f.ids, id), append(f.paths, path), append(f.mtimes, mtime), append(f.sums, sum)
	f.data = append(f.data, make([]int8, f.dims)...)
	f.scales = append(f.scales, quantize(v, f.data[len(f.data)-f.dims:]))
}

// addQuantized adds a vector already in int8.
func (f *flat) addQuantized(id int64, path string, mtime int64, data []int8, scale float32, sum uint64) {
	if f.at == nil {
		f.at = map[int64]int{}
	}
	f.at[id] = len(f.ids)
	f.ids, f.paths, f.mtimes, f.sums = append(f.ids, id), append(f.paths, path), append(f.mtimes, mtime), append(f.sums, sum)
	f.data = append(f.data, data...)
	f.scales = append(f.scales, scale)
}

// removeWhere drops every vector whose path matches, moving the last into
// each gap.
func (f *flat) removeWhere(match func(path string) bool) {
	for i := 0; i < len(f.ids); {
		if !match(f.paths[i]) {
			i++
			continue
		}
		last := len(f.ids) - 1
		delete(f.at, f.ids[i])
		if i != last {
			f.ids[i], f.paths[i], f.mtimes[i], f.scales[i], f.sums[i] = f.ids[last], f.paths[last], f.mtimes[last], f.scales[last], f.sums[last]
			copy(f.data[i*f.dims:(i+1)*f.dims], f.data[last*f.dims:])
			f.at[f.ids[i]] = i
		}
		f.ids, f.paths, f.mtimes, f.scales, f.sums = f.ids[:last], f.paths[:last], f.mtimes[:last], f.scales[:last], f.sums[:last]
		f.data = f.data[:last*f.dims]
	}
}

// scored is a passage and how close it is.
type scored struct {
	id    int64
	score float32
}

type minHeap []scored

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].score < h[j].score }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(scored)) }
func (h *minHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// search returns the k closest passages that keep passes, closest first.
func (f *flat) search(q []float32, k int, keep func(path string, mtime int64) bool) []scored {
	if len(q) != f.dims || k <= 0 {
		return nil
	}
	q8 := make([]int8, f.dims)
	qs := quantize(q, q8)
	h := make(minHeap, 0, k+1)
	for i := range f.ids {
		if !keep(f.paths[i], f.mtimes[i]) {
			continue
		}
		s := float32(dot8(q8, f.data[i*f.dims:(i+1)*f.dims])) * qs * f.scales[i]
		if len(h) < k {
			heap.Push(&h, scored{f.ids[i], s})
		} else if s > h[0].score {
			h[0] = scored{f.ids[i], s}
			heap.Fix(&h, 0)
		}
	}
	out := make([]scored, len(h))
	for i := len(h) - 1; i >= 0; i-- {
		out[i] = heap.Pop(&h).(scored)
	}
	return out
}
