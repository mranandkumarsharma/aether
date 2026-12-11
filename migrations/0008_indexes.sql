-- The run list is read often, and approvals are read per run. Without these,
-- both scan their whole table.
CREATE INDEX executions_created ON executions(created_at DESC, id);
CREATE INDEX approvals_execution ON approvals(execution_id, created_at);
