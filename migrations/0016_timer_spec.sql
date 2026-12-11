-- The schedule a timer's next time was worked out from, so that a changed
-- schedule starts counting again instead of firing once at its old time.
ALTER TABLE workflow_timers ADD COLUMN spec TEXT NOT NULL DEFAULT '';
