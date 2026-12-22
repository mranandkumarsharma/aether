-- The approvals still waiting, by age, for the sweep that ends those left
-- unanswered: it then reads only those, not every approval ever given.
CREATE INDEX approvals_pending ON approvals (created_at) WHERE state = 'PENDING';
