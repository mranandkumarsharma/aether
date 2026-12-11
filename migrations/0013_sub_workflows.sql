-- A workflow step starts a run of another workflow. The child run names its
-- parent and how deep it sits, and the step records which run it started.
ALTER TABLE workflow_runs ADD COLUMN parent_run_id TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_runs ADD COLUMN depth INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_steps ADD COLUMN child_run_id TEXT NOT NULL DEFAULT '';
CREATE INDEX workflow_runs_parent ON workflow_runs(parent_run_id) WHERE parent_run_id != '';
