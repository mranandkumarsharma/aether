-- A chat can be put away: archived chats are left out of the chat list until
-- asked for, and a new message brings one back.
ALTER TABLE sessions ADD COLUMN archived INTEGER NOT NULL DEFAULT 0;
