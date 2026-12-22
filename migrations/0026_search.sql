-- Folders chosen for search, the files seen in them, and their passages,
-- with a keyword index (FTS5, BM25) over the passages. See
-- docs/design-search.md. Vectors come in a later migration.
CREATE TABLE search_sources (
    id         TEXT PRIMARY KEY,
    folder     TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    scanned_at INTEGER NOT NULL DEFAULT 0,
    problem    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE search_files (
    id         INTEGER PRIMARY KEY,
    source_id  TEXT NOT NULL REFERENCES search_sources(id) ON DELETE CASCADE,
    path       TEXT NOT NULL UNIQUE,
    size       INTEGER NOT NULL,
    mtime      INTEGER NOT NULL,
    hash       TEXT NOT NULL DEFAULT '',
    -- INDEXED, SKIPPED (not a file that is indexed) or FAILED (could not be read)
    state      TEXT NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    indexed_at INTEGER NOT NULL
);
CREATE INDEX search_files_source ON search_files(source_id, state);

CREATE TABLE search_chunks (
    id         INTEGER PRIMARY KEY,
    file_id    INTEGER NOT NULL REFERENCES search_files(id) ON DELETE CASCADE,
    ord        INTEGER NOT NULL,
    start_line INTEGER NOT NULL,
    end_line   INTEGER NOT NULL,
    start_byte INTEGER NOT NULL,
    heading    TEXT NOT NULL DEFAULT '',
    text       TEXT NOT NULL,
    hash       TEXT NOT NULL
);
CREATE INDEX search_chunks_file ON search_chunks(file_id, ord);

-- The keyword index reads its text from search_chunks, so it is stored once.
CREATE VIRTUAL TABLE search_chunks_fts USING fts5(
    text, heading,
    content = 'search_chunks', content_rowid = 'id',
    tokenize = 'porter unicode61 remove_diacritics 2', prefix = '2 3'
);
CREATE TRIGGER search_chunks_ai AFTER INSERT ON search_chunks BEGIN
    INSERT INTO search_chunks_fts (rowid, text, heading) VALUES (new.id, new.text, new.heading);
END;
CREATE TRIGGER search_chunks_ad AFTER DELETE ON search_chunks BEGIN
    INSERT INTO search_chunks_fts (search_chunks_fts, rowid, text, heading) VALUES ('delete', old.id, old.text, old.heading);
END;
