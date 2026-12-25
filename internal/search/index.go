package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// Embed gives vectors for texts from a model named provider:model; query says
// they are what someone looks for.
type Embed func(ctx context.Context, model string, texts []string, query bool) ([][]float32, error)

// Tuning of search by meaning.
const (
	embedBatch = 32
	// rrfK is Reciprocal Rank Fusion's constant: rank 1 scores 1/61.
	rrfK = 60
	// rerankTop is how many vector candidates are scored again exactly.
	rerankTop = 30
	// recencyBoost is the most a recent file gains, halving each year.
	recencyBoost  = 0.1
	maxQueryCache = 256
	// firstTries is how many passages in a row must fail for a model to be
	// taken as down, and maxRefused how many it may refuse in one round.
	firstTries = 3
	maxRefused = 200
)

// taskText adds what a model expects before a query or a document. Getting
// it wrong costs these models several points of recall.
func taskText(model, text string, query bool) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "nomic-embed"):
		if query {
			return "search_query: " + text
		}
		return "search_document: " + text
	case strings.Contains(m, "embeddinggemma"):
		if query {
			return "task: search result | query: " + text
		}
		return "title: none | text: " + text
	}
	return text
}

// Index is an account's index: its store, its vectors in memory, and the
// model that turns text into vectors.
type Index struct {
	store   VectorStore
	embed   Embed
	vectors Vectors

	mu     sync.Mutex
	loaded bool
	// queries keeps the vectors of recent queries, by model and text.
	queries map[string][]float32
	// Now is the time; tests replace it.
	Now func() time.Time
}

// NewIndex returns an index over a store. Without embed, it searches by words.
func NewIndex(store VectorStore, embed Embed) *Index {
	return &Index{store: store, embed: embed, queries: map[string][]float32{}, Now: time.Now}
}

// Load fills memory with the kept vectors, once.
func (x *Index) Load(ctx context.Context) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.loaded {
		return nil
	}
	x.vectors.beginLoad()
	err := x.store.EachVector(ctx, func(model string, id int64, path string, mtime int64, vec []byte) error {
		x.vectors.Add(model, id, path, mtime, DecodeHalf(vec), checksum(vec))
		return nil
	})
	x.vectors.endLoad()
	x.loaded = err == nil
	return err
}

// KeepGraphsIn sets where big models' graphs are saved, so that a restart
// need not build them again, and how much memory vectors may take (0 for
// the default, 512 MB). Call it before use.
func (x *Index) KeepGraphsIn(dir string, maxBytes int) {
	x.vectors.Dir, x.vectors.MaxBytes = dir, maxBytes
}

// Save writes the graphs that changed.
func (x *Index) Save() error { return x.vectors.SaveAll() }

// Forget drops a file's vectors from memory; the store drops its own with
// its passages.
func (x *Index) Forget(path string) { x.vectors.RemoveFile(path) }

// ForgetUnder drops the vectors of a folder from memory, but for those of the
// folders inside it given as kept.
func (x *Index) ForgetUnder(folder string, kept ...string) { x.vectors.RemoveUnder(folder, kept...) }

// EmbedPending gives vectors to passages waiting for them, a batch at a
// time, until none wait: cached vectors first, then the model. It returns how
// many it gave. A batch is kept in one transaction, so a crash loses at most
// the work of that batch, which waits to be done again.
//
// A model that does not answer, or a passage that one cannot take, waits for
// the next time and holds up nothing else.
func (x *Index) EmbedPending(ctx context.Context) (int, error) {
	if x.embed == nil {
		return 0, nil
	}
	if err := x.Load(ctx); err != nil {
		return 0, err
	}
	done := 0
	var out LeaveOut
	var problems []error
	refused := map[string]int{} // passages a model could not take
	for ctx.Err() == nil {
		pending, err := x.store.PendingPassages(ctx, out, embedBatch*4)
		if err != nil {
			return done, errors.Join(append(problems, err)...)
		}
		if len(pending) == 0 {
			return done, errors.Join(problems...)
		}
		model := pending[0].Model
		var batch []Pending
		for _, p := range pending {
			if p.Model == model && len(batch) < embedBatch {
				batch = append(batch, p)
			}
		}
		n, err := x.embedBatch(ctx, model, batch)
		done += n
		if err == nil {
			continue
		}
		n, stuck, down := x.embedSingly(ctx, model, batch)
		done += n
		if refused[model] == 0 {
			problems = append(problems, fmt.Errorf("%s: %w", model, err))
		}
		refused[model] += len(stuck)
		if down || refused[model] > maxRefused {
			out.Models = append(out.Models, model)
		}
		out.IDs = append(out.IDs, stuck...)
	}
	return done, ctx.Err()
}

// embedSingly tries a batch that failed one passage at a time, and names those
// that fail alone. If the first few all do, the model is down.
func (x *Index) embedSingly(ctx context.Context, model string, ps []Pending) (done int, stuck []int64, down bool) {
	for _, p := range ps {
		n, err := x.embedBatch(ctx, model, []Pending{p})
		done += n
		if err != nil {
			stuck = append(stuck, p.ChunkID)
		}
		if ctx.Err() != nil || (done == 0 && len(stuck) == firstTries) {
			return done, stuck, true
		}
	}
	return done, stuck, false
}

func (x *Index) embedBatch(ctx context.Context, model string, ps []Pending) (int, error) {
	hashes := make([]string, len(ps))
	for i, p := range ps {
		hashes[i] = p.Hash
	}
	cached, err := x.store.CachedVectors(ctx, model, hashes)
	if err != nil {
		return 0, err
	}
	var ask []int
	var texts []string
	for i, p := range ps {
		if _, ok := cached[p.Hash]; !ok {
			ask = append(ask, i)
			// The path and heading say what the passage is about.
			head := p.Path
			if p.Heading != "" {
				head += " > " + p.Heading
			}
			texts = append(texts, taskText(model, head+"\n"+p.Text, false))
		}
	}
	vecs := make([][]float32, len(ps))
	if len(ask) > 0 {
		got, err := x.embed(ctx, model, texts, false)
		if err != nil {
			return 0, err
		}
		if len(got) != len(ask) {
			return 0, ErrBadVector
		}
		for j, i := range ask {
			if err := Normalize(got[j]); err != nil {
				return 0, err
			}
			vecs[i] = got[j]
		}
	}
	saved := make([]SavedVector, len(ps))
	for i, p := range ps {
		if vecs[i] == nil {
			vecs[i] = DecodeHalf(cached[p.Hash])
		}
		saved[i] = SavedVector{ChunkID: p.ChunkID, Hash: p.Hash, Vec: EncodeHalf(vecs[i])}
	}
	if err := x.store.SaveVectors(ctx, model, saved); err != nil {
		return 0, err
	}
	for i, p := range ps {
		x.vectors.Add(model, p.ChunkID, p.Path, p.MTime, vecs[i], checksum(saved[i].Vec))
	}
	return len(ps), nil
}

// queryVector embeds a query, or takes it from the recent ones.
func (x *Index) queryVector(ctx context.Context, model, text string) ([]float32, error) {
	key := model + "\x00" + strings.ToLower(strings.TrimSpace(text))
	x.mu.Lock()
	v, ok := x.queries[key]
	x.mu.Unlock()
	if ok {
		return v, nil
	}
	got, err := x.embed(ctx, model, []string{taskText(model, text, true)}, true)
	if err != nil {
		return nil, err
	}
	if len(got) != 1 {
		return nil, ErrBadVector
	}
	if err := Normalize(got[0]); err != nil {
		return nil, err
	}
	x.mu.Lock()
	if len(x.queries) >= maxQueryCache {
		x.queries = map[string][]float32{}
	}
	x.queries[key] = got[0]
	x.mu.Unlock()
	return got[0], nil
}

// Result is what a search found, and anything the searcher should know.
type Result struct {
	Hits []Hit  `json:"hits"`
	Note string `json:"note,omitempty"`
}

// under says whether path is in folder and in none of the folders kept that
// lie inside it.
func under(path, folder string, kept []string) bool {
	if !within(path, []string{folder}) {
		return false
	}
	for _, k := range kept {
		if within(k, []string{folder}) && within(path, []string{k}) {
			return false
		}
	}
	return true
}

// within says whether path is under one of the folders.
func within(path string, folders []string) bool {
	for _, f := range folders {
		if strings.HasPrefix(path, f+"/") {
			return true
		}
	}
	return false
}

// identifierLike says a query is exact terms rather than a description: a
// phrase in quotes, or a term with digits or joined by punctuation.
func identifierLike(text string) bool {
	if strings.Contains(text, `"`) {
		return true
	}
	for _, t := range terms(text) {
		if len(t) > 1 {
			return true
		}
		if strings.ContainsFunc(t[0], func(r rune) bool { return r >= '0' && r <= '9' }) {
			return true
		}
	}
	return false
}

// Find searches by words, and by meaning where folders have a model: each
// way ranks passages, Reciprocal Rank Fusion joins the rankings, and recent
// files gain a little. If a model cannot be reached, it searches by words and
// says so.
func (x *Index) Find(ctx context.Context, q Query) (Result, error) {
	if len(q.Within) == 0 {
		return Result{Hits: []Hit{}}, nil
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	q.Limit = min(q.Limit, MaxLimit)
	if len(phrases(q.Text)) == 0 {
		return Result{}, ErrNoQuery
	}
	var words []Hit
	if q.Mode != "meaning" {
		var err error
		if words, err = keywordList(ctx, x.store, q); err != nil {
			return Result{}, err
		}
	}
	// The models of the indexed folders that overlap what may be searched:
	// inside one of them, or holding one.
	models, err := x.store.SourceEmbedders(ctx)
	if err != nil {
		return Result{}, err
	}
	var use []string
	for folder, model := range models {
		if model == "" || slices.Contains(use, model) {
			continue
		}
		for _, w := range q.Within {
			if folder == w || within(folder, []string{w}) || within(w, []string{folder}) {
				use = append(use, model)
				break
			}
		}
	}
	slices.Sort(use)
	keep := func(path string, mtime int64) bool {
		return within(path, q.Within) && (q.Under == "" || strings.HasPrefix(path, q.Under+"/")) &&
			(q.Since.IsZero() || mtime >= q.Since.UnixNano())
	}
	var note string
	var meaning [][]int64
	if x.embed != nil && len(use) > 0 && q.Mode != "words" {
		if err := x.Load(ctx); err != nil {
			return Result{}, err
		}
		for _, model := range use {
			if x.vectors.Len(model) == 0 {
				continue
			}
			qv, err := x.queryVector(ctx, model, q.Text)
			if err != nil {
				note = "Searched by words only: the embedding model " + model + " did not answer."
				continue
			}
			list, err := x.rerank(ctx, qv, x.vectors.search(model, qv, candidates, keep))
			if err != nil {
				return Result{}, err
			}
			meaning = append(meaning, list)
		}
	}
	if n := x.vectors.OverCap(); n > 0 && len(use) > 0 {
		note = strings.TrimSpace(note + fmt.Sprintf(" %d passages are over the memory set aside for search, and are found by words only.", n))
	}
	if len(meaning) == 0 {
		return Result{Hits: shape(words, q.Limit), Note: note}, nil
	}
	hits, err := x.fuse(ctx, words, meaning, identifierLike(q.Text))
	if err != nil {
		return Result{}, err
	}
	// What a passage's number stands for may have changed since memory was
	// filled, so what was read is checked again.
	hits = slices.DeleteFunc(hits, func(h Hit) bool { return !keep(h.Path, h.Modified.UnixNano()) })
	return Result{Hits: shape(hits, q.Limit), Note: note}, nil
}

// rerank scores the best candidates again with their kept vectors, exactly.
func (x *Index) rerank(ctx context.Context, qv []float32, cands []scored) ([]int64, error) {
	top := cands[:min(len(cands), rerankTop)]
	ids := make([]int64, len(top))
	for i, c := range top {
		ids[i] = c.id
	}
	kept, err := x.store.HalfVectors(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range top {
		if v, ok := kept[top[i].id]; ok {
			var s float32
			for j, f := range DecodeHalf(v) {
				if j < len(qv) {
					s += f * qv[j]
				}
			}
			top[i].score = s
		}
	}
	slices.SortStableFunc(top, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return 0
	})
	out := make([]int64, 0, len(cands))
	for _, c := range top {
		out = append(out, c.id)
	}
	for _, c := range cands[len(top):] {
		out = append(out, c.id)
	}
	return out, nil
}

// fuse joins rankings by Reciprocal Rank Fusion: each list gives a passage
// weight/(60+rank). Exact terms trust words twice as much.
func (x *Index) fuse(ctx context.Context, words []Hit, meaning [][]int64, exact bool) ([]Hit, error) {
	score := map[int64]float64{}
	how := map[int64]string{}
	byID := map[int64]Hit{}
	wordWeight := 1.0
	if exact {
		wordWeight = 2
	}
	for r, h := range words {
		score[h.ID] += wordWeight / float64(rrfK+r+1)
		how[h.ID] = "words"
		byID[h.ID] = h
	}
	var missing []int64
	for _, list := range meaning {
		for r, id := range list {
			score[id] += 1 / float64(rrfK+r+1)
			switch how[id] {
			case "":
				how[id] = "meaning"
				missing = append(missing, id)
			case "words":
				how[id] = "both"
			}
		}
	}
	read, err := x.store.HitsByID(ctx, missing)
	if err != nil {
		return nil, err
	}
	for id, h := range read {
		byID[id] = h
	}
	now := x.Now()
	var out []Hit
	for id, s := range score {
		h, ok := byID[id]
		if !ok {
			continue // gone since it was found
		}
		age := now.Sub(h.Modified).Hours() / (24 * 365)
		h.Score = s * (1 + recencyBoost*math.Pow(0.5, max(age, 0)))
		h.Found = how[id]
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b Hit) int {
		switch {
		case a.Score > b.Score:
			return -1
		case a.Score < b.Score:
			return 1
		}
		return int(a.ID - b.ID)
	})
	return out, nil
}
