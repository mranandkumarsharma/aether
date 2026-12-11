ALTER TABLE agents ADD COLUMN write_paths TEXT NOT NULL DEFAULT '[]';

-- Time spent waiting for a person does not count against the duration limit.
ALTER TABLE executions ADD COLUMN paused_at INTEGER;
ALTER TABLE executions ADD COLUMN paused_nanos INTEGER NOT NULL DEFAULT 0;

CREATE TABLE approvals (
    id            TEXT PRIMARY KEY,
    execution_id  TEXT NOT NULL REFERENCES executions(id),
    invocation_id TEXT NOT NULL UNIQUE REFERENCES tool_invocations(id),
    tool_name     TEXT NOT NULL,
    arguments     TEXT NOT NULL,
    summary       TEXT NOT NULL,
    precondition  TEXT NOT NULL,
    state         TEXT NOT NULL,
    created_at    INTEGER NOT NULL,
    decided_at    INTEGER
);
