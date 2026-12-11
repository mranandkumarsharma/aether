-- A run keeps where it is in its definition, as JSON, with a version so that
-- two writers cannot both act on the same state. A run begun before this has
-- no state; the runner works it out from its step records.
ALTER TABLE workflow_runs ADD COLUMN engine TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_runs ADD COLUMN version INTEGER NOT NULL DEFAULT 0;

-- Step records are now written as a run reaches them, one for each pass of a
-- step, so a step inside a loop has several.
ALTER TABLE workflow_steps ADD COLUMN wake_at INTEGER;
ALTER TABLE workflow_steps ADD COLUMN error TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_steps ADD COLUMN block TEXT NOT NULL DEFAULT '';
