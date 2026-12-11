-- The trigger that started a run, empty for a run started by hand.
ALTER TABLE workflow_runs ADD COLUMN trigger_id TEXT NOT NULL DEFAULT '';
