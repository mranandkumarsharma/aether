-- Searching by meaning: a folder's embedding model, each passage's vector
-- (float16, unit length), and vectors already paid for, by model and passage
-- hash, so that a moved, renamed or copied file costs nothing to embed again.
-- A passage of a folder with a model and no vector of that model is waiting to
-- be embedded: the work to do is in the data, so a crash loses none of it.
ALTER TABLE search_sources ADD COLUMN embedder TEXT NOT NULL DEFAULT '';

CREATE TABLE search_vectors (
    chunk_id INTEGER PRIMARY KEY REFERENCES search_chunks(id) ON DELETE CASCADE,
    model    TEXT NOT NULL,
    vec      BLOB NOT NULL
);

CREATE TABLE search_embed_cache (
    model   TEXT NOT NULL,
    hash    TEXT NOT NULL,
    vec     BLOB NOT NULL,
    used_at INTEGER NOT NULL,
    PRIMARY KEY (model, hash)
) WITHOUT ROWID;
