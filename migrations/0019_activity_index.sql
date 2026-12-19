-- Counting tokens by day reads model answers by type and time.
CREATE INDEX execution_events_type ON execution_events(type, created_at);
