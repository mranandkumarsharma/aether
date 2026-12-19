-- The secret a webhook trigger's caller must send, kept only as its SHA-256
-- hash, named as timers are by workflow and trigger.
CREATE TABLE workflow_hook_secrets (
    key        TEXT PRIMARY KEY,
    hash       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

-- The files a folder trigger has already seen, as a JSON list of names, so
-- that each new file starts one run even across restarts.
CREATE TABLE workflow_folder_seen (
    key   TEXT PRIMARY KEY,
    names TEXT NOT NULL DEFAULT '[]'
);
