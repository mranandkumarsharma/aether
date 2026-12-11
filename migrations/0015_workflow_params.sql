-- The variables a workflow declares, which a workflow step that runs it may give.
ALTER TABLE workflows ADD COLUMN params TEXT NOT NULL DEFAULT '[]';
