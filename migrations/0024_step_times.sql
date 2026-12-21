-- When each step of a workflow run started and finished, for the run page's
-- timings. Unix nanoseconds UTC; 0 for unknown (steps from before) or not yet.
ALTER TABLE workflow_steps ADD COLUMN started_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_steps ADD COLUMN finished_at INTEGER NOT NULL DEFAULT 0;
