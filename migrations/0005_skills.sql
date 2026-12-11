ALTER TABLE agents ADD COLUMN options TEXT NOT NULL DEFAULT '{}';

-- Memory belongs to an agent's name, so it carries across versions.
CREATE TABLE memories (
    id         TEXT PRIMARY KEY,
    agent_name TEXT NOT NULL,
    text       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE INDEX memories_agent ON memories(agent_name, created_at);
