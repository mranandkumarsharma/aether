ALTER TABLE agents ADD COLUMN tools TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agents ADD COLUMN allowed_paths TEXT NOT NULL DEFAULT '[]';

CREATE TABLE tool_invocations (
    id           TEXT PRIMARY KEY,
    execution_id TEXT NOT NULL REFERENCES executions(id),
    call_id      TEXT NOT NULL,
    iteration    INTEGER NOT NULL,
    ordinal      INTEGER NOT NULL,
    name         TEXT NOT NULL,
    version      TEXT NOT NULL,
    arguments    TEXT NOT NULL,
    read_only    INTEGER NOT NULL,
    state        TEXT NOT NULL,
    output       TEXT NOT NULL DEFAULT '',
    error        TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    UNIQUE (execution_id, iteration, ordinal)
);
