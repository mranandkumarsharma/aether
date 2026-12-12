-- Optional limits on one run of a workflow: how long, and how many tokens.
ALTER TABLE workflows ADD COLUMN limits TEXT NOT NULL DEFAULT '{}';
