-- A workflow may be started by timers.
ALTER TABLE workflows ADD COLUMN triggers TEXT NOT NULL DEFAULT '[]';

-- When each enabled timer fires next, and the run it last started. A timer is
-- named by its workflow and trigger, so it carries over to new versions.
CREATE TABLE workflow_timers (
    key         TEXT PRIMARY KEY,
    next_at     INTEGER NOT NULL,
    last_run_id TEXT NOT NULL DEFAULT ''
);
