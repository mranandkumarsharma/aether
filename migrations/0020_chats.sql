-- A chat is a session of several turns, each an execution, with settings of
-- its own: a model in place of the agent's, and notes added to its
-- instructions.
ALTER TABLE sessions ADD COLUMN chat INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN notes TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX executions_by_session ON executions(session_id, created_at);
CREATE INDEX chats_by_update ON sessions(chat, updated_at);
