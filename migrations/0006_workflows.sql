CREATE TABLE workflows (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE,
    version    INTEGER NOT NULL,
    steps      TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE TABLE workflow_runs (
    id          TEXT PRIMARY KEY,
    workflow_id TEXT NOT NULL REFERENCES workflows(id),
    state       TEXT NOT NULL,
    input       TEXT NOT NULL,
    error       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE INDEX workflow_runs_state ON workflow_runs(state, created_at);

-- One row per step of a run, created with the run. The key means a step can
-- only ever have one execution.
CREATE TABLE workflow_steps (
    run_id       TEXT NOT NULL REFERENCES workflow_runs(id),
    position     INTEGER NOT NULL,
    step_id      TEXT NOT NULL,
    type         TEXT NOT NULL,
    agent_id     TEXT NOT NULL DEFAULT '',
    state        TEXT NOT NULL,
    execution_id TEXT NOT NULL DEFAULT '',
    -- The input given to an agent, or the question asked of a person.
    prompt       TEXT NOT NULL DEFAULT '',
    output       TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (run_id, position)
);
