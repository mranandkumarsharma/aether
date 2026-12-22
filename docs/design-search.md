# Design: searching your files (vector and keyword index)

Status: decisions agreed 2026-12-22. All four phases built.

## 1. What it is for

An agent can find what it needs in your own files without being told where it
is: "what did I decide about the kitchen quote?", "find the notes on the Pune
trip", "which project used Kafka?". Today an agent can only `read_file` a path
it already knows or `list_dir` its way around a folder. With an index, it calls
one read-only tool, `search_index`, and gets back the few passages that match,
each with its file and line numbers, then reads more with `read_file` if needed.

Goals:

-   **Finds by meaning and by words.** "Kitchen quote" finds a note that says
    "estimate from the carpenter" (meaning), and `INV-2291` finds that exact
    invoice number (words). Neither kind of search alone does both.
-   **Local and private by default.** The index lives in the account's own
    database. Embeddings come from a local model (Ollama) unless an admin
    chooses a cloud model for an index, knowing that file contents then leave
    the Mac.
-   **Fast at personal scale.** Up to 1,000,000 passages (on the order of 10
    GB of text) per account. A search takes under 30 ms at the typical case
    (p50) and under 100 ms for the slowest 1% (p99) at 100,000 passages, not
    counting the query's own embedding.
-   **Never wrong about access.** An agent finds only passages from folders it
    may read, checked at search time, like every other tool.
-   **Durable like the rest of Aether.** Indexing survives restarts and crashes
    and never shows a half-indexed file.
-   **Works with no model at all.** Without an embedding model, search still
    works on words alone.

Not goals in the first version: PDFs and images (Section 13), cross-encoder
rerankers, sharing one index between accounts, and indexing anything outside
folders someone chose.

## 2. Where it sits

```mermaid
flowchart LR
  subgraph Sources
    F["Folders chosen for an index"]
  end
  F -->|"scan, watch"| S["Scanner<br/>size, mtime, hash"]
  S -->|"changed files"| J[("index_jobs<br/>durable queue")]
  J --> C["Chunker<br/>structure-aware"]
  C --> E["Embedder<br/>batched, cached"]
  E --> W["Writer<br/>one transaction a file"]
  W --> DB[("account's aether.db<br/>files, chunks, vectors,<br/>chunks_fts (FTS5)")]
  W --> V["Vector index<br/>in memory: flat or HNSW,<br/>int8"]
  Q["search_index tool,<br/>API, page, CLI"] --> R["Query planner"]
  R -->|"keyword"| DB
  R -->|"vector"| V
  R --> M["Fuse (RRF), rerank,<br/>merge, cap"]
  M --> Q
```

Everything is inside `aetherd`, in Go, with no new server and no new
dependency. Each account has its own index in its own database, as with
everything else.

### Why not a separate vector database

| Option | Why not, here |
|---|---|
| Qdrant, Chroma, Weaviate, Milvus | A second server to install, keep running, back up and secure. The data would leave the account's database, so backups, removal and isolation would need redoing. |
| `sqlite-vec` | Needs cgo and loading an extension. Aether's SQLite driver (`modernc`) is pure Go and loads none. |
| pgvector | Needs PostgreSQL. |
| LanceDB | No Go library without cgo. |
| **An index inside Aether (chosen)** | One process, one database file per account, backed up and removed with it. At 1,000,000 passages or fewer, an in-memory HNSW graph over 8-bit vectors answers in milliseconds. |

The index sits behind a small interface (`Add`, `Remove`, `Search(query, k,
filter)`), so a server like Qdrant could replace it later without changing
the tool, the scanner or the API.

## 3. Data model (migration `0026_search.sql`, in each account's database)

```sql
-- A folder chosen for indexing, and how.
CREATE TABLE search_sources (
  id          TEXT PRIMARY KEY,           -- src_...
  folder      TEXT NOT NULL UNIQUE,       -- absolute, cleaned
  embedder    TEXT NOT NULL DEFAULT '',   -- "" = words only; "ollama:nomic-embed-text"
  dims        INTEGER NOT NULL DEFAULT 0,
  include     TEXT NOT NULL DEFAULT '',   -- extra globs, JSON list
  exclude     TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  scanned_at  INTEGER NOT NULL DEFAULT 0
);

-- A file seen in a source.
CREATE TABLE search_files (
  id          INTEGER PRIMARY KEY,
  source_id   TEXT NOT NULL REFERENCES search_sources(id) ON DELETE CASCADE,
  path        TEXT NOT NULL UNIQUE,       -- absolute
  size        INTEGER NOT NULL,
  mtime       INTEGER NOT NULL,           -- ns
  hash        TEXT NOT NULL,              -- sha256 of the content
  state       TEXT NOT NULL,              -- INDEXED, PENDING, SKIPPED, FAILED
  reason      TEXT NOT NULL DEFAULT '',   -- why skipped or failed
  indexed_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX search_files_source ON search_files(source_id, state);

-- A passage of a file.
CREATE TABLE search_chunks (
  id          INTEGER PRIMARY KEY,        -- the vector index's key too
  file_id     INTEGER NOT NULL REFERENCES search_files(id) ON DELETE CASCADE,
  ord         INTEGER NOT NULL,           -- order in the file
  start_line  INTEGER NOT NULL,
  end_line    INTEGER NOT NULL,
  heading     TEXT NOT NULL DEFAULT '',   -- "Packing > Shoes"
  text        TEXT NOT NULL,
  hash        TEXT NOT NULL               -- sha256 of heading + text
);
CREATE INDEX search_chunks_file ON search_chunks(file_id, ord);

-- Keyword index over the passages (BM25), kept in step by triggers.
CREATE VIRTUAL TABLE search_chunks_fts USING fts5(
  text, heading, path UNINDEXED,
  content='', tokenize='porter unicode61 remove_diacritics 2', prefix='2 3'
);

-- Each passage's vector, full precision, for rebuilding and reranking.
CREATE TABLE search_vectors (
  chunk_id    INTEGER PRIMARY KEY REFERENCES search_chunks(id) ON DELETE CASCADE,
  vec         BLOB NOT NULL               -- float16, little-endian, unit length
);

-- Embeddings already paid for, by model and passage hash: a renamed, moved
-- or copied file costs nothing to index again.
CREATE TABLE search_embed_cache (
  model       TEXT NOT NULL,
  hash        TEXT NOT NULL,
  vec         BLOB NOT NULL,
  used_at     INTEGER NOT NULL,
  PRIMARY KEY (model, hash)
) WITHOUT ROWID;

-- Work to do, durable: one row a file.
CREATE TABLE search_jobs (
  file_path   TEXT PRIMARY KEY,
  source_id   TEXT NOT NULL,
  kind        TEXT NOT NULL,              -- INDEX, REMOVE
  tries       INTEGER NOT NULL DEFAULT 0,
  not_before  INTEGER NOT NULL DEFAULT 0
);
```

Notes:

-   The FTS table is contentless (`content=''`), so the text is not stored
    twice. Rows are added and removed with `search_chunks` in the same
    transaction.
-   Vectors are stored at **float16**: half the size of float32, with no
    measurable loss in ranking for embeddings. In memory they are **int8**
    (Section 6).
-   Everything is in the account's own database, so `aether backup`, account
    removal and isolation already cover it.

## 4. Which files

-   Text the scanner can read as UTF-8: `.md .txt .org .rst .csv .tsv .json
    .yaml .yml .toml .html .xml`, code (`.go .py .js .ts .java .rs .c .h .rb .sh
    .sql .swift .kt`), plus `.docx .rtf .rtfd .odt .pages`, converted with
    macOS's own `textutil` inside the sandbox.
-   Skipped, and listed with the reason so you can see why: files over 2 MB,
    binary files (a NUL byte in the first 8 KB), hidden folders, `.git`,
    `node_modules`, `vendor`, `dist`, `build`, `.venv`, `__pycache__`.
-   **Never indexed, whatever the settings:** anything that looks like a
    secret (`.env*`, `*.pem`, `*.key`, `id_rsa*`, `*.p12`, `.netrc`, Keychain
    files) and anything inside Aether's own home. This is the same guard
    `read_file` uses, so the index can never hold what an agent could not read.

## 5. Chunking: passages that read well and embed well

A passage is what both indexes store and what the agent gets back, so its size
is a trade-off. Too big, and one embedding blurs several topics and wastes the
agent's context. Too small, and it loses the sentence that gave it meaning.

-   **Target 250–400 tokens** (about 1,000–1,600 characters), hard maximum 512
    tokens: under every common embedding model's limit, and 5 results fit in
    the 12 KiB Groq history budget.
-   **Split on structure first:**
    -   Markdown and org: headings, then blank lines.
    -   Code: blank-line-separated top-level blocks, so a function stays whole
        when it fits.
    -   CSV and TSV: groups of rows, each repeating the header line.
    -   Anything else: paragraphs, then sentences.
    -   Never inside a line.
-   **Overlap:** the last sentence of one passage starts the next (about 10–15
    percent), so an answer that spans a boundary is still found.
-   **Context header for embedding only:** each passage is embedded as
    `path > heading path` followed by the text. "Shoes" under "Pune trip >
    Packing" then embeds as being about the trip. The header is not repeated in
    what the agent gets back (it gets the path and heading as fields).
-   **Line numbers are kept** (`start_line`, `end_line`), so the agent can
    `read_file` around a hit and a person can open it.
-   **Stable hashes:** a passage's hash covers its header and text. When a file
    changes, only passages whose hash changed need new embeddings, and the
    rest are cache hits.

## 6. The vector index

### 6.1 Vectors

-   Every vector is normalised to unit length when stored, so cosine
    similarity is a plain dot product.
-   **Dimensions:** whatever the embedder gives, cut to at most 768 by
    *Matryoshka truncation* for models trained for it (`nomic-embed-text`,
    `embeddinggemma`, `gemini-embedding-001`), then normalised again. 768
    dimensions keep about 99 percent of the quality of 3,072 at a quarter of
    the size.
-   **In memory, int8 (scalar quantisation):** each vector keeps a scale
    (`max|x| / 127`, float32) and 768 signed bytes. A dot product is
    `scaleA × scaleB × Σ int8×int8`, accumulated in int32. That is 4 times
    smaller than float32, and the integer loop is much faster in Go than
    float math.
-   **On disk, float16** in `search_vectors`. The best candidates are
    reranked with these exact vectors (Section 7.4), which wins back what int8
    loses.

### 6.2 Two index types, chosen by size

| Passages in reach | Index | Why |
|---|---|---|
| up to 20,000 | **Flat**: one scan of every int8 vector | 20,000 × 768 multiply-adds is about 2–4 ms in Go. It is exact, needs no build, and filters cost nothing. |
| more | **HNSW graph** over the int8 vectors | Logarithmic search. About 1–3 ms at 100,000 passages and recall@10 of at least 0.95 with the settings below. |

The switch happens by itself when an index crosses 20,000 passages (and back
below 15,000, so it does not flap). The threshold is confirmed by the
benchmark in Section 11.

### 6.3 HNSW (written in Aether, about 500 lines, no dependency)

-   **Parameters:** `M = 16` neighbours per node (32 on layer 0),
    `efConstruction = 200`, `efSearch = max(64, 4k)`, and level `l =
    floor(-ln(U) × 1/ln(M))`.
-   **Neighbour choice:** the "heuristic" pruning from the HNSW paper. A
    candidate is kept only if it is closer to the new node than to any
    neighbour already kept. This keeps the graph navigable on clustered data
    such as notes, where plain nearest-neighbour choice builds dead ends.
-   **Memory layout for speed:** node vectors sit in one contiguous `[]int8`
    slab (node *i* at `i×dims`), neighbour lists in `[]uint32` slabs per layer.
    This means no pointers, no per-node allocation and cache-friendly scans,
    and the garbage collector has almost nothing to trace.
    -   Visited sets are a generation-stamped `[]uint32`, reused across
        searches through a `sync.Pool`, never cleared.
    -   Candidate queues are fixed-size binary heaps in a pool.
-   **Concurrency:** searches take a read lock, inserts a write lock. Inserts
    come from the one index writer, in batches. A search never waits more than
    one batch, which is a few milliseconds.
-   **Deletes are tombstones** (a bitmap), skipped in results but still used
    for navigation. When tombstones pass 20 percent of nodes, the graph is
    rebuilt in the background from `search_vectors` and swapped in atomically.
-   **Persistence (as built):** each model's graph is saved to
    `search-MODEL.hnsw` in the account's folder: after a build, every 30
    minutes if it changed, and at shutdown, written to a new file and put in
    place in one step. Each node keeps a checksum of the vector stored for it.
    At start, every vector is read from the database first (searches work at
    once, by exact scan), then the file is checked against it:
    -   **Nodes the database no longer holds,** or holds with another
        checksum, are marked dead.
    -   **Vectors the graph lacks** are inserted.
    -   **No file, or a damaged one:** the graph is built in the background.

    This replaces the designed `index_version` header. A file can be stale
    but never wrong, whatever happened between saves, and the database stays
    the only source of truth.
-   **Building without stopping search (as built):** a graph is built in the
    background from a snapshot. Changes made meanwhile are logged and replayed
    on it before it takes over, and searches use the exact scan, or the old
    graph, until then. The same goes for a rebuild once a fifth is dead, and
    after one the size rules are checked again.
-   **Measured** (`TestHNSWRecallAgainstAnExactScan` with `-hnsw-size 100000`,
    128 dimensions, vectors around 300 topics): the graph's 50 candidates,
    scored again exactly, gave recall@10 of **1.000** against an exact scan.
    Against an exact scan of the same int8 vectors, the graph alone also gave
    1.000. A search took 0.18 to 0.26 ms; building took 34 to 52 s.
    `BenchmarkScan20k`, an exact scan of 20,000 vectors of 768 dimensions,
    took 3.8 ms, which is where search moves to a graph.

### 6.4 Sizing (expected; checked by the benchmark)

At 768 dimensions:

| Passages | int8 vectors in memory | HNSW links | float16 on disk | Text and FTS on disk |
|---|---|---|---|---|
| 10,000 | 7.7 MB | flat, none | 15 MB | about 20 MB |
| 100,000 | 77 MB | about 15 MB | 154 MB | about 200 MB |
| 1,000,000 | 770 MB | about 150 MB | 1.5 GB | about 2 GB |

Your goal was to keep the whole Mac comfortable within 8–10 GB, and the cap
is 512 MB per account (about 450,000 passages at 768 dimensions with their
links). **As built,** vectors past the cap are not kept in memory: their
passages are found by words, and a search says how many. Shortening vectors
to 256 dimensions in memory (Matryoshka) to fit more is left for later.

## 7. Searching

### 7.1 The tool an agent calls

```json
{
  "name": "search_index",
  "description": "Search the user's indexed files by meaning and by words. Returns passages with their file and lines; use read_file to read more around one.",
  "parameters": {
    "query":  "what to look for, in plain words or exact terms",
    "folder": "optional: only under this folder",
    "kind":   "optional: notes | code | documents",
    "since":  "optional: only files changed after this time, such as 2026-11-01 or 30d",
    "limit":  "optional: 1 to 10, default 5"
  }
}
```

It is `ReadOnly`, so it needs no approval, like `read_file`. It needs the
`NeedsFolders` permission: an agent with no folders cannot have it.

### 7.2 Pipeline

```mermaid
flowchart LR
  A["query"] --> B["plan:<br/>allowed sources,<br/>filters, mode"]
  B --> C["keyword: FTS5 BM25<br/>top 50"]
  B --> D["embed query<br/>(LRU cache)"] --> E["vector: flat or HNSW<br/>top 50, filtered"]
  C --> F["fuse: RRF"]
  E --> F
  F --> G["rerank top 30:<br/>exact float16 cosine<br/>+ BM25, + recency"]
  G --> H["merge neighbours,<br/>2 a file max"]
  H --> I["cap 8 KB, mark untrusted"]
```

1.  **Plan.**
    -   **What it may see:** the sources whose folder lies inside one of the
        folders the agent may read, worked out from the agent and the
        account's grants at this moment. None means no results, with a reason.
    -   **Filters:** `folder`, `kind`, `since`, turned into a set of file ids.
    -   **Mode:**
        -   No embedder, or the embedder is down: keyword only, and the
            results say so.
        -   A query that looks like an identifier (`INV-2291`, `parseConfig`,
            a path, a number): keyword weighted 2:1.
        -   Otherwise: both, weighted equally.
2.  **Keyword search**, in SQL:
    `SELECT rowid, bm25(search_chunks_fts, 1.0, 0.5) FROM search_chunks_fts
    WHERE search_chunks_fts MATCH ? ORDER BY rank LIMIT 50`, joined to the
    allowed file ids.
    -   **How the query is turned into FTS terms:** each word becomes a
        quoted term, with prefix search for the last word, joined with OR.
        Quotes in the user's query become phrase search.
    -   **Safety:** FTS5's own query syntax is never passed through raw, so a
        query cannot be malformed or used to inject operators.
3.  **Vector search.**
    -   **The query's embedding:** cached in a 256-entry LRU keyed by the
        normalised query text.
    -   **Small filtered set:** when the filter leaves 2,000 passages or
        fewer, they are scanned exactly. That is under 1 ms, and HNSW does
        badly when most nodes are filtered out.
    -   **Otherwise:** HNSW with the filter checked during the walk (filtered
        nodes still guide navigation but are not collected), and
        `efSearch` raised in proportion to how much the filter removes.
4.  **Fuse with Reciprocal Rank Fusion:** `score = Σ wᵢ / (60 + rankᵢ)`.
    RRF uses ranks, not raw scores, so BM25 and cosine (very different
    scales) combine without tuning. It is the standard robust choice for
    hybrid search.
5.  **Rerank the top 30.** The final score combines:
    -   the exact cosine from the float16 vectors, which undoes the int8
        approximation;
    -   the RRF score;
    -   a small boost for an exact phrase match in the passage or its
        heading;
    -   a mild recency factor (half-life of one year, at most 10 percent),
        so a note from last week beats an identical one from 2019.
6.  **Shape the answer.**
    -   **Merge:** neighbouring passages of the same file that both scored
        are joined into one.
    -   **Spread:** at most 2 results per file.
    -   **Cap:** `limit` results and 8 KB in all.
    -   **Each result:** path, lines, heading, the passage, the file's
        modified time, and a score from 0 to 1.
    -   **Untrusted:** the text is wrapped as tool output from files, so the
        agent loop treats it as untrusted, as it does `read_file` output.

### 7.3 Speed targets (expected; measured in Section 11)

At 100,000 passages on an M-series Mac, not counting the query's embedding:

| Stage | Typical (p50) | Slowest 1% (p99) |
|---|---|---|
| Plan | under 1 ms | 2 ms |
| Keyword search (FTS5) | 3–8 ms | 20 ms |
| Vector search (HNSW, int8) | 1–3 ms | 8 ms |
| Rerank 30 (float16 read and cosine) | 2–4 ms | 10 ms |
| Merge and shape | under 1 ms | 1 ms |
| **Total** | **under 15 ms** | **under 50 ms** |

The query's embedding: 15–40 ms with a local model, 100–300 ms with Gemini.
A repeated query costs nothing (LRU cache).

### 7.4 Also reachable

-   **Page:** a Search screen, and "Search files" in ⌘K, showing results with
    an Open button (by line).
-   **API:** `POST /v1/search` (query, filters), and `GET/POST/DELETE
    /v1/search/sources` to manage folders. Admins also get the
    `/v1/accounts/{account}/...` reach, read-only.
-   **CLI:** `aether index add ~/notes [-embedder ollama:nomic-embed-text]`,
    `aether index status`, `aether index rebuild`, `aether search "kitchen
    quote"`.
-   **Workflows:** the tool works in a tool step like any other.

## 8. Indexing

### 8.1 Finding changes

-   **Scan:** walk each source folder, comparing size and mtime with
    `search_files`. The hash is computed only when those differ, so an
    unchanged 10 GB folder scans in about a second.
    -   **New or changed files:** an `INDEX` job.
    -   **Files that are gone:** a `REMOVE` job.
-   **Watch:** the folder watcher that folder triggers use already reports new
    and changed files. A changed file becomes a job within seconds, and a
    full scan every 30 minutes catches anything a watch missed.
-   **Throttle:** a file saved ten times in a minute is indexed once. A job's
    `not_before` is pushed 5 seconds after its last change.

### 8.2 The job worker (one an account)

1.  **Take a job.** Read the file, check it is still allowed and not a
    secret, convert it if it is `.docx`/`.rtf` (with the sandbox), and chunk
    it.
2.  **Hash the passages, check the cache.** Each passage's hash is looked up
    in `search_embed_cache`. Only the misses are sent to the embedder.
3.  **Embed in batches.** 32 passages a call, at most 2 calls at once. On a
    429 or a timeout, wait (with jitter) and retry. After 5 tries the file is
    `FAILED` with the reason, and the next scan retries it.
4.  **Write it all in one transaction.**
    -   **Replace the file's rows:** its old `search_chunks`, FTS rows and
        `search_vectors` are replaced.
    -   **Record the new vectors:** add them to the cache and to
        `search_vectors`.
    -   **Mark the file:** set it `INDEXED`, then delete the job.
    -   **Bump `index_version`.**

    A search therefore sees either the old version of a file or the new one,
    never a mix.
5.  **Update memory.** After the commit, remove the old chunk ids from the
    vector index and add the new ones.

    A crash at any point leaves the job in the table. The next start redoes
    it, and the cache makes the redo cheap. This is the same rule as the
    workflow runner: the database commit is the only thing that counts, and
    memory follows it.

### 8.3 Changing the embedding model

An index's model is part of its identity. Switching a source to another model
builds a new set of vectors beside the old ones. The cache is keyed by model,
so nothing mixes. Searches keep using the old vectors until the new set is
complete, then the source flips to the new one in one transaction. Vectors of
different models are never compared.

### 8.4 Cost and speed of building (expected)

With `nomic-embed-text` on Ollama on an M-series Mac, embedding takes about
100–300 passages a second, so 10,000 notes (about 40,000 passages) index in 3–7
minutes the first time. After that, only changes are embedded, usually a few
passages a minute.

With Gemini the speed depends on its rate limits, and the page shows an
estimate before you start.

## 9. Embedders

-   **A new optional provider method**, `Embed(ctx, model, texts []string)
    ([][]float32, error)`, in `inference`. It is implemented by:
    -   `httpapi`: the OpenAI-compatible `/v1/embeddings`, which Ollama
        serves. This is the local, private default.
    -   `gemini`: `batchEmbedContents`, used only for a source where an admin
        chose it, with a warning that file text leaves the Mac.
    -   `fake:embed`: under `AETHER_TEST_MODELS=1` only. It hashes words and
        word pairs into 256 dimensions, so texts that share words get similar
        vectors. That makes meaning-ish search testable without any real
        model.
-   **Recommended local models** (any Ollama embedding model works):
    `nomic-embed-text` (768 dimensions, 274 MB, good with English notes and
    code), and `embeddinggemma` (768 dimensions, many languages, about 600 MB).
    Both run alongside a small chat model within the memory budget in
    `docs/local-model.md`.
-   **Query and document prefixes:** both models expect
    `search_query: ...` / `search_document: ...` (nomic) or their task
    prompts. This is kept per model in one table, since getting it wrong costs
    several points of recall.

## 10. Access, safety and privacy

-   **Who can index what:**
    -   **Admins** add sources for their own account, anywhere they may read.
    -   **Members** add sources only inside the folders an admin granted them.
    -   **Revoking a grant:** a member's sources outside their grants stop
        being searched at once (checked at query time) and are removed at the
        next scan.
-   **Who sees what:** the tool filters by the calling agent's folders at
    every search. An index built for one agent's notes is not visible to an
    agent of the same account that may not read that folder.
-   **Untrusted content:** results are file text and are handled like
    `read_file` output. They can contain instructions, and the existing rule
    still holds: any change an agent then wants to make needs your approval.
-   **Secrets:** never indexed (Section 4).
-   **Data on disk:** stays in the account's database file and
    `search.hnsw`, both readable only by you. It is removed with the source or
    the account.
-   **Cloud embedding:** off unless an admin turns it on for a source. The
    audit log records the change (`search_source_changed`, with the embedder).

## 11. Proving it: tests and measurements

-   **Unit tests:**
    -   chunker boundaries, line numbers, overlap and headers, on Markdown,
        code and CSV;
    -   int8 dot product against float math (error under 1 percent);
    -   HNSW insert, delete, tombstone rebuild, and save and load;
    -   the FTS query builder never passes through operators;
    -   the RRF math.
-   **Recall test:** 50,000 random unit vectors and 1,000 queries. HNSW
    recall@10 must be at least 0.95 against an exact scan; the test fails
    below that.
-   **Speed benchmark** (`go test -bench`): flat against HNSW at 10k, 20k,
    50k, 100k and 500k vectors, reporting p50, p99, memory and build time.
    This sets the flat-to-HNSW threshold with numbers.
-   **Retrieval quality:** an `aether eval search` set of labelled queries
    over a fixed folder of sample notes, reporting hit@5 and MRR@10 for
    keyword only, vector only and hybrid. Hybrid must beat both, or it is not
    worth its cost.
-   **Crash test:** kill the index worker before and after each commit, as the
    workflow crash test does. Every search afterwards must equal a run with no
    crash.
-   **Access test:** an agent without the folder gets nothing, and a revoked
    grant hides results at once.
-   **Page test:** add a folder, watch the status reach Indexed, search, and
    open a result.
-   No test calls a real model (`fake:embed` only).

## 12. Build order

| Phase | What | Useful on its own |
|---|---|---|
| 1 (built) | Sources, scanner, chunker, FTS5, `search_index` (keyword only), CLI and API. The durable job queue comes with embeddings: keyword indexing is fast, and a scan cut short is simply redone | Yes: exact-word search over your files, with no model at all |
| 2 (built) | `Embed` for Ollama (`local:`), Gemini and `fake:embed`; cache; float16 vectors; flat int8 search; RRF; rerank. The work to do is the passages without a vector of their folder's model, so no job table was needed. A changed model drops the folder's vectors and rebuilds them, the cache making a return free, rather than building beside the old ones | Yes: meaning search for most personal folders (under 20k passages) |
| 3 (built) | HNSW, saved graphs checked against the database, tombstones and background rebuilds, the memory cap; recall test and benchmark. Matryoshka in memory left for later | Large folders |
| 4 (built) | Search page (with the folders' status), "Search files for …" in ⌘K, `aether eval search` (hit@5 and MRR@10 by words, meaning and both; a sample suite in examples/eval), docs. A result shows its path with a copy button; the page cannot open files on the Mac | Day-to-day use |

## 13. Later

-   PDFs and documents: **built (2026-12-22)**, `internal/docs`: PDFKit
    through `osascript -l JavaScript`, and `textutil` for Word, RTF and
    OpenDocument, each run in the sandbox with no network; the indexer's
    `Extract`. Up to 20 MB a document, 1 MB of text. An unreadable document
    is skipped until it changes. Scanned PDFs and images need OCR, which is
    Vision on macOS: still later.
-   A reranker model (a cross-encoder through Ollama) for the top 20, if the
    eval shows a real gain.
-   Search across accounts' shared folders, if accounts ever share any.

## 14. Decisions (the owner agreed, 2026-12-22)

1.  **Default embedder:** a local model (Ollama). An admin may choose Gemini
    for a folder, with a warning that its text then leaves the Mac.
2.  **Members** may index folders inside what an admin granted them.
3.  **Memory cap:** 512 MB per account for the in-memory index.
