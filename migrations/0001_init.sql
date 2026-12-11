-- Timestamps are Unix nanoseconds in UTC.
CREATE TABLE agents (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    version      INTEGER NOT NULL,
    instructions TEXT NOT NULL,
    model        TEXT NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE sessions (
    id         TEXT PRIMARY KEY,
    agent_id   TEXT NOT NULL REFERENCES agents(id),
    created_at INTEGER NOT NULL
);

CREATE TABLE executions (
    id            TEXT PRIMARY KEY,
    agent_id      TEXT NOT NULL REFERENCES agents(id),
    agent_version INTEGER NOT NULL,
    session_id    TEXT NOT NULL REFERENCES sessions(id),
    state         TEXT NOT NULL,
    input         TEXT NOT NULL,
    output        TEXT NOT NULL DEFAULT '',
    error         TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    started_at    INTEGER
);

CREATE INDEX executions_state ON executions(state, created_at);

CREATE TABLE execution_events (
    execution_id   TEXT NOT NULL REFERENCES executions(id),
    sequence       INTEGER NOT NULL,
    type           TEXT NOT NULL,
    schema_version INTEGER NOT NULL,
    payload        TEXT NOT NULL,
    created_at     INTEGER NOT NULL,
    PRIMARY KEY (execution_id, sequence)
);
