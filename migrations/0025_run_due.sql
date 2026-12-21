-- When the workflow runner should next look at a run: 1 is now, a larger
-- number a time in Unix nanoseconds on the runner's clock, and 0 not until
-- something happens to it. Whatever can move a run on (an execution or a child
-- run it waits on ends, a person answers, the run ahead of it in line ends)
-- sets it to 1 and counts in poked, in the same transaction, so a crash
-- cannot lose one, and the runner's own update after a visit, which checks
-- poked, cannot overwrite one.
ALTER TABLE workflow_runs ADD COLUMN due_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_runs ADD COLUMN poked INTEGER NOT NULL DEFAULT 0;
UPDATE workflow_runs SET due_at = 1 WHERE state IN ('RUNNING', 'WAITING_FOR_APPROVAL');
CREATE INDEX workflow_runs_due ON workflow_runs(due_at) WHERE due_at > 0;
