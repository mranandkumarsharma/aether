-- Rules a person made so that routine calls run without asking: one tool,
-- for one agent or any (''), and for web_fetch and open_link one site. A rule
-- lasts until `until`; making it again renews it.
CREATE TABLE approval_rules (
    id         TEXT PRIMARY KEY,
    tool       TEXT NOT NULL,
    agent      TEXT NOT NULL DEFAULT '',
    host       TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    until      INTEGER NOT NULL,
    uses       INTEGER NOT NULL DEFAULT 0,
    last_used  INTEGER NOT NULL DEFAULT 0,
    UNIQUE (tool, agent, host)
);
