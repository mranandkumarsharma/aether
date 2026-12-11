-- What each timer did when it came due: started a run, waited for the last run,
-- or could not start one. Only the latest few of each timer are kept.
CREATE TABLE workflow_timer_log (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    key     TEXT NOT NULL,
    at      INTEGER NOT NULL,
    outcome TEXT NOT NULL,
    run_id  TEXT NOT NULL DEFAULT '',
    detail  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX workflow_timer_log_key ON workflow_timer_log(key, id);
