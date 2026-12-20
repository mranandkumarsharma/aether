-- History finds the runs that are not part of a workflow, and a run's steps
-- by their execution.
CREATE INDEX workflow_steps_by_execution ON workflow_steps(execution_id);
