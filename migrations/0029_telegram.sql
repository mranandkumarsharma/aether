-- The owner's Telegram chat: which chat is paired (0 for none), and the next
-- update to read, so a restart reads no tap twice.
CREATE TABLE telegram_chat (
    id          INTEGER PRIMARY KEY CHECK (id = 1),
    chat        INTEGER NOT NULL DEFAULT 0,
    next_update INTEGER NOT NULL DEFAULT 0
);
INSERT INTO telegram_chat (id) VALUES (1);

-- What was sent to the chat, one row for each thing that waited. A row is
-- claimed before its message is sent, so nothing is sent twice; message is 0
-- until it is sent. A closed row was answered, here or on the page.
CREATE TABLE telegram_sent (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    key        TEXT NOT NULL UNIQUE,
    line       TEXT NOT NULL,
    message    INTEGER NOT NULL DEFAULT 0,
    closed     INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX telegram_sent_open ON telegram_sent (closed, id);
