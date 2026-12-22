-- An execution that starts holding text from outside (a mail, a web page,
-- another program's reply), such as a workflow step given what an earlier
-- step read. While an execution holds such text, its calls that are not quiet
-- ask first. What it reads itself is known from its tool calls.
ALTER TABLE executions ADD COLUMN held INTEGER NOT NULL DEFAULT 0;
